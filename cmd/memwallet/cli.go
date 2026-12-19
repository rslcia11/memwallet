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
// shim (daemon.RenderContextEnvelope == renderEnvelope del shim.mjs,
// Q3/ADR-0007; movida a internal/daemon en ADR-0017).
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"memwallet/internal/bench"
	"memwallet/internal/buildinfo"
	"memwallet/internal/claude"
	"memwallet/internal/codex"
	"memwallet/internal/connect"
	"memwallet/internal/daemon"
	"memwallet/internal/doctor"
	"memwallet/internal/extractor"
	"memwallet/internal/friction"
	"memwallet/internal/hooks"
	"memwallet/internal/llm"
	"memwallet/internal/mcpserver"
	"memwallet/internal/memory"
	"memwallet/internal/opencode"
	"memwallet/internal/paths"
	"memwallet/internal/redact"
	"memwallet/internal/sprint"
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

// syncClaudeClientTimeout es el timeout del client del comando `sync claude`
// (D3): headroom de 1 min sobre el budget del handler (scanTimeout = 10
// min) — el backstop default de 10s de NewClient cortaría un scan legítimo
// que tarda minutos.
const syncClaudeClientTimeout = 11 * time.Minute

// defaultScanInterval es el intervalo del escaneo periódico del daemon
// (REQ-E, SC-14): default del flag --scan-claude-interval.
const defaultScanInterval = 30 * time.Minute

// defaultScanThreshold es el umbral de actividad que el ticker pasa al
// scanner (G2, D7): espejo de la const no exportada de internal/claude
// (cmd/ no accede a constantes de dominio). Mantener en sync con
// internal/claude/scanner.go.
const defaultScanThreshold = 24 * time.Hour

// usage es la ayuda del CLI (flag.Usage).
const usage = `memwallet — contabilidad de tokens + memoria persistente (v0.1)

Uso:
  memwallet daemon [--hooks-claude] [--scan-claude] [--scan-claude-interval <dur>]
                   [--scan-opencode] [--scan-opencode-interval <dur>]
                                               arranca el daemon HTTP loopback /v1
  memwallet mcp-serve                          servidor MCP stdio v2 (ADR-0023): levanta el daemon
                                               si hace falta y expone context/remember/
                                               memory_search/memory_list/memory_evolve/
                                               sprint/stats con Instructions y ToolAnnotations.
  memwallet health                             estado del daemon (status/version/db)
  memwallet stats [--project <id>] [--from RFC3339] [--to RFC3339] [--daily] [--days <n>]
                                               costo por sesión/proyecto/día + % cache (RF-11)
  memwallet remember <nota>                    guarda una memoria del proyecto actual (RF-12)
  memwallet context preview --project <id>     dry-run del envelope EXACTO que inyectaría el shim (Q3)
  memwallet memory list [--project <id>] [--session <id>] [--type <t>] [--scope <s>] [--limit <n>]
                                               lista memorias (RF-12)
  memwallet memory search <query> [--project <id>] [--limit <n>]
                                               búsqueda FTS5 BM25 × vitalidad (REQ-M3)
  memwallet memory supersede <old_id> --by <new_id> [--reason <txt>]
                                               invalida memoria previa indicando reemplazo (ADR-0020)
  memwallet memory history <id>                muestra cadena evolutiva de una memoria (ADR-0020)
  memwallet memory export [--file <path>]      exporta memorias estables a .memwallet/memory.jsonl
  memwallet memory import [--file <path>]      importa e idempotenta memorias desde JSONL del equipo
  memwallet friction analyze --transcript <path> [--auto-extract]
                                               detecta episodios de fricción en trazas Claude Code
  memwallet sprint start <objetivo>            abre un sprint SCRUM para el proyecto actual (REQ-S1)
  memwallet sprint status                      estado + burndown del sprint activo (REQ-S3)
  memwallet sprint close [--id <id>]           cierra sprint con retrospectiva automática (REQ-M2)
  memwallet sprint report [--id <id>]          reporte burndown y ahorro de caché (REQ-S3)
  memwallet connect <cliente|all|print> [--dry-run] [--command <bin>] [--mcp]
                                               conecta MCP v2 en antigravity|codex|cursor|
                                               windsurf|claude|opencode (sin destruir otros MCPs).
                                               'connect opencode' instala además el shim (RF-9)
  memwallet hooks install|uninstall            instala/revierte el hook SessionEnd de Claude Code (RF-14)
  memwallet sync claude [--dry-run] [--project <path>] [--since RFC3339] [--force] [--threshold <horas>]
                                               escanea ~/.claude/projects/*/ y sincroniza transcripts (REQ-A)
  memwallet sync opencode [--dry-run] [--project <path>] [--since RFC3339] [--force] [--threshold <horas>]
                                               escanea opencode.db y sincroniza sesiones (ADR-0016)
  memwallet sync codex [--dry-run] [--project <path>] [--since RFC3339] [--force] [--threshold <horas>]
                                               escanea ~/.codex/sessions/**/rollout-*.jsonl (ADR-0023)
  memwallet version                            muestra versión, commit, fecha y plataforma
  memwallet doctor [--json]                    diagnostica DB, daemon, shim, hooks y env LLM (sin secretos)
  memwallet bench [--from-db] [--json]         harness reproducible de KPIs (sintético o vía daemon vivo)
  memwallet help                               esta ayuda

Env:
  MEMWALLET_URL            base URL del daemon (default http://127.0.0.1:4141)
  MEMWALLET_HOME           override del directorio de datos (~/.memwallet)
  MEMWALLET_DISABLED=1     kill switch del shim de opencode
  MEMWALLET_HOOKS_CLAUDE=1 registra las rutas /v1/hooks/claude/* (hooks Claude Code, ADR-0010;
                           alternativo al flag --hooks-claude de 'memwallet daemon')
  MEMWALLET_LLM_URL        URL base OpenAI-compatible opcional para extracción/contradicciones (OFF por defecto)
  MEMWALLET_LLM_MODEL      modelo LLM opcional cuando MEMWALLET_LLM_URL está configurada
  MEMWALLET_LLM_API_KEY    API key opcional (Bearer) para MEMWALLET_LLM_URL
  MEMWALLET_EMBED_URL      URL base OpenAI-compatible opcional para embeddings híbridos RRF (OFF por defecto)
  MEMWALLET_EMBED_MODEL    modelo de embeddings opcional cuando MEMWALLET_EMBED_URL está configurada
  MEMWALLET_EMBED_API_KEY  API key opcional (Bearer) para MEMWALLET_EMBED_URL

Web UI local: http://127.0.0.1:4141/ (embebida offline al correr 'memwallet daemon')
`

