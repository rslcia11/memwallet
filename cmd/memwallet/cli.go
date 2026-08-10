// cli.go — lógica del CLI memwallet (T-22, RF-11, RF-12, RNF-4).
//
// Toda la lógica vive acá (NO en main.go) para ser testeable: cada
// subcomando es una función que recibe lo que necesita (client del
// contrato, streams) y devuelve un exit code. main.go solo despacha.
//
// Diseño (design §3 + ADR-0011): el CLI es OTRO CONSUMIDOR del contrato
// /v1 — SOLO habla con el daemon vía daemon.Client, NUNCA SQL directo.
// Las rutas de datos (DB, pricing, logs) las resuelve internal/paths
// (ADR-0012). `context preview` es el espejo EXACTO de lo que inyecta el
// shim (renderContextEnvelope == renderEnvelope del shim.mjs, Q3/ADR-0007).
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"memwallet/internal/claude"
	"memwallet/internal/daemon"
	"memwallet/internal/hooks"
	"memwallet/internal/memory"
	"memwallet/internal/opencode"
	"memwallet/internal/paths"
	"memwallet/internal/redact"
	"memwallet/internal/store"
	"memwallet/internal/wallet"
)

// exit codes del CLI (convención: 0 ok, 1 error de uso/dominio, 2 flag
// inválido del stdlib).
const (
	exitOK    = 0
	exitError = 1
	exitUsage = 2
)

// usage es la ayuda del CLI (flag.Usage).
const usage = `memwallet — contabilidad de tokens + memoria persistente (v0.1)

Uso:
  memwallet daemon [--hooks-claude]            arranca el daemon HTTP loopback /v1
  memwallet health                             estado del daemon (status/version/db)
  memwallet stats [--project <id>] [--from RFC3339] [--to RFC3339]
                                               costo por sesión/proyecto + % cache (RF-11)
  memwallet remember <nota>                    guarda una memoria del proyecto actual (RF-12)
  memwallet context preview --project <id>     dry-run del envelope EXACTO que inyectaría el shim (Q3)
  memwallet memory list [--project <id>] [--session <id>] [--type <t>] [--scope <s>] [--limit <n>]
                                               lista memorias (RF-12)
  memwallet connect opencode                   instala el shim en los plugins de opencode (RF-9)
  memwallet hooks install|uninstall            instala/revierte el hook SessionEnd de Claude Code (RF-14)
  memwallet help                               esta ayuda

Env:
  MEMWALLET_URL            base URL del daemon (default http://127.0.0.1:4141)
  MEMWALLET_HOME           override del directorio de datos (~/.memwallet)
  MEMWALLET_DISABLED=1     kill switch del shim de opencode
  MEMWALLET_HOOKS_CLAUDE=1 registra las rutas /v1/hooks/claude/* (hooks Claude Code, ADR-0010;
                           alternativo al flag --hooks-claude de 'memwallet daemon')
`

// newClientDefault construye el client del contrato contra el daemon local
// (ADR-0011). Inyectable en run() para los tests (apuntan a su daemon de
// test en puerto efímero).
func newClientDefault() *daemon.Client {
	return daemon.NewClient(daemon.DefaultURL())
}

// run despacha los subcomandos y devuelve el exit code. Es el punto de
// entrada testable del CLI: recibe args, streams y un factory de client.
func run(args []string, stdout, stderr io.Writer, newClient func() *daemon.Client) int {
	if newClient == nil {
		newClient = newClientDefault
	}
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return exitUsage
	}

	ctx := context.Background()
	var err error
	switch args[0] {
	case "daemon":
		return runDaemon(args[1:], stderr)
	case "health":
		err = cmdHealth(ctx, newClient(), stdout)
	case "stats":
		err = cmdStats(ctx, args[1:], newClient(), stdout)
	case "remember":
		err = cmdRemember(ctx, args[1:], newClient(), stdout)
	case "context":
		err = cmdContext(ctx, args[1:], newClient(), stdout)
	case "memory":
		err = cmdMemory(ctx, args[1:], newClient(), stdout)
	case "connect":
		err = cmdConnect(args[1:], stdout)
	case "hooks":
		err = cmdHooks(args[1:], stdout)
	case "help", "-h", "--help":
		fmt.Fprint(stdout, usage)
		return exitOK
	default:
		fmt.Fprintf(stderr, "memwallet: subcomando desconocido %q\n\n", args[0])
		fmt.Fprint(stderr, usage)
		return exitUsage
	}
	if err != nil {
		fmt.Fprintf(stderr, "memwallet: %v\n", err)
		return exitError
	}
	return exitOK
}

