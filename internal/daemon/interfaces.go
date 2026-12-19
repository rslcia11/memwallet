package daemon

import (
	"context"

	"memwallet/internal/claude"
	"memwallet/internal/codex"
	"memwallet/internal/opencode"
	"memwallet/internal/sprint"
	"memwallet/internal/store"
)

// Interfaces consumidor del store (seams Open/Closed, RNF-2, ADR-0008):
// chicas, definidas en el lado del consumidor (AGENTS.md), implementadas
// por los repos concretos de internal/store. El daemon NUNCA toca SQL
// (ADR-0011).
//
// Desvíos documentados del design §4:
//   - ListMemories no está acá: los handlers de memorias/context/close
//     consumen *memory.Service (nota apply B3 — punto único de redacción,
//     RF-13). El Service ya expone ListMemories/SaveMemory/LatestContext/
//     CloseSession.
//   - AddRequest usa store.AddRequestParams (nota apply B1 #2: store no
//     importa wallet — el daemon mapea wallet.Cost → params).
//   - Se agregó SessionByID y ProjectRepo (adición Batch 4, necesidad
//     real): el endpoint de requests necesita el modelo de la sesión y
//     los endpoints de context/memories resuelven el proyecto sin crear
//     sesión.
//   - ClaudeScanner (T-9, D6) es el seam del backfill: el daemon importa
//     claude (precedente: wallet.Pricer), el scanner concreto lo compone
//     la root (cmd/ y helpers de test), NUNCA el daemon.

// SessionRepo son las operaciones de sesiones que consume el daemon
// (RF-4, RF-5). Las implementa *store.SessionRepo.
type SessionRepo interface {
	CreateSession(ctx context.Context, p store.CreateSessionParams) (store.Session, error)
	CloseSession(ctx context.Context, id int64, note string) (store.ContextNote, error)
	SessionByID(ctx context.Context, id int64) (store.Session, error)
}

// RequestRepo son las operaciones de requests que consume el daemon
// (RF-1). Las implementa *store.RequestRepo. CostUSD nil = modelo sin
// tarifa (R4: fail-soft, cost_usd NULL — nunca rompe la sesión).
type RequestRepo interface {
	AddRequest(ctx context.Context, p store.AddRequestParams) (store.Request, error)
}

// ProjectRepo resuelve proyectos por root_path/name y hace el upsert
// (RF-4). Las implementa *store.ProjectRepo (adición Batch 4). ProjectByID
// alimenta el "404 proyecto" de GET /v1/memories?project_id= (design §3).
type ProjectRepo interface {
	ProjectByID(ctx context.Context, id int64) (store.Project, error)
	ProjectByRootPath(ctx context.Context, rootPath string) (store.Project, error)
	ProjectByName(ctx context.Context, name string) (store.Project, error)
	UpsertProject(ctx context.Context, name, rootPath string) (store.Project, error)
	ListProjects(ctx context.Context) ([]store.Project, error)
}

// StatsRepo son las operaciones de stats que consume el daemon (RF-11).
// Las implementa *store.StatsRepo.
type StatsRepo interface {
	Stats(ctx context.Context, q store.StatsQuery) (store.Stats, error)
	DailyStats(ctx context.Context, q store.DailyStatsQuery) ([]store.DailyStat, error)
}

// Store es la vista mínima del store que usa el daemon (design §4):
// migraciones al arrancar, verificación de vida (health) y cierre.
// Las implementa *store.Store.
type Store interface {
	Migrate() error
	Ping() error
	Close() error
}

// ClaudeScanner es el seam del backfill manual de transcripts de Claude
// Code (T-9, D6, ADR-0008): la implementa *claude.Scanner (composición
// root en cmd/ y en los helpers de test). El daemon solo la consume en
// POST /v1/sync/claude (REQ-C); NUNCA toca el filesystem ni el dominio
// claude directamente (mismo patrón que wallet.Pricer).
type ClaudeScanner interface {
	Run(ctx context.Context, opts claude.ScanOptions) (claude.ScanResult, error)
}

// OpencodeScanner es el seam del backfill de opencode.db (ADR-0016): la
// implementa *opencode.Scanner (composición root en cmd/ y en los helpers
// de test). El daemon solo la consume en POST /v1/sync/opencode; NUNCA
// toca opencode.db directamente (mismo patrón que ClaudeScanner).
type OpencodeScanner interface {
	Run(ctx context.Context, opts opencode.ScanOptions) (opencode.ScanResult, error)
}

// CodexScanner es el seam opcional del backfill de sesiones Codex CLI (ADR-0023).
type CodexScanner interface {
	Run(ctx context.Context, opts codex.ScanOptions) (codex.ScanResult, error)
}

// SprintService define el contrato del servicio SCRUM consumido por los
// endpoints /v1/sprints/* (Fase 3A, ADR-0019).
type SprintService interface {
	Start(ctx context.Context, projectName, rootPath, goal string) (store.Sprint, error)
	Active(ctx context.Context, rootPath string) (store.Sprint, error)
	Close(ctx context.Context, sprintID int64) (sprint.CloseResult, error)
	Report(ctx context.Context, sprintID int64) (store.SprintReport, error)
}

// EpisodeRepo define el contrato de persistencia de episodios de fricción (Fase 3B, ADR-0020).
type EpisodeRepo interface {
	SaveEpisode(ctx context.Context, p store.SaveEpisodeParams) (store.Episode, error)
	ListEpisodes(ctx context.Context, projectID int64, limit int) ([]store.Episode, error)
}