// newClientDefault construye el client del contrato contra el daemon local
// (ADR-0011). Inyectable en run() para los tests (apuntan a su daemon de
// test en puerto efímero).
func newClientDefault() *daemon.Client {
	return daemon.NewClient(daemon.DefaultURL())
}

// syncClaudeClient construye el client de los comandos `sync claude` y
// `sync opencode` (D3, ADR-0016: mismo budget, se reusa): el MISMO base URL
// del daemon (env MEMWALLET_URL, default loopback — patrón cmdHooks) pero
// con el timeout de headroom (11 min) en vez del backstop de 10s de
// NewClient: un scan puede tardar minutos y el budget del handler es 10
// min. Los tests lo ejercitan apuntando la env al daemon de test
// (MEMWALLET_URL) y pasando run(..., nil) para que gane este factory.
func syncClaudeClient() *daemon.Client {
	return daemon.NewClientWithTimeout(daemon.DefaultURL(), syncClaudeClientTimeout)
}

// run despacha los subcomandos y devuelve el exit code. Es el punto de
// entrada testable del CLI: recibe args, streams y un factory de client.
func run(args []string, stdout, stderr io.Writer, newClient func() *daemon.Client) int {
	injected := newClient != nil // el test inyectó su factory (daemon de test)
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
	case "mcp-serve":
		return runMCPServe(stderr, newClient)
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
	case "friction":
		err = cmdFriction(ctx, args[1:], newClient(), stdout)
	case "sprint":
		err = cmdSprint(ctx, args[1:], newClient(), stdout)
	case "connect":
		err = cmdConnect(args[1:], stdout)
	case "hooks":
		err = cmdHooks(args[1:], stdout)
	case "sync":
		// D3: el client del sync lleva timeout con headroom (11 min sobre
		// el budget de 10 min del handler); el default de 10s de NewClient
		// cortaría un scan legítimo. El factory inyectado (tests) gana
		// sobre syncClaudeClient (que apunta a DefaultURL()/MEMWALLET_URL,
		// mismo timeout reusado por sync opencode, ADR-0016).
		factory := newClient
		if !injected {
			factory = syncClaudeClient
		}
		if len(args) > 1 {
			switch args[1] {
			case "opencode":
				err = cmdSyncOpencode(ctx, args[1:], factory, stdout)
			case "codex":
				err = cmdSyncCodex(ctx, args[1:], factory, stdout)
			default:
				err = cmdSyncClaude(ctx, args[1:], factory, stdout)
			}
		} else {
			err = cmdSyncClaude(ctx, args[1:], factory, stdout)
		}
	case "version":
		fmt.Fprintln(stdout, buildinfo.Get().String())
		return exitOK
	case "doctor":
		err = cmdDoctor(ctx, args[1:], newClient(), stdout)
	case "bench":
		err = cmdBench(ctx, args[1:], newClient(), stdout)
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
// Con --scan-claude (off default, REQ-E) lanza el escaneo periódico de
// transcripts de CC con el MISMO scanner inyectado en Deps (D7, G5).
// Corre hasta SIGINT/SIGTERM.
func runDaemon(args []string, stderr io.Writer) int {
	f, err := parseDaemonFlags(args)
	if err != nil {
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

	llmClient := llm.FromEnv(os.Getenv)
	embedClient := llm.EmbedderFromEnv(os.Getenv)
	memSvc := memory.New(memory.RedactorFunc(redact.Redact),
		store.NewMemoryRepo(st.DB()), store.NewSessionRepo(st.DB()))
	if llmClient.Enabled() {
		memSvc.WithJudge(memory.NewLLMContradictionJudge(llmClient, memory.RedactorFunc(redact.Redact)))
	}
	if embedClient.Enabled() {
		memSvc.WithEmbedder(embedClient, store.NewEmbeddingRepo(st.DB()))
	}
	epRepo := store.NewEpisodeRepo(st.DB())
	extSvc := extractor.New(llmClient)
	// Composición root única (D1): el MISMO syncer alimenta los hooks y el
	// scanner de backfill (REQ-A); el scanner con ProjectsDir "" resuelve
	// el dir real vía paths.ClaudeProjectsPath() (ADR-0012).
	logger := log.New(stderr, "memwallet: ", log.LstdFlags)
	syncer := claude.NewSyncer(claude.SyncDeps{
		Sessions: store.NewSessionRepo(st.DB()),
		Requests: store.NewRequestRepo(st.DB()),
		Pricer:   wallet.NewPricer(pricing),
		Logger:   logger,
		OnSynced: buildAutoFrictionHook(epRepo, extSvc, memSvc, logger),
	})
	scanner := claude.NewScanner(claude.ScannerDeps{Syncer: syncer, Logger: logger})
	// Homólogo para opencode.db (ADR-0016): mismo criterio D1 (un único
	// syncer detrás del scanner), sin conexión propia sostenida — el
	// Scanner abre/cierra su lectura de opencode.db en cada Run() (evita
	// exigir que exista al arrancar el daemon; resiliencia si OpenCode se
	// instala después).
	opencodeSyncer := opencode.NewSyncer(opencode.SyncDeps{
		Sessions: store.NewSessionRepo(st.DB()),
		Requests: store.NewRequestRepo(st.DB()),
		Pricer:   wallet.NewPricer(pricing),
		Logger:   logger,
	})
	opencodeScanner := opencode.NewScanner(opencode.ScannerDeps{Syncer: opencodeSyncer, Logger: logger})
	codexSyncer := codex.NewSyncer(codex.SyncDeps{
		Sessions: store.NewSessionRepo(st.DB()),
		Requests: store.NewRequestRepo(st.DB()),
		Pricer:   wallet.NewPricer(pricing),
		Logger:   logger,
	})
	codexScanner := codex.NewScanner(codex.ScannerDeps{Syncer: codexSyncer, Logger: logger})
	sprintSvc := sprint.New(sprint.Deps{
		Sprints:  store.NewSprintRepo(st.DB()),
		Memories: store.NewMemoryRepo(st.DB()),
		Projects: store.NewProjectRepo(st.DB()),
		Pricing:  pricing,
	})
	srv := daemon.New(daemon.Deps{
		Store:           st,
		Sessions:        store.NewSessionRepo(st.DB()),
		Requests:        store.NewRequestRepo(st.DB()),
		Projects:        store.NewProjectRepo(st.DB()),
		Stats:           store.NewStatsRepo(st.DB()),
		Pricer:          wallet.NewPricer(pricing),
		Memory:          memSvc,
		Scanner:         scanner,
		OpencodeScanner: opencodeScanner,
		CodexScanner:    codexScanner,
		Sprints:         sprintSvc,
		Episodes:        epRepo,
		Extractor:       extSvc,
	})
	registerClaudeHooks(srv, hooksClaudeEnabled(f.hooksClaude), logger, syncer)
	if err := srv.Start(daemon.DefaultAddr); err != nil {
		fmt.Fprintf(stderr, "memwallet: daemon: %v\n", err)
		return exitError
	}
	// D7 (T-15): el ticker corre el MISMO scanner inyectado en Deps.Scanner
	// (G5 — el paquete daemon queda HTTP puro). Off default → no-op (SC-13);
	// el ctx de signal.NotifyContext lo detiene junto al daemon (SC-14).
	startScanTicker(ctx, f, scanner, logger)
	startOpencodeScanTicker(ctx, f, opencodeScanner, logger)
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

// --- mcp-serve (ADR-0017) ---------------------------------------------------

// mcpServeDaemonArgs son los flags con los que runMCPServe lanza el daemon
// si no está corriendo: hooks de Claude Code + scan periódico de Claude.
// --scan-opencode queda OFF a propósito (ADR-0016): mientras shim.mjs siga
// posteando sesiones con external_id NULL, prender el scanner periódico
// causaría doble conteo hasta completar el cutover validado del shim.
var mcpServeDaemonArgs = []string{"daemon", "--hooks-claude", "--scan-claude"}

// runMCPServe implementa `memwallet mcp-serve` (ADR-0017): expone memwallet
// como servidor MCP stdio. Claude Code lo lanza automáticamente cada sesión
// (contrato del protocolo, la garantía que un daemon HTTP plano nunca tuvo).
// newClient es el MISMO factory inyectable que usa el resto de los
// subcomandos (run(), seam de tests contra un daemon efímero) — mcp-serve
// no es una excepción a ese patrón.
//
// El DaemonSupervisor se pasa a mcpserver.Build para que cada tool call lo
// consulte (hallazgo de /code-review: llamar EnsureRunning una sola vez acá,
// antes del handshake, significaba que un daemon que muere a mitad de
// sesión nunca se vuelve a detectar ni relevantar). Eso también resuelve el
// hallazgo de eficiencia de /simplify (no bloquear el handshake MCP
// esperando al daemon) sin un goroutine fire-and-forget: el primer tool
// call, no el arranque del transporte, es quien paga el costo de levantar
// el daemon si hace falta.
func runMCPServe(stderr io.Writer, newClient func() *daemon.Client) int {
	binPath, err := os.Executable()
	if err != nil {
		fmt.Fprintf(stderr, "memwallet: mcp-serve: no se pudo resolver el propio binario: %v\n", err)
		return exitError
	}
	client := newClient()
	supervisor := &mcpserver.DaemonSupervisor{
		Client: client,
		Spawn:  mcpserver.SpawnDaemon(binPath, mcpServeDaemonArgs),
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	server := mcpserver.Build(client, supervisor)
	if err := server.Run(ctx, &mcp.StdioTransport{}); err != nil {
		fmt.Fprintf(stderr, "memwallet: mcp-serve: %v\n", err)
		return exitError
	}
	return exitOK
}

// daemonFlags son los flags del subcomando daemon (T-15). scanClaude OFF
// por defecto (SC-13); scanInterval = 30m default (SC-14). scanOpencode
// (ADR-0016) sigue el MISMO criterio: OFF por defecto, mismo intervalo.
type daemonFlags struct {
	hooksClaude          bool
	scanClaude           bool
	scanInterval         time.Duration
	scanOpencode         bool
	scanOpencodeInterval time.Duration
}

// parseDaemonFlags registra y parsea los flags de `memwallet daemon`.
// Extraído como función para testear los defaults (SC-13: --scan-claude
// off) y el parse de la duración del intervalo (SC-14) sin levantar el
// daemon real.
func parseDaemonFlags(args []string) (daemonFlags, error) {
	fs := flag.NewFlagSet("daemon", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var f daemonFlags
	fs.BoolVar(&f.hooksClaude, "hooks-claude", false,
		"registrar las rutas /v1/hooks/claude/* (hooks Claude Code, ADR-0010)")
	fs.BoolVar(&f.scanClaude, "scan-claude", false,
		"ejecutar el scanner de transcripts de Claude Code periódicamente (REQ-E, off default)")
	fs.DurationVar(&f.scanInterval, "scan-claude-interval", defaultScanInterval,
		"intervalo del escaneo periódico (default 30m)")
	fs.BoolVar(&f.scanOpencode, "scan-opencode", false,
		"ejecutar el scanner de opencode.db periódicamente (ADR-0016, off default)")
	fs.DurationVar(&f.scanOpencodeInterval, "scan-opencode-interval", defaultScanInterval,
		"intervalo del escaneo periódico de opencode.db (default 30m)")
	if err := fs.Parse(args); err != nil {
		return daemonFlags{}, err
	}
	return f, nil
}

// scanRunner es la interfaz local del ticker (D7): la implementan
// *claude.Scanner (composición root en runDaemon) y los spies de los tests.
// Definida en el lado consumidor (cmd/), SOLID — el paquete daemon nunca la
// ve (G5: daemon queda HTTP puro).
type scanRunner interface {
	Run(ctx context.Context, opts claude.ScanOptions) (claude.ScanResult, error)
}

// runScanLoop ejecuta el scanner periódicamente (REQ-E, D7): time.Ticker
// con Stop en ctx.Done() (patrón canónico). Los tests lo corren con
// interval 1ms y un spy; el daemon lo lanza vía startScanTicker con el
// MISMO scanner inyectado en Deps (G5).
func runScanLoop(ctx context.Context, interval time.Duration, scanner scanRunner, logger *log.Logger) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			res, err := scanner.Run(ctx, claude.ScanOptions{Threshold: defaultScanThreshold})
			if err != nil {
				logger.Printf("scan-claude: %v", err)
			} else {
				logger.Printf("scan-claude: %d escaneados, %d sincronizados, %d salteados, %d errores",
					res.Scanned, res.Synced, res.Skipped, res.Errors)
			}
		}
	}
}

// startScanTicker lanza el escaneo periódico del daemon (T-15, D7): no-op
// si --scan-claude está off (SC-13 — cero scans automáticos). On → goroutine
// con runScanLoop sobre el MISMO scanner de la composición root (D1); el
// ctx de signal.NotifyContext (SIGINT/SIGTERM) lo detiene junto al daemon.
func startScanTicker(ctx context.Context, f daemonFlags, scanner scanRunner, logger *log.Logger) {
	if !f.scanClaude {
		return
	}
	go runScanLoop(ctx, f.scanInterval, scanner, logger)
}

// opencodeScanRunner es el homólogo de scanRunner para opencode.db
// (ADR-0016): la implementa *opencode.Scanner (composición root en
// runDaemon) y los spies de los tests.
type opencodeScanRunner interface {
	Run(ctx context.Context, opts opencode.ScanOptions) (opencode.ScanResult, error)
}

// runOpencodeScanLoop es el homólogo de runScanLoop para opencode.db.
func runOpencodeScanLoop(ctx context.Context, interval time.Duration, scanner opencodeScanRunner, logger *log.Logger) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			res, err := scanner.Run(ctx, opencode.ScanOptions{Threshold: defaultScanThreshold})
			if err != nil {
				logger.Printf("scan-opencode: %v", err)
			} else {
				logger.Printf("scan-opencode: %d escaneados, %d sincronizados, %d salteados, %d errores",
					res.Scanned, res.Synced, res.Skipped, res.Errors)
			}
		}
	}
}