// --- daemon ----------------------------------------------------------------

// runDaemon arranca el daemon real (composición root — mismo wiring que
// helpers_test.setupDaemon): store sobre ~/.memwallet/memwallet.db (WAL,
// ADR-0002/0003), pricing del usuario o default embebido (RF-3), memory.
// Service con el redactor real (ADR-0006). Bind loopback (ADR-0001, RNF-7).
// Las rutas /v1/hooks/claude/* se registran SOLO con el flag --hooks-claude
// o la env MEMWALLET_HOOKS_CLAUDE=1 (design §8, ADR-0010; off por defecto).
// Corre hasta SIGINT/SIGTERM.
func runDaemon(args []string, stderr io.Writer) int {
	fs := flag.NewFlagSet("daemon", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	hooksClaude := fs.Bool("hooks-claude", false,
		"registrar las rutas /v1/hooks/claude/* (hooks Claude Code, ADR-0010)")
	if err := fs.Parse(args); err != nil {
		fmt.Fprintf(stderr, "memwallet: daemon: %v\n", err)
		return exitUsage
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := paths.EnsureDataDir(); err != nil {
		fmt.Fprintf(stderr, "memwallet: datos: %v\n", err)
		return exitError
	}
	dbPath, err := paths.DBPath()
	if err != nil {
		fmt.Fprintf(stderr, "memwallet: db path: %v\n", err)
		return exitError
	}
	st, err := store.Open(dbPath)
	if err != nil {
		fmt.Fprintf(stderr, "memwallet: abrir DB: %v\n", err)
		return exitError
	}
	defer st.Close()

	pricing, err := loadPricing()
	if err != nil {
		fmt.Fprintf(stderr, "memwallet: pricing: %v\n", err)
		return exitError
	}

	memSvc := memory.New(memory.RedactorFunc(redact.Redact),
		store.NewMemoryRepo(st.DB()), store.NewSessionRepo(st.DB()))
	srv := daemon.New(daemon.Deps{
		Store:    st,
		Sessions: store.NewSessionRepo(st.DB()),
		Requests: store.NewRequestRepo(st.DB()),
		Projects: store.NewProjectRepo(st.DB()),
		Stats:    store.NewStatsRepo(st.DB()),
		Pricer:   wallet.NewPricer(pricing),
		Memory:   memSvc,
	})
	registerClaudeHooks(srv, hooksClaudeEnabled(*hooksClaude),
		log.New(stderr, "memwallet: ", log.LstdFlags),
		claude.NewSyncer(claude.SyncDeps{
			Sessions: store.NewSessionRepo(st.DB()),
			Requests: store.NewRequestRepo(st.DB()),
			Pricer:   wallet.NewPricer(pricing),
			Logger:   log.New(stderr, "memwallet: ", log.LstdFlags),
		}))
	if err := srv.Start(daemon.DefaultAddr); err != nil {
		fmt.Fprintf(stderr, "memwallet: daemon: %v\n", err)
		return exitError
	}
	fmt.Fprintf(stderr, "memwallet: daemon en http://%s (db %s, v0.1.0)\n", srv.Addr(), dbPath)

	<-ctx.Done()
	fmt.Fprintln(stderr, "memwallet: deteniendo…")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		fmt.Fprintf(stderr, "memwallet: shutdown: %v\n", err)
		return exitError
	}
	fmt.Fprintln(stderr, "memwallet: daemon detenido")
	return exitOK
}

// hooksClaudeEnabled resuelve la activación de los hooks de Claude Code
// (design §8, ADR-0010): flag --hooks-claude O env MEMWALLET_HOOKS_CLAUDE=1
// (valor exacto "1"; cualquier otro valor o ausencia = off por defecto).
func hooksClaudeEnabled(flagOn bool) bool {
	return flagOn || os.Getenv("MEMWALLET_HOOKS_CLAUDE") == "1"
}

// registerClaudeHooks registra las rutas /v1/hooks/claude/* en el ServeMux
// del daemon SOLO si enabled (design §8, ADR-0010, RF-14). Con el registro
// off las rutas NO existen (el ServeMux responde 404): cero superficie de
// hooks en v0.1. El registro usa el seam estructural Server.Register
// (ADR-0008): agregar hooks NUNCA toca los handlers del contrato. El syncer
// (composición root) es el que parsea transcripts y sincroniza a repos.
func registerClaudeHooks(srv *daemon.Server, enabled bool, logger *log.Logger, syncer *claude.Syncer) {
	if !enabled {
		return
	}
	var hook hooks.ClaudeHook
	if syncer != nil {
		// GOTCHA Go: NO envolver un *Syncer nil en la interfaz claudeSyncer
		// (interfaz con puntero nil tipado != nil → panic al delegar).
		hook = hooks.SyncingHook{DefaultHook: hooks.DefaultHook{Logger: logger}, Syncer: syncer}
	} else {
		hook = hooks.DefaultHook{Logger: logger}
	}
	srv.Register("POST /v1/hooks/claude/session-start", hooks.SessionStartHandler(hook))
	srv.Register("POST /v1/hooks/claude/session-end", hooks.SessionEndHandler(hook))
	srv.Register("POST /v1/hooks/claude/pre-compact", hooks.PreCompactHandler(hook))
}

// loadPricing carga ~/.memwallet/pricing.yaml si existe, si no el default
// embebido en el binario (RF-3, RNF-1). Fail-fast: config inválida →
// error → el daemon no arranca.
func loadPricing() (wallet.Pricing, error) {
	p, err := paths.PricingPath()
	if err != nil {
		return wallet.Pricing{}, err
	}
	if _, statErr := os.Stat(p); statErr == nil {
		return wallet.LoadPricing(p)
	}
	return wallet.LoadDefaultPricing()
}

// --- health ----------------------------------------------------------------

// cmdHealth implementa `memwallet health` (endpoint 1): imprime
// status/version/db del daemon. El daemon caído es un error claro (sugiere
// `memwallet daemon`).
func cmdHealth(ctx context.Context, c *daemon.Client, stdout io.Writer) error {
	h, err := c.Health(ctx)
	if err != nil {
		return fmt.Errorf("daemon inalcanzable (%v) — ¿está corriendo `memwallet daemon`?", err)
	}
	fmt.Fprintf(stdout, "status: %s\nversion: %s\ndb: %s\n", h.Status, h.Version, h.DB)
	return nil
}

// --- stats -----------------------------------------------------------------

// cmdStats implementa `memwallet stats` (RF-11, ES-4): costo total y por
// sesión/proyecto + % de cache hits. Filtros opcionales project/from/to.
func cmdStats(ctx context.Context, args []string, c *daemon.Client, stdout io.Writer) error {
	fs := flag.NewFlagSet("stats", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	projectID := fs.Int64("project", 0, "filtrar por proyecto")
	fromRaw := fs.String("from", "", "desde (RFC3339)")
	toRaw := fs.String("to", "", "hasta (RFC3339)")
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("stats: %w", err)
	}

	q := daemon.StatsQuery{}
	if *projectID > 0 {
		q.ProjectID = projectID
	}
	var from, to *time.Time
	if *fromRaw != "" {
		t, err := time.Parse(time.RFC3339, *fromRaw)
		if err != nil {
			return fmt.Errorf("stats: from inválido (RFC3339): %w", err)
		}
		from = &t
	}
	if *toRaw != "" {
		t, err := time.Parse(time.RFC3339, *toRaw)
		if err != nil {
			return fmt.Errorf("stats: to inválido (RFC3339): %w", err)
		}
		to = &t
	}
	if from != nil && to != nil && from.After(*to) {
		return errors.New("stats: from no puede ser posterior a to")
	}
	q.From, q.To = from, to

	st, err := c.Stats(ctx, q)
	if err != nil {
		return fmt.Errorf("stats: %w", err)
	}

	fmt.Fprintf(stdout, "requests:      %d\n", st.Totals.Requests)
	fmt.Fprintf(stdout, "input_tokens:  %d\n", st.Totals.InputTokens)
	fmt.Fprintf(stdout, "output_tokens: %d\n", st.Totals.OutputTokens)
	fmt.Fprintf(stdout, "cached_tokens: %d\n", st.Totals.CachedTokens)
	fmt.Fprintf(stdout, "cost_usd:      %.6f\n", st.Totals.CostUSD)
	fmt.Fprintf(stdout, "cache_hit_rate: %.1f%%\n", st.CacheHitRate*100)

	if len(st.BySession) > 0 {
		fmt.Fprintln(stdout, "\npor sesión:")
		for _, s := range st.BySession {
			fmt.Fprintf(stdout, "  #%d %s: $%.6f (%d requests)\n", s.SessionID, s.Model, s.CostUSD, s.Requests)
		}
	}
	if len(st.ByProject) > 0 {
		fmt.Fprintln(stdout, "\npor proyecto:")
		for _, p := range st.ByProject {
			fmt.Fprintf(stdout, "  %s: $%.6f\n", p.Name, p.CostUSD)
		}
	}
	return nil
}

// --- remember --------------------------------------------------------------

// cmdRemember implementa `memwallet remember <nota>` (RF-12, ES-5): guarda
// una memoria del proyecto actual. root_path = cwd SIEMPRE (nota apply B1:
// projects.name no es UNIQUE; el root_path es el identificador no ambiguo
// del proyecto — el upsert lo crea si no existe).
func cmdRemember(ctx context.Context, args []string, c *daemon.Client, stdout io.Writer) error {
	if len(args) != 1 {
		return errors.New("remember: falta la nota (uso: memwallet remember \"nota\")")
	}
	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("remember: cwd: %w", err)
	}
	resp, err := c.SaveMemory(ctx, daemon.SaveMemoryRequest{
		ProjectName: filepath.Base(cwd),
		RootPath:    cwd,
		Content:     args[0],
	})
	if err != nil {
		return fmt.Errorf("remember: %w", err)
	}
	fmt.Fprintf(stdout, "memoria #%d guardada (content_redacted: %s)\n", resp.MemoryID, resp.ContentRedacted)
	return nil
}

