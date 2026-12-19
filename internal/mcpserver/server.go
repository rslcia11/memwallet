package mcpserver

import (
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"memwallet/internal/buildinfo"
	"memwallet/internal/daemon"
)

// serverInstructions guía de forma concisa a cualquier cliente MCP compatible
// (Antigravity, Codex, Cursor, Windsurf, Claude, OpenCode) sin exigir reglas manuales.
const serverInstructions = "memwallet provides local-first project memory and token/cost accounting. " +
	"Call context(root_path) when starting work in a project, and memory_search before re-investigating architecture or past bugs. " +
	"Save durable decisions, lessons, or patterns with remember(root_path, content, type, scope, tags); avoid saving ephemeral chatter. " +
	"Use memory_evolve to inspect lineage or supersede outdated memories, sprint to manage active SCRUM sprints, and stats for summary or daily token/cost metrics."

func boolPtr(b bool) *bool { return &b }

// Build arma el *mcp.Server v2 con exactamente 7 tools consolidados de alta intención
// siguiendo las guías de diseño de agentes (ADR-0017, ADR-0023): bajo overhead de
// tokens, ServerOptions.Instructions y ToolAnnotations precisas (OpenWorldHint=false).
func Build(client *daemon.Client, supervisor *DaemonSupervisor) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{
		Name:    "memwallet",
		Version: buildinfo.Version,
	}, &mcp.ServerOptions{
		Instructions: serverInstructions,
	})

	tools := &Tools{Client: client, Supervisor: supervisor}

	mcp.AddTool(server, &mcp.Tool{
		Name:        "context",
		Description: "Retrieve cache-aware project context (stable project memories + latest session note) for root_path. Call once when starting or resuming work; do not use for broad keyword lookup (use memory_search instead).",
		Annotations: &mcp.ToolAnnotations{
			Title:         "Get Project Context",
			ReadOnlyHint:  true,
			OpenWorldHint: boolPtr(false),
		},
	}, tools.Context)

	mcp.AddTool(server, &mcp.Tool{
		Name:        "remember",
		Description: "Persist a redacted project memory (decision, lesson, pattern, or fact) with optional scope and tags. Use for durable insights that prevent future friction or drift; secrets are redacted automatically before storage.",
		Annotations: &mcp.ToolAnnotations{
			Title:           "Save Memory",
			DestructiveHint: boolPtr(false),
			OpenWorldHint:   boolPtr(false),
		},
	}, tools.Remember)

	mcp.AddTool(server, &mcp.Tool{
		Name:        "memory_search",
		Description: "Search active memories using FTS5 BM25 (plus optional hybrid RRF embeddings) weighted by vitality. Tolerates accents; use when looking up specific prior decisions, bugs, or patterns.",
		Annotations: &mcp.ToolAnnotations{
			Title:         "Search Memories",
			ReadOnlyHint:  true,
			OpenWorldHint: boolPtr(false),
		},
	}, tools.MemorySearch)

	mcp.AddTool(server, &mcp.Tool{
		Name:        "memory_list",
		Description: "List stored memories with optional filters (project_id, type, scope, limit). Use for browsing recent records when you do not have a search query.",
		Annotations: &mcp.ToolAnnotations{
			Title:         "List Memories",
			ReadOnlyHint:  true,
			OpenWorldHint: boolPtr(false),
		},
	}, tools.MemoryList)

	mcp.AddTool(server, &mcp.Tool{
		Name:        "memory_evolve",
		Description: "Inspect or update memory lineage without deleting history. Set action='history' with memory_id to view evolution, or action='supersede' with memory_id and superseded_by_id to mark an older memory replaced.",
		Annotations: &mcp.ToolAnnotations{
			Title:           "Evolve Memory Lineage",
			DestructiveHint: boolPtr(false),
			OpenWorldHint:   boolPtr(false),
		},
	}, tools.MemoryEvolve)

	mcp.AddTool(server, &mcp.Tool{
		Name:        "sprint",
		Description: "Manage SCRUM sprints and token burndown. Actions: 'status' (active sprint for root_path), 'start' (root_path + goal), 'report' (burndown for sprint_id), 'close' (retrospective promotion/archival for sprint_id).",
		Annotations: &mcp.ToolAnnotations{
			Title:           "Manage Sprint",
			DestructiveHint: boolPtr(false),
			OpenWorldHint:   boolPtr(false),
		},
	}, tools.Sprint)

	mcp.AddTool(server, &mcp.Tool{
		Name:        "stats",
		Description: "Report local token usage, cache hit rate, input:output ratio, and USD cost. Set mode='summary' (default) for totals/session/project breakdown or mode='daily' with optional days for daily rollups.",
		Annotations: &mcp.ToolAnnotations{
			Title:         "Get Token & Cost Stats",
			ReadOnlyHint:  true,
			OpenWorldHint: boolPtr(false),
		},
	}, tools.Stats)

	return server
}