// startOpencodeScanTicker es el homólogo de startScanTicker para
// opencode.db (ADR-0016): no-op si --scan-opencode está off.
func startOpencodeScanTicker(ctx context.Context, f daemonFlags, scanner opencodeScanRunner, logger *log.Logger) {
	if !f.scanOpencode {
		return
	}
	go runOpencodeScanLoop(ctx, f.scanOpencodeInterval, scanner, logger)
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
	daily := fs.Bool("daily", false, "agrupar por día UTC (estilo ccusage)")
	days := fs.Int("days", 14, "cantidad de días con --daily")
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("stats: %w", err)
	}

	var pid *int64
	if *projectID > 0 {
		pid = projectID
	}
	if *daily {
		rep, err := c.DailyStats(ctx, pid, *days)
		if err != nil {
			return fmt.Errorf("stats --daily: %w", err)
		}
		fmt.Fprint(stdout, daemon.RenderDailyStats(rep))
		return nil
	}

	q := daemon.StatsQuery{ProjectID: pid}
	from, to, err := daemon.ParseStatsRange(*fromRaw, *toRaw)
	if err != nil {
		return fmt.Errorf("stats: %w", err)
	}
	q.From, q.To = from, to

	st, err := c.Stats(ctx, q)
	if err != nil {
		return fmt.Errorf("stats: %w", err)
	}
	fmt.Fprint(stdout, daemon.RenderStats(st))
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
	// renderiza el envelope con daemon.RenderContextEnvelope (espejo del shim, Q3).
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
	fmt.Fprint(stdout, daemon.RenderContextEnvelope(env))
	return nil
}