// --- context preview -------------------------------------------------------

// cmdContext despacha `memwallet context` (v0.1: solo `preview`).
func cmdContext(ctx context.Context, args []string, c *daemon.Client, stdout io.Writer) error {
	if len(args) == 0 || args[0] != "preview" {
		return errors.New("context: uso: memwallet context preview --project <id>")
	}
	fs := flag.NewFlagSet("context preview", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	projectID := fs.Int64("project", 0, "id del proyecto")
	if err := fs.Parse(args[1:]); err != nil {
		return fmt.Errorf("context preview: %w", err)
	}
	if *projectID <= 0 {
		return errors.New("context preview: --project <id> es requerido")
	}

	// El preview imprime el MISMO texto que inyectaría el shim: resuelve el
	// root_path del proyecto (endpoint /v1/projects/{id}, adición T-22) y
	// renderiza el envelope con renderContextEnvelope (espejo del shim, Q3).
	project, err := c.ProjectByID(ctx, *projectID)
	if err != nil {
		return fmt.Errorf("context preview: %w", err)
	}
	env, err := c.LatestContext(ctx, project.RootPath)
	if err != nil {
		var apiErr *daemon.APIError
		if errors.As(err, &apiErr) && apiErr.Code == "no_context" {
			fmt.Fprintln(stdout, "sin nota de contexto previa para este proyecto (no se inyectaría nada)")
			return nil
		}
		return fmt.Errorf("context preview: %w", err)
	}
	fmt.Fprint(stdout, renderContextEnvelope(env))
	return nil
}

// renderContextEnvelope es el ESPEJO Go de renderEnvelope del shim.mjs
// (Q3/ADR-0007): produce el texto EXACTO que el shim inyecta en la sesión
// de opencode. Cualquier cambio acá debe reflejarse en shim.mjs (los tests
// estructurales detectan deriva).
func renderContextEnvelope(env daemon.ContextEnvelope) string {
	var blocks []string
	for _, item := range env.Dynamic {
		if item.Content == "" {
			continue
		}
		header := fmt.Sprintf("## Memwallet — contexto de la sesión anterior (memoria #%d", item.ID)
		if !item.CreatedAt.IsZero() {
			header += ", " + item.CreatedAt.Format(time.RFC3339)
		}
		header += ")\n\n" + item.Content
		blocks = append(blocks, header)
	}
	return strings.Join(blocks, "\n\n")
}

// --- memory list -----------------------------------------------------------

// cmdMemory despacha `memwallet memory` (v0.1: solo `list`).
func cmdMemory(ctx context.Context, args []string, c *daemon.Client, stdout io.Writer) error {
	if len(args) == 0 || args[0] != "list" {
		return errors.New("memory: uso: memwallet memory list [filtros]")
	}
	fs := flag.NewFlagSet("memory list", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	projectID := fs.Int64("project", 0, "filtrar por proyecto")
	sessionID := fs.Int64("session", 0, "filtrar por sesión")
	mType := fs.String("type", "", "fact|pattern|lesson|decision")
	mScope := fs.String("scope", "", "project|sprint|session")
	limit := fs.Int("limit", 0, "límite de resultados (default 20)")
	if err := fs.Parse(args[1:]); err != nil {
		return fmt.Errorf("memory list: %w", err)
	}

	q := daemon.ListMemoriesQuery{Type: *mType, Scope: *mScope, Limit: *limit}
	if *projectID > 0 {
		q.ProjectID = projectID
	}
	if *sessionID > 0 {
		q.SessionID = sessionID
	}
	list, err := c.ListMemories(ctx, q)
	if err != nil {
		return fmt.Errorf("memory list: %w", err)
	}

	fmt.Fprintf(stdout, "%d memoria(s)\n", list.Total)
	for _, m := range list.Memories {
		content := m.Content
		if len(content) > 120 {
			content = content[:120] + "…"
		}
		fmt.Fprintf(stdout, "#%d %s/%s (%s) %s\n  %s\n", m.ID, m.Type, m.Scope, m.Source,
			m.CreatedAt.Format(time.RFC3339), content)
	}
	return nil
}

// --- connect opencode ------------------------------------------------------

// cmdConnect despacha `memwallet connect` (v0.1: solo `opencode`, T-21).
func cmdConnect(args []string, stdout io.Writer) error {
	if len(args) != 1 || args[0] != "opencode" {
		return errors.New("connect: uso: memwallet connect opencode")
	}
	res, err := opencode.InstallOpenCodePlugin()
	if err != nil {
		return fmt.Errorf("connect opencode: %w", err)
	}
	verb := "actualizado"
	if res.CreatedDir {
		verb = "instalado"
	}
	fmt.Fprintf(stdout, "shim %s en %s\n", verb, res.PluginPath)
	fmt.Fprintln(stdout, "\nActivación: reiniciá opencode para que cargue el plugin.")
	fmt.Fprintln(stdout, "Kill switch: MEMWALLET_DISABLED=1 apaga el shim sin desinstalarlo (RF-9).")
	return nil
}

// --- hooks claude (RF-14, REQ-14.5) -----------------------------------------

// cmdHooks despacha `memwallet hooks install|uninstall`: agrega/revierte el
// hook SessionEnd en ~/.claude/settings.json (path con override
// MEMWALLET_CLAUDE_SETTINGS, ADR-0012). BaseURL = daemon.DefaultURL() (env
// MEMWALLET_URL, default loopback). hooks install NO enciende el daemon
// (proceso separado): imprime la activación con --hooks-claude.
func cmdHooks(args []string, stdout io.Writer) error {
	if len(args) != 1 || (args[0] != "install" && args[0] != "uninstall") {
		return errors.New("hooks: uso: memwallet hooks install|uninstall")
	}
	baseURL := daemon.DefaultURL()
	switch args[0] {
	case "install":
		res, err := claude.InstallHooks(claude.InstallOptions{BaseURL: baseURL})
		if err != nil {
			return fmt.Errorf("hooks install: %w", err)
		}
		verb := "actualizado"
		if res.Added {
			verb = "instalado"
		}
		fmt.Fprintf(stdout, "hook SessionEnd %s en %s\n", verb, res.Path)
		fmt.Fprintf(stdout, "URL del hook: %s\n", res.HookURL)
		fmt.Fprintln(stdout, "\nActivación: corré el daemon con --hooks-claude o MEMWALLET_HOOKS_CLAUDE=1")
		fmt.Fprintln(stdout, "para registrar las rutas /v1/hooks/claude/* (RF-14).")
		return nil
	case "uninstall":
		res, err := claude.UninstallHooks(claude.InstallOptions{BaseURL: baseURL})
		if err != nil {
			return fmt.Errorf("hooks uninstall: %w", err)
		}
		switch {
		case res.Restored:
			fmt.Fprintf(stdout, "hook SessionEnd removido de %s (settings restaurado del backup)\n", res.Path)
		case res.Removed:
			fmt.Fprintf(stdout, "hook SessionEnd removido de %s (best-effort)\n", res.Path)
		default:
			fmt.Fprintf(stdout, "no había hook de memwallet en %s (nada que remover)\n", res.Path)
		}
		return nil
	}
	return nil
}
