package mcpserver

import (
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"memwallet/internal/daemon"
)

// version del servidor MCP — no necesita seguir la versión de memwallet
// (v0.1.0, cmd/memwallet/cli.go): es la versión del PROTOCOLO expuesto,
// que hoy avanza junto al binario. Un solo lugar para pisarla si diverge.
const version = "0.1.0"

// Build arma el *mcp.Server con los 4 tools registrados (ADR-0017, design
// §Architecture Decisions: 5-8 tools recomendado, un tool por intención de
// usuario real). client es el MISMO daemon.Client que ya usa el CLI — Build
// no abre conexiones propias, solo registra handlers. supervisor puede ser
// nil (sin chequeo de salud del daemon antes de cada tool call); en
// producción (cmd/memwallet/cli.go) siempre se pasa uno.
func Build(client *daemon.Client, supervisor *DaemonSupervisor) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{
		Name:    "memwallet",
		Version: version,
	}, nil)

	tools := &Tools{Client: client, Supervisor: supervisor}

	mcp.AddTool(server, &mcp.Tool{
		Name:        "remember",
		Description: "Guarda una memoria del proyecto actual (RF-12): fricción/decisión/patrón que vale la pena recordar entre sesiones.",
	}, tools.Remember)

	mcp.AddTool(server, &mcp.Tool{
		Name:        "context",
		Description: "Recupera la última nota de contexto guardada para un proyecto (RF-6), el mismo texto que se inyectaría al retomar la sesión.",
	}, tools.Context)

	mcp.AddTool(server, &mcp.Tool{
		Name:        "memory_list",
		Description: "Lista memorias guardadas, con filtros opcionales por proyecto/tipo/scope (RF-12).",
	}, tools.MemoryList)

	mcp.AddTool(server, &mcp.Tool{
		Name:        "memory_search",
		Description: "Busca memorias relevantes por texto completo (FTS5 BM25 × vitalidad, REQ-M3).",
	}, tools.MemorySearch)

	mcp.AddTool(server, &mcp.Tool{
		Name:        "stats",
		Description: "Costo y tokens por sesión/proyecto, con % de cache hit (RF-11) — el diferenciador de memwallet frente a memoria sin contabilidad.",
	}, tools.Stats)

	return server
}