// --- memory list / search --------------------------------------------------

// cmdMemory despacha `memwallet memory list|search`.
func cmdMemory(ctx context.Context, args []string, c *daemon.Client, stdout io.Writer) error {
	if len(args) == 0 {
		return errors.New("memory: uso: memwallet memory list|search <args>")
	}
	switch args[0] {
	case "list":
		return cmdMemoryList(ctx, args[1:], c, stdout)
	case "search":
		return cmdMemorySearch(ctx, args[1:], c, stdout)
	case "supersede":
		return cmdMemorySupersede(ctx, args[1:], c, stdout)
	case "history":
		return cmdMemoryHistory(ctx, args[1:], c, stdout)
	case "export":
		return cmdMemoryExport(ctx, args[1:], c, stdout)
	case "import":
		return cmdMemoryImport(ctx, args[1:], c, stdout)
	default:
		return errors.New("memory: uso: memwallet memory list|search|supersede|history|export|import <args>")
	}
}

func cmdMemoryList(ctx context.Context, args []string, c *daemon.Client, stdout io.Writer) error {
	fs := flag.NewFlagSet("memory list", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	projectID := fs.Int64("project", 0, "filtrar por proyecto")
	sessionID := fs.Int64("session", 0, "filtrar por sesión")
	mType := fs.String("type", "", "fact|pattern|lesson|decision")
	mScope := fs.String("scope", "", "project|sprint|session")
	limit := fs.Int("limit", 0, "límite de resultados (default 20)")
	if err := fs.Parse(args); err != nil {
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
	fmt.Fprint(stdout, daemon.RenderMemoryList(list, 120))
	return nil
}

func cmdMemorySearch(ctx context.Context, args []string, c *daemon.Client, stdout io.Writer) error {
	fs := flag.NewFlagSet("memory search", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	projectID := fs.Int64("project", 0, "filtrar por proyecto")
	limit := fs.Int("limit", 0, "límite de resultados (default 20)")
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("memory search: %w", err)
	}
	if fs.NArg() == 0 {
		return errors.New("memory search: falta la consulta (uso: memwallet memory search \"query\")")
	}
	var pid *int64
	if *projectID > 0 {
		pid = projectID
	}
	res, err := c.SearchMemories(ctx, fs.Arg(0), pid, *limit)
	if err != nil {
		return fmt.Errorf("memory search: %w", err)
	}
	fmt.Fprint(stdout, daemon.RenderSearchResults(res, 120))
	return nil
}

func cmdMemorySupersede(ctx context.Context, args []string, c *daemon.Client, stdout io.Writer) error {
	if len(args) == 0 {
		return errors.New("memory supersede: uso: memwallet memory supersede <old_id> --by <new_id> [--reason <txt>]")
	}
	oldID, err := strconv.ParseInt(args[0], 10, 64)
	if err != nil || oldID <= 0 {
		return fmt.Errorf("memory supersede: id inválido %q", args[0])
	}
	fs := flag.NewFlagSet("memory supersede", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	byID := fs.Int64("by", 0, "id de la memoria nueva que reemplaza")
	reason := fs.String("reason", "", "motivo opcional")
	if err := fs.Parse(args[1:]); err != nil {
		return fmt.Errorf("memory supersede: %w", err)
	}
	if *byID <= 0 {
		return errors.New("memory supersede: --by <new_id> requerido")
	}
	res, err := c.InvalidateMemory(ctx, oldID, *byID, *reason)
	if err != nil {
		return fmt.Errorf("memory supersede: %w", err)
	}
	fmt.Fprintf(stdout, "memoria #%d reemplazada por #%d (%s)\n", res.InvalidatedID, res.SupersededByID, res.Status)
	return nil
}

func cmdMemoryHistory(ctx context.Context, args []string, c *daemon.Client, stdout io.Writer) error {
	if len(args) == 0 {
		return errors.New("memory history: falta el id (uso: memwallet memory history <id>)")
	}
	id, err := strconv.ParseInt(args[0], 10, 64)
	if err != nil || id <= 0 {
		return fmt.Errorf("memory history: id inválido %q", args[0])
	}
	res, err := c.MemoryHistory(ctx, id)
	if err != nil {
		return fmt.Errorf("memory history: %w", err)
	}
	fmt.Fprint(stdout, daemon.RenderMemoryHistory(res))
	return nil
}

func cmdMemoryExport(ctx context.Context, args []string, c *daemon.Client, stdout io.Writer) error {
	fs := flag.NewFlagSet("memory export", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	filePath := fs.String("file", "", "ruta destino JSONL (default .memwallet/memory.jsonl)")
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("memory export: %w", err)
	}
	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("memory export: getwd: %w", err)
	}
	res, err := c.ExportMemories(ctx, daemon.TeamSyncRequest{
		ProjectName: filepath.Base(cwd),
		RootPath:    cwd,
		FilePath:    *filePath,
	})
	if err != nil {
		return fmt.Errorf("memory export: %w", err)
	}
	fmt.Fprintf(stdout, "exportadas %d memorias (%d omitidas) en %s\n", res.Exported, res.Skipped, res.Path)
	return nil
}

func cmdMemoryImport(ctx context.Context, args []string, c *daemon.Client, stdout io.Writer) error {
	fs := flag.NewFlagSet("memory import", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	filePath := fs.String("file", "", "ruta origen JSONL (default .memwallet/memory.jsonl)")
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("memory import: %w", err)
	}
	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("memory import: getwd: %w", err)
	}
	res, err := c.ImportMemories(ctx, daemon.TeamSyncRequest{
		ProjectName: filepath.Base(cwd),
		RootPath:    cwd,
		FilePath:    *filePath,
	})
	if err != nil {
		return fmt.Errorf("memory import: %w", err)
	}
	fmt.Fprintf(stdout, "importadas %d memorias (%d omitidas, %d inválidas) desde %s\n", res.Imported, res.Skipped, res.Invalid, res.Path)
	return nil
}

func cmdFriction(ctx context.Context, args []string, c *daemon.Client, stdout io.Writer) error {
	if len(args) == 0 || args[0] != "analyze" {
		return errors.New("friction: uso: memwallet friction analyze --transcript <path> [--auto-extract]")
	}
	fs := flag.NewFlagSet("friction analyze", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	transcriptPath := fs.String("transcript", "", "ruta al transcript JSONL de Claude Code")
	autoExtract := fs.Bool("auto-extract", false, "extraer y persistir lección del episodio")
	if err := fs.Parse(args[1:]); err != nil {
		return fmt.Errorf("friction analyze: %w", err)
	}
	if *transcriptPath == "" {
		return errors.New("friction analyze: --transcript <path> es requerido")
	}
	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("friction analyze: getwd: %w", err)
	}
	res, err := c.AnalyzeEpisodes(ctx, daemon.AnalyzeEpisodesRequest{
		ProjectName:    filepath.Base(cwd),
		RootPath:       cwd,
		TranscriptPath: *transcriptPath,
		AutoExtract:    *autoExtract,
	})
	if err != nil {
		return fmt.Errorf("friction analyze: %w", err)
	}
	fmt.Fprint(stdout, daemon.RenderAnalyzeEpisodes(res))
	return nil
}

// --- sprint (Fase 3A: SCRUM + Token Burndown, REQ-S1..S3) ------------------

func cmdSprint(ctx context.Context, args []string, c *daemon.Client, stdout io.Writer) error {
	if len(args) == 0 {
		return errors.New("sprint: uso: memwallet sprint start|status|close|report")
	}
	switch args[0] {
	case "start":
		if len(args) < 2 || args[1] == "" {
			return errors.New("sprint start: falta el objetivo (uso: memwallet sprint start \"objetivo\")")
		}
		cwd, err := os.Getwd()
		if err != nil {
			return fmt.Errorf("sprint start: cwd: %w", err)
		}
		sp, err := c.StartSprint(ctx, daemon.StartSprintRequest{
			ProjectName: filepath.Base(cwd),
			RootPath:    cwd,
			Goal:        args[1],
		})
		if err != nil {
			return fmt.Errorf("sprint start: %w", err)
		}
		fmt.Fprintf(stdout, "sprint #%d iniciado (%s): %s\n", sp.ID, sp.Status, sp.Goal)
		return nil
	case "status":
		sp, err := resolveActiveSprintForCwd(ctx, c)
		if err != nil {
			var apiErr *daemon.APIError
			if errors.As(err, &apiErr) && apiErr.Code == "not_found" {
				fmt.Fprintln(stdout, "sin sprint activo para este proyecto")
				return nil
			}
			return fmt.Errorf("sprint status: %w", err)
		}
		rep, err := c.SprintReport(ctx, sp.ID)
		if err != nil {
			return fmt.Errorf("sprint status: %w", err)
		}
		fmt.Fprint(stdout, daemon.RenderSprintReport(rep))
		return nil
	case "close":
		id, err := parseSprintIDOrActive(ctx, args[1:], "sprint close", c)
		if err != nil {
			return err
		}
		res, err := c.CloseSprint(ctx, id)
		if err != nil {
			return fmt.Errorf("sprint close: %w", err)
		}
		fmt.Fprintf(stdout, "sprint #%d cerrado (promovidas=%d, archivadas=%d, conservadas=%d)\n\n",
			res.Sprint.ID, len(res.PromotedIDs), len(res.ArchivedIDs), res.KeptCount)
		fmt.Fprint(stdout, daemon.RenderSprintReport(res.Report))
		return nil
	case "report":
		id, err := parseSprintIDOrActive(ctx, args[1:], "sprint report", c)
		if err != nil {
			return err
		}
		rep, err := c.SprintReport(ctx, id)
		if err != nil {
			return fmt.Errorf("sprint report: %w", err)
		}
		fmt.Fprint(stdout, daemon.RenderSprintReport(rep))
		return nil
	default:
		return errors.New("sprint: uso: memwallet sprint start|status|close|report")
	}
}

func resolveActiveSprintForCwd(ctx context.Context, c *daemon.Client) (daemon.SprintResponse, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return daemon.SprintResponse{}, err
	}
	return c.ActiveSprint(ctx, cwd)
}

