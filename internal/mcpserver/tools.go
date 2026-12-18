// Package mcpserver expone memwallet como servidor MCP (ADR-0017): una
// fachada delgada de 4 tools sobre el daemon HTTP ya existente. Cero lógica
// de negocio nueva — cada tool llama a daemon.Client (la MISMA fuente de
// verdad que ya usan el CLI y el shim, ADR-0011: nunca SQL directo).
//
// Criterio de selección de tools (research 2026, design.md): un tool por
// intención real de un agente conversacional. Los endpoints de
// sesión/request/sync (plumbing que usan los hooks/shim automáticamente)
// quedan explícitamente fuera — un agente nunca los invoca directo.
package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"memwallet/internal/daemon"
)

// Tools agrupa los 4 handlers de tools sobre el Client del contrato /v1
// (RNF-4) — mismo patrón que el CLI (cmd/memwallet/cli.go), que también es
// un simple consumidor del contrato. Supervisor es opcional (nil = sin
// chequeo, comportamiento previo): cuando está seteado, cada handler lo usa
// para verificar/relevantar el daemon ANTES de llamar al Client (hallazgo
// de /code-review — EnsureRunning solo se llamaba una vez al arrancar
// mcp-serve; si el daemon moría a mitad de sesión, nadie lo detectaba ni
// lo relevantaba de nuevo). Barato en el caso común: un solo GET /v1/health
// con timeout corto cuando el daemon ya está sano.
type Tools struct {
	Client     *daemon.Client
	Supervisor *DaemonSupervisor
}

// ensureDaemon healthchequea/releventa el daemon antes de cada tool call
// (ver comentario de Tools.Supervisor). nil si no hace falta abortar el
// tool call; en ese caso el handler sigue normal.
func (t *Tools) ensureDaemon(ctx context.Context) *mcp.CallToolResult {
	if t.Supervisor == nil {
		return nil
	}
	if err := t.Supervisor.EnsureRunning(ctx); err != nil {
		return errResult("daemon no disponible: %v", err)
	}
	return nil
}

// textResult envuelve un texto plano como resultado exitoso de un tool.
func textResult(s string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: s}}}
}

// errResult marca el resultado como fallo de TOOL (IsError=true), no de
// protocolo: el handler devuelve (result, nil, nil) — nunca un error Go acá
// — para que la sesión del agente jamás se corte por un fallo del daemon
// (mismo principio R4 fail-soft que ya rige el resto del proyecto).
func errResult(format string, args ...any) *mcp.CallToolResult {
	return &mcp.CallToolResult{
		IsError: true,
		Content: []mcp.Content{&mcp.TextContent{Text: fmt.Sprintf(format, args...)}},
	}
}

// --- remember ---------------------------------------------------------------

// RememberArgs son los argumentos del tool "remember" (equivalente MCP de
// `memwallet remember`, RF-12). root_path es requerido: a diferencia del
// CLI (que resuelve el proyecto con os.Getwd() del proceso que lo invoca),
// mcp-serve es un proceso de larga vida que puede sobrevivir a varias
// sesiones/proyectos de Claude Code — el cwd del proceso no identifica de
// forma confiable "el proyecto actual" del agente. El agente sí lo sabe.
type RememberArgs struct {
	RootPath    string `json:"root_path" jsonschema:"ruta absoluta del proyecto actual"`
	ProjectName string `json:"project_name,omitempty" jsonschema:"nombre del proyecto (default: nombre de la carpeta de root_path)"`
	Content     string `json:"content" jsonschema:"la nota a recordar"`
}

func (t *Tools) Remember(ctx context.Context, _ *mcp.CallToolRequest, args RememberArgs) (*mcp.CallToolResult, any, error) {
	rootPath := strings.TrimSpace(args.RootPath)
	content := strings.TrimSpace(args.Content)
	if rootPath == "" {
		return errResult("remember: root_path es requerido"), nil, nil
	}
	if content == "" {
		return errResult("remember: content es requerido"), nil, nil
	}
	projectName := strings.TrimSpace(args.ProjectName)
	if projectName == "" {
		projectName = filepath.Base(rootPath)
	}
	if res := t.ensureDaemon(ctx); res != nil {
		return res, nil, nil
	}
	resp, err := t.Client.SaveMemory(ctx, daemon.SaveMemoryRequest{
		ProjectName: projectName,
		RootPath:    rootPath,
		Content:     content,
	})
	if err != nil {
		return errResult("remember: %v", err), nil, nil
	}
	return textResult(fmt.Sprintf("memoria #%d guardada (content_redacted: %s)",
		resp.MemoryID, resp.ContentRedacted)), nil, nil
}

// --- context ------------------------------------------------------------

// ContextArgs son los argumentos del tool "context" (equivalente MCP de
// `memwallet context preview`, RF-6/Q3). A diferencia del CLI, que primero
// resuelve un --project numérico a root_path vía ProjectByID, acá se pasa
// root_path directo: LatestContext ya lo acepta sin pasar por un ID
// (endpoint GET /v1/context?root_path=), y el agente conoce su cwd, no un
// ID interno de memwallet.
type ContextArgs struct {
	RootPath string `json:"root_path" jsonschema:"ruta absoluta del proyecto actual"`
}