func parseSprintIDOrActive(ctx context.Context, args []string, cmdName string, c *daemon.Client) (int64, error) {
	fs := flag.NewFlagSet(cmdName, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	id := fs.Int64("id", 0, "id del sprint (default: sprint activo del cwd)")
	if err := fs.Parse(args); err != nil {
		return 0, fmt.Errorf("%s: %w", cmdName, err)
	}
	if *id > 0 {
		return *id, nil
	}
	sp, err := resolveActiveSprintForCwd(ctx, c)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", cmdName, err)
	}
	return sp.ID, nil
}

// --- connect universal (RF-9, ADR-0023) ------------------------------------

// cmdConnect despacha `memwallet connect <cliente|all|print>` preservando
// `memwallet connect opencode` para instalar el shim embebido (RF-9) y
// registrando MCP v2 de forma no destructiva e idempotente en los 6 clientes.
func cmdConnect(args []string, stdout io.Writer) error {
	if len(args) == 0 {
		return errors.New("connect: uso: memwallet connect <antigravity|codex|cursor|windsurf|claude|opencode|all|print> [--dry-run] [--command <bin>] [--mcp]")
	}
	targetRaw := args[0]
	fs := flag.NewFlagSet("connect", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	dryRun := fs.Bool("dry-run", false, "mostrar el cambio sin escribir en disco")
	command := fs.String("command", "memwallet", "binario a registrar en command del cliente MCP")
	withMCP := fs.Bool("mcp", false, "en connect opencode, registrar también el bloque MCP en opencode.json")
	if err := fs.Parse(args[1:]); err != nil {
		return fmt.Errorf("connect: %w", err)
	}
	if fs.NArg() != 0 {
		return errors.New("connect: uso: memwallet connect <antigravity|codex|cursor|windsurf|claude|opencode|all|print> [--dry-run] [--command <bin>] [--mcp]")
	}

	if targetRaw == "print" {
		fmt.Fprintln(stdout, connect.RenderGenericSnippet(*command))
		return nil
	}

	opts := connect.Options{
		Command: *command,
		Args:    []string{"mcp-serve"},
		DryRun:  *dryRun,
	}

	if targetRaw == "all" {
		statuses := connect.DetectAll(runtime.GOOS, os.Getenv, "")
		connectedCount := 0
		for _, st := range statuses {
			if !st.ConfigExists {
				fmt.Fprintf(stdout, "[skip] %s (%s no existe)\n", st.Target, st.ConfigPath)
				continue
			}
			res, err := connect.Connect(st.Target, opts)
			if err != nil {
				return fmt.Errorf("connect %s: %w", st.Target, err)
			}
			printConnectResult(stdout, res)
			connectedCount++
		}
		if connectedCount == 0 {
			fmt.Fprintln(stdout, "no se detectó configuración existente; usá 'memwallet connect <cliente>' o 'memwallet connect print'")
		}
		return nil
	}

	target, err := connect.ParseTarget(targetRaw)
	if err != nil {
		return err
	}

	if target == connect.TargetOpenCode && !*dryRun {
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
		if !*withMCP {
			return nil
		}
		fmt.Fprintln(stdout)
	}

	res, err := connect.Connect(target, opts)
	if err != nil {
		return fmt.Errorf("connect %s: %w", target, err)
	}
	printConnectResult(stdout, res)
	return nil
}

func printConnectResult(stdout io.Writer, res connect.Result) {
	switch {
	case res.DryRun && res.Changed:
		fmt.Fprintf(stdout, "[dry-run] %s -> %s\n%s", res.Target, res.ConfigPath, res.Preview)
	case !res.Changed:
		fmt.Fprintf(stdout, "[ok] %s ya conectado en %s (sin cambios)\n", res.Target, res.ConfigPath)
	case res.BackedUp:
		fmt.Fprintf(stdout, "[ok] %s conectado en %s (backup .bak creado)\n", res.Target, res.ConfigPath)
	default:
		fmt.Fprintf(stdout, "[ok] %s conectado en %s\n", res.Target, res.ConfigPath)
	}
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

// --- sync claude (REQ-A, T-14) ----------------------------------------------

// cmdSyncClaude implementa `memwallet sync claude` (REQ-A): el escaneo manual
// de los transcripts de Claude Code en ~/.claude/projects/*/ — la red de
// seguridad de la contabilidad cuando el hook SessionEnd no alcanza (bugs CC
// #30217/#20612/#14760). Habla SOLO con el daemon vía Client.SyncClaude
// (SC-11, ADR-0011): los filtros del scan viajan en el body del contrato y la
// validación semántica la hace el daemon (400 → *APIError con el detalle,
// tabla de errores del design). Flags (design §Config/habilitación):
//
//	--dry-run             lista las sesiones a sincronizar SIN escribir (SC-1)
//	--project <path>      filtra por prefijo del cwd derivado (D9)
//	--since RFC3339       solo transcripts con actividad posterior
//	--force               ignora el umbral de actividad (mantiene el dedupe)
//	--threshold <horas>   umbral de actividad (default 24h, G2)
//
// newClient es el factory inyectable (los tests apuntan a su daemon con nil
// → gana syncClaudeClient, D3: timeout de headroom sobre el budget del
// handler).
func cmdSyncClaude(ctx context.Context, args []string, newClient func() *daemon.Client, stdout io.Writer) error {
	if len(args) == 0 || args[0] != "claude" {
		return errors.New("sync: uso: memwallet sync claude [--dry-run] [--project <path>] [--since RFC3339] [--force] [--threshold <horas>]")
	}
	fs := flag.NewFlagSet("sync claude", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	dryRun := fs.Bool("dry-run", false, "listar las sesiones a sincronizar sin escribir (SC-1)")
	project := fs.String("project", "", "filtrar por prefijo del cwd derivado (D9)")
	sinceRaw := fs.String("since", "", "solo transcripts con actividad posterior a RFC3339")
	force := fs.Bool("force", false, "ignorar el umbral de actividad (mantiene el dedupe)")
	thresholdHours := fs.Int("threshold", 0, "umbral de actividad en horas (default 24h, G2)")
	if err := fs.Parse(args[1:]); err != nil {
		return fmt.Errorf("sync claude: %w", err)
	}

	// El daemon valida since (RFC3339) y threshold (>= 0) → 400; el detalle
	// del *APIError llega al usuario vía el error del comando (exit 1).
	resp, err := newClient().SyncClaude(ctx, daemon.SyncClaudeRequest{
		DryRun:         *dryRun,
		Project:        *project,
		Since:          *sinceRaw,
		Force:          *force,
		ThresholdHours: *thresholdHours,
	})
	if err != nil {
		return fmt.Errorf("sync claude: %w", err)
	}

	fmt.Fprintf(stdout, "scanned: %d, sincronizados: %d, saltados: %d, errores: %d\n",
		resp.Scanned, resp.Synced, resp.Skipped, resp.Errors)
	for _, s := range resp.Sessions {
		fmt.Fprintf(stdout, "  %s\n", s)
	}
	return nil
}

// --- sync opencode (ADR-0016) ------------------------------------------------

// cmdSyncOpencode implementa `memwallet sync opencode` (ADR-0016): el
// escaneo manual/periódico de opencode.db — reemplaza la dependencia del
// push en vivo del shim (que exige el daemon corriendo en el instante
// exacto del evento) por una fuente de verdad leída de la base local de
// OpenCode. Mismo shape de flags y mismo criterio de errores que
// cmdSyncClaude (Client.SyncOpencode, ADR-0011: nunca SQL directo).
func cmdSyncOpencode(ctx context.Context, args []string, newClient func() *daemon.Client, stdout io.Writer) error {
	if len(args) == 0 || args[0] != "opencode" {
		return errors.New("sync: uso: memwallet sync opencode [--dry-run] [--project <path>] [--since RFC3339] [--force] [--threshold <horas>]")
	}
	fs := flag.NewFlagSet("sync opencode", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	dryRun := fs.Bool("dry-run", false, "listar las sesiones a sincronizar sin escribir")
	project := fs.String("project", "", "filtrar por prefijo del directory de la sesión")
	sinceRaw := fs.String("since", "", "solo sesiones con actividad posterior a RFC3339")
	force := fs.Bool("force", false, "ignorar el umbral de actividad (mantiene el dedupe)")
	thresholdHours := fs.Int("threshold", 0, "umbral de actividad en horas (default 24h)")
	if err := fs.Parse(args[1:]); err != nil {
		return fmt.Errorf("sync opencode: %w", err)
	}

	resp, err := newClient().SyncOpencode(ctx, daemon.SyncOpencodeRequest{
		DryRun:         *dryRun,
		Project:        *project,
		Since:          *sinceRaw,
		Force:          *force,
		ThresholdHours: *thresholdHours,
	})
	if err != nil {
		return fmt.Errorf("sync opencode: %w", err)
	}

	fmt.Fprintf(stdout, "scanned: %d, sincronizados: %d, saltados: %d, errores: %d\n",
		resp.Scanned, resp.Synced, resp.Skipped, resp.Errors)
	for _, s := range resp.Sessions {
		fmt.Fprintf(stdout, "  %s\n", s)
	}
	return nil
}

// --- sync codex (ADR-0023) -------------------------------------------------

// cmdSyncCodex implementa `memwallet sync codex`: escanea
// ~/.codex/sessions/**/rollout-*.jsonl y sincroniza sesiones vía
// POST /v1/sync/codex (Client.SyncCodex, ADR-0011).
func cmdSyncCodex(ctx context.Context, args []string, newClient func() *daemon.Client, stdout io.Writer) error {
	if len(args) == 0 || args[0] != "codex" {
		return errors.New("sync: uso: memwallet sync codex [--dry-run] [--project <path>] [--since RFC3339] [--force] [--threshold <horas>]")
	}
	fs := flag.NewFlagSet("sync codex", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	dryRun := fs.Bool("dry-run", false, "listar las sesiones a sincronizar sin escribir")
	project := fs.String("project", "", "filtrar por prefijo del cwd de la sesión")
	sinceRaw := fs.String("since", "", "solo sesiones con actividad posterior a RFC3339")
	force := fs.Bool("force", false, "ignorar el umbral de actividad (mantiene el dedupe)")
	thresholdHours := fs.Int("threshold", 0, "umbral de actividad en horas (default 24h)")
	if err := fs.Parse(args[1:]); err != nil {
		return fmt.Errorf("sync codex: %w", err)
	}

	resp, err := newClient().SyncCodex(ctx, daemon.SyncCodexRequest{
		DryRun:         *dryRun,
		Project:        *project,
		Since:          *sinceRaw,
		Force:          *force,
		ThresholdHours: *thresholdHours,
	})
	if err != nil {
		return fmt.Errorf("sync codex: %w", err)
	}

	fmt.Fprintf(stdout, "scanned: %d, sincronizados: %d, saltados: %d, errores: %d\n",
		resp.Scanned, resp.Synced, resp.Skipped, resp.Errors)
	for _, s := range resp.Sessions {
		fmt.Fprintf(stdout, "  %s\n", s)
	}
	return nil
}

// --- doctor / bench (Fase 4, ADR-0021) -------------------------------------

func cmdDoctor(ctx context.Context, args []string, c *daemon.Client, stdout io.Writer) error {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	asJSON := fs.Bool("json", false, "imprimir salida en JSON")
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("doctor: %w", err)
	}
	rep := doctor.Run(ctx, doctor.Deps{
		HealthCheck: func(hctx context.Context) (string, error) {
			h, err := c.Health(hctx)
			if err != nil {
				return "", err
			}
			return h.Version, nil
		},
		Getenv:      os.Getenv,
		DataDir:     paths.DataDir,
		DBPath:      paths.DBPath,
		OpenCodeDir: opencode.PluginsDir,
		ClaudePath:  paths.ClaudeSettingsPath,
		Stat:        os.Stat,
		ReadFile:    os.ReadFile,
		MCPStatus: func() (connected, detected []string) {
			for _, st := range connect.DetectAll(runtime.GOOS, os.Getenv, "") {
				if st.ConfigExists {
					detected = append(detected, string(st.Target))
				}
				if st.Connected {
					connected = append(connected, string(st.Target))
				}
			}
			return connected, detected
		},
	})
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(rep); err != nil {
			return fmt.Errorf("doctor: encode json: %w", err)
		}
	} else {
		fmt.Fprint(stdout, doctor.Render(rep))
	}
	if rep.Fail > 0 {
		return fmt.Errorf("doctor: %d check(s) fallaron", rep.Fail)
	}
	return nil
}

func cmdBench(ctx context.Context, args []string, c *daemon.Client, stdout io.Writer) error {
	fs := flag.NewFlagSet("bench", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fromDB := fs.Bool("from-db", false, "auditar métricas reales vía daemon local")
	asJSON := fs.Bool("json", false, "imprimir salida en JSON")
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("bench: %w", err)
	}
	if *fromDB {
		rep, err := bench.RunLive(ctx, c)
		if err != nil {
			return err
		}
		if *asJSON {
			enc := json.NewEncoder(stdout)
			enc.SetIndent("", "  ")
			return enc.Encode(rep)
		}
		fmt.Fprint(stdout, bench.RenderLive(rep))
		return nil
	}

	rep, err := bench.RunSynthetic(ctx)
	if err != nil {
		return err
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(rep); err != nil {
			return fmt.Errorf("bench: encode json: %w", err)
		}
	} else {
		fmt.Fprint(stdout, bench.RenderSynthetic(rep))
	}
	if !rep.Passed {
		return errors.New("bench: algún gate KPI no pasó")
	}
	return nil
}

// buildAutoFrictionHook conecta SessionEnd/sync claude con el detector de fricción:
// solo persiste episodios resueltos con FrictionScore >= 2.0 y extrae lecciones redactadas.
func buildAutoFrictionHook(epRepo *store.EpisodeRepo, extSvc *extractor.Service, memSvc *memory.Service, logger *log.Logger) func(context.Context, claude.SyncedSessionInfo) error {
	detector := friction.New(friction.DefaultConfig())
	return func(ctx context.Context, info claude.SyncedSessionInfo) error {
		if info.TranscriptPath == "" || info.ProjectID <= 0 {
			return nil
		}
		f, err := os.Open(info.TranscriptPath)
		if err != nil {
			return fmt.Errorf("auto-friction open transcript: %w", err)
		}
		defer func() { _ = f.Close() }()

		events, err := claude.ParseToolEvents(f)
		if err != nil {
			return fmt.Errorf("auto-friction parse events: %w", err)
		}
		ep := detector.Analyze(events)
		if !ep.Detected || !ep.Resolved || ep.FrictionScore < 2.0 {
			return nil
		}

		sigBytes, err := json.Marshal(ep.Signals)
		if err != nil {
			return fmt.Errorf("auto-friction marshal signals: %w", err)
		}
		sessID := info.SessionID
		savedEp, err := epRepo.SaveEpisode(ctx, store.SaveEpisodeParams{
			ProjectID:   info.ProjectID,
			SessionID:   &sessID,
			Kind:        ep.Kind,
			Severity:    ep.Severity,
			Summary:     ep.Summary,
			SignalCount: ep.SignalCount,
			SignalsJSON: string(sigBytes),
			Resolved:    ep.Resolved,
		})
		if err != nil {
			return fmt.Errorf("auto-friction save episode: %w", err)
		}

		extRes, err := extSvc.Extract(ctx, extractor.Input{
			ProjectID: info.ProjectID,
			Episode:   ep,
		})
		if err != nil {
			return fmt.Errorf("auto-friction extract: %w", err)
		}
		for _, cand := range extRes.Memories {
			if _, sErr := memSvc.SaveMemoryAndResolve(ctx, store.SaveMemoryParams{
				ProjectID:  info.ProjectID,
				SessionID:  &sessID,
				EpisodeID:  &savedEp.ID,
				Type:       cand.Type,
				Scope:      cand.Scope,
				Source:     "claude-code",
				Content:    cand.Content,
				Tags:       cand.Tags,
				Confidence: cand.Confidence,
			}); sErr != nil {
				return fmt.Errorf("auto-friction save memory: %w", sErr)
			}
		}
		if logger != nil {
			logger.Printf("auto-friction: sesión #%d → episodio #%d (score=%.1f, lecciones=%d)",
				info.SessionID, savedEp.ID, ep.FrictionScore, len(extRes.Memories))
		}
		return nil
	}
}