func (t *Tools) Context(ctx context.Context, _ *mcp.CallToolRequest, args ContextArgs) (*mcp.CallToolResult, any, error) {
	rootPath := strings.TrimSpace(args.RootPath)
	if rootPath == "" {
		return errResult("context: root_path es requerido"), nil, nil
	}
	if res := t.ensureDaemon(ctx); res != nil {
		return res, nil, nil
	}
	env, err := t.Client.LatestContext(ctx, rootPath)
	if err != nil {
		// "no_context" (proyecto existe, sin nota) y "not_found" (el
		// proyecto ni se creó todavía — root_path nunca pasó por
		// remember) representan lo MISMO para el agente: nada que
		// inyectar. cmdContext del CLI no ve "not_found" acá porque
		// primero resuelve ProjectByID (que ya habría fallado antes); el
		// tool "context" no pasa por ese paso — root_path directo — así
		// que sí puede llegar sin que el proyecto exista aún.
		var apiErr *daemon.APIError
		if errors.As(err, &apiErr) && (apiErr.Code == "no_context" || apiErr.Code == "not_found") {
			return textResult("sin nota de contexto previa para este proyecto"), nil, nil
		}
		return errResult("context: %v", err), nil, nil
	}
	rendered := daemon.RenderContextEnvelope(env)
	if rendered == "" {
		return textResult("sin nota de contexto previa para este proyecto"), nil, nil
	}
	return textResult(rendered), nil, nil
}

// --- memory_list --------------------------------------------------------

// MemoryListArgs son los argumentos del tool "memory_list" (equivalente MCP
// de `memwallet memory list`, RF-12). ProjectID es NUMÉRICO y opcional —
// limitación real y documentada del contrato: GET /v1/memories filtra por
// project_id, no por root_path (a diferencia de /v1/context). Sin
// project_id, la lista no queda acotada a un proyecto — mismo comportamiento
// que el CLI cuando no se pasa --project (design §3, endpoint 7).
type MemoryListArgs struct {
	ProjectID int64  `json:"project_id,omitempty" jsonschema:"id numérico del proyecto; sin este filtro devuelve memorias de todos los proyectos"`
	Type      string `json:"type,omitempty" jsonschema:"fact|pattern|lesson|decision"`
	Scope     string `json:"scope,omitempty" jsonschema:"project|sprint|session"`
	Limit     int    `json:"limit,omitempty" jsonschema:"límite de resultados (default 20)"`
}

func (t *Tools) MemoryList(ctx context.Context, _ *mcp.CallToolRequest, args MemoryListArgs) (*mcp.CallToolResult, any, error) {
	q := daemon.ListMemoriesQuery{Type: args.Type, Scope: args.Scope, Limit: args.Limit}
	if args.ProjectID > 0 {
		q.ProjectID = &args.ProjectID
	}
	if res := t.ensureDaemon(ctx); res != nil {
		return res, nil, nil
	}
	list, err := t.Client.ListMemories(ctx, q)
	if err != nil {
		return errResult("memory_list: %v", err), nil, nil
	}
	// truncateAt=200 (vs. 120 en el CLI, daemon.RenderMemoryList): el
	// agente decide relevancia con más contexto por nota que un humano
	// escaneando terminal.
	return textResult(daemon.RenderMemoryList(list, 200)), nil, nil
}

// --- memory_search ----------------------------------------------------------

// MemorySearchArgs son los argumentos del tool "memory_search" (REQ-M3).
type MemorySearchArgs struct {
	Query     string `json:"query" jsonschema:"consulta de búsqueda FTS5 (tolera acentos)"`
	ProjectID int64  `json:"project_id,omitempty" jsonschema:"id numérico del proyecto (opcional)"`
	Limit     int    `json:"limit,omitempty" jsonschema:"límite de resultados (default 20)"`
}

func (t *Tools) MemorySearch(ctx context.Context, _ *mcp.CallToolRequest, args MemorySearchArgs) (*mcp.CallToolResult, any, error) {
	query := strings.TrimSpace(args.Query)
	if query == "" {
		return errResult("memory_search: query es requerido"), nil, nil
	}
	if res := t.ensureDaemon(ctx); res != nil {
		return res, nil, nil
	}
	var projectID *int64
	if args.ProjectID > 0 {
		projectID = &args.ProjectID
	}
	found, err := t.Client.SearchMemories(ctx, query, projectID, args.Limit)
	if err != nil {
		return errResult("memory_search: %v", err), nil, nil
	}
	return textResult(daemon.RenderSearchResults(found, 200)), nil, nil
}

// --- stats ----------------------------------------------------------------

// StatsArgs son los argumentos del tool "stats" (equivalente MCP de
// `memwallet stats`, RF-11) — el diferenciador de memwallet frente a
// Engram: costo medible por sesión/proyecto. Mismos filtros opcionales que
// el CLI (project_id numérico, from/to RFC3339).
type StatsArgs struct {
	ProjectID int64  `json:"project_id,omitempty" jsonschema:"id numérico del proyecto (opcional)"`
	From      string `json:"from,omitempty" jsonschema:"RFC3339, opcional"`
	To        string `json:"to,omitempty" jsonschema:"RFC3339, opcional"`
}

func (t *Tools) Stats(ctx context.Context, _ *mcp.CallToolRequest, args StatsArgs) (*mcp.CallToolResult, any, error) {
	q := daemon.StatsQuery{}
	if args.ProjectID > 0 {
		q.ProjectID = &args.ProjectID
	}
	from, to, err := daemon.ParseStatsRange(args.From, args.To)
	if err != nil {
		return errResult("stats: %v", err), nil, nil
	}
	q.From, q.To = from, to

	if res := t.ensureDaemon(ctx); res != nil {
		return res, nil, nil
	}
	st, err := t.Client.Stats(ctx, q)
	if err != nil {
		return errResult("stats: %v", err), nil, nil
	}
	return textResult(daemon.RenderStats(st)), nil, nil
}
