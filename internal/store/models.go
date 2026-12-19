package store

import "time"

// Structs de datos de la capa de datos (design §4). Timestamps se
// serializan como TEXT RFC3339Nano UTC (design §2); dinero como float64
// (REAL); tokens como int64 (INTEGER).

// Project es un proyecto agrupador de sesiones/memorias (RF-4). Se crea o
// actualiza por root_path (upsert), nunca se borra en v0.1.
type Project struct {
	ID        int64
	Name      string
	RootPath  string
	CreatedAt time.Time
}

// Session es una sesión de agente (RF-4). ended_at NULL = abierta.
// ExternalID es el id de sesión del transcript de CC (D1): NULL en las
// sesiones del shim de opencode; lo usan el syncer y el índice UNIQUE
// parcial idx_sessions_external_id para el dedupe por sessionId.
type Session struct {
	ID         int64
	ProjectID  int64
	SprintID   *int64 // NULL en v0.1 (SCRUM es Fase 2)
	Agent      string // 'opencode' | 'claude-code'
	Model      string // id de modelo, p.ej. 'kimi-k3'
	ExternalID *string
	StartedAt  time.Time
	EndedAt    *time.Time
}

// Request es un request de tokens registrado de una sesión (RF-1).
// CostUSD nil = modelo sin tarifa en config (R4: no rompe el registro).
type Request struct {
	ID               int64
	SessionID        int64
	TS               time.Time
	InputTokens      int64
	OutputTokens     int64
	CachedTokens     int64
	CacheWriteTokens int64
	CostUSD          *float64
	CacheHit         bool
}

// Memory es una nota/memoria persistida. Content SIEMPRE llega redactado
// desde el dominio (RF-13): el store NUNCA redacta (ADR-0006).
type Memory struct {
	ID            int64
	ProjectID     int64
	SessionID     *int64
	SprintID      *int64
	EpisodeID     *int64
	Type          string // fact|pattern|lesson|decision
	Scope         string // project|sprint|session
	Source        string // shim|manual
	Content       string
	Tags          []string
	Snippet       *string
	Confidence    float64
	Hits          int64 // decay (Fase 3)
	LastHitAt     *time.Time
	Vitality      float64 // decay (Fase 3)
	CreatedAt     time.Time
	InvalidatedAt *time.Time // Fase 2: contradicciones, nunca borrar
	InvalidatedBy *int64
	ContentHash   string
}

// Episode representa un episodio detectado (fricción, hallazgo o decisión) en un proyecto.
type Episode struct {
	ID          int64
	ProjectID   int64
	SessionID   *int64
	SprintID    *int64
	Kind        string // friction|breakthrough|decision
	Severity    string // low|medium|high
	Summary     string
	SignalCount int
	SignalsJSON string
	Resolved    bool
	CreatedAt   time.Time
}

// SaveEpisodeParams define los parámetros para persistir un episodio detectado.
type SaveEpisodeParams struct {
	ProjectID   int64
	SessionID   *int64
	SprintID    *int64
	Kind        string
	Severity    string
	Summary     string
	SignalCount int
	SignalsJSON string
	Resolved    bool
}

// Sprint representa un sprint SCRUM por proyecto (Fase 3A).
type Sprint struct {
	ID        int64
	ProjectID int64
	Goal      string
	Status    string // planned|active|closed
	StartedAt *time.Time
	ClosedAt  *time.Time
}

// SprintSessionStat es el desglose por sesión dentro de un SprintReport.
type SprintSessionStat struct {
	SessionID int64
	Model     string
	CostUSD   float64
	Requests  int64
}

// ModelCachedTokens acumula los tokens leídos de caché por modelo en un sprint
// para calcular el ahorro estimado con tarifas del wallet.
type ModelCachedTokens struct {
	Model        string
	CachedTokens int64
}

// SprintReport consolida la economía de tokens y el ciclo de vida de memorias
// de un sprint (REQ-S3).
type SprintReport struct {
	Sprint                   Sprint
	ProjectName              string
	Requests                 int64
	InputTokens              int64
	OutputTokens             int64
	CachedTokens             int64
	CacheWriteTokens         int64
	CostUSD                  float64
	CacheHitRate             float64
	InputOutputRatio         float64
	EstimatedCacheSavingsUSD float64
	CachedByModel            []ModelCachedTokens
	BySession                []SprintSessionStat
	PromotedCount            int
	ArchivedCount            int
	ActiveMemoriesCount      int
}

// MemorySearchHit representa un resultado de búsqueda FTS5 con score BM25
// positivo (-bm25 de SQLite).
type MemorySearchHit struct {
	Memory Memory
	BM25   float64
}

// MemorySearchQuery parametriza SearchMemories sobre FTS5 (REQ-M3).
type MemorySearchQuery struct {
	Query              string
	ProjectID          *int64
	Limit              int
	IncludeInvalidated bool
	MatchAny           bool
}

// ContextNote es la nota de contexto creada al cerrar sesión (RF-5).
// ID = id de la memoria fact/session creada; 0 si no hubo nota.
type ContextNote struct {
	ID        int64
	SessionID int64
	ProjectID int64
	Content   string
	CreatedAt time.Time
}

// Stats es el agregado de RF-11: totals + cache_hit_rate + by_session +
// by_project.
type Stats struct {
	Totals       StatsTotals
	CacheHitRate float64 // fracción de requests con cache_hit=1 (0..1)
	BySession    []SessionStat
	ByProject    []ProjectStat
}

// StatsTotals son los totales globales (o filtrados).
type StatsTotals struct {
	Requests     int64
	InputTokens  int64
	OutputTokens int64
	CachedTokens int64
	CostUSD      float64
}

// SessionStat es el costo por sesión (RF-11).
type SessionStat struct {
	SessionID int64
	Model     string
	CostUSD   float64
	Requests  int64
}

// ProjectStat es el costo por proyecto (RF-11).
type ProjectStat struct {
	ProjectID int64
	Name      string
	CostUSD   float64
}

// DailyStat resume el uso y costo agregado de un día UTC (estilo ccusage).
type DailyStat struct {
	Date             string
	Requests         int64
	InputTokens      int64
	OutputTokens     int64
	CachedTokens     int64
	CacheWriteTokens int64
	CostUSD          float64
	CacheHitRate     float64
	IORatio          float64
}

// DailyStatsQuery filtra el agregado diario por proyecto, rango o últimos N días.
type DailyStatsQuery struct {
	ProjectID *int64
	From      *time.Time
	To        *time.Time
	Days      int
}

// MemoryList es el resultado paginado de ListMemories: la página + el total
// de filas que matchean el filtro (necesario para el response /v1/memories
// con campo total).
type MemoryList struct {
	Memories []Memory
	Total    int
}

// --- Params de los repos ---------------------------------------------------

// CreateSessionParams es la entrada de SessionRepo.CreateSession (RF-4).
// RootPath identifica el proyecto (upsert). ExternalID nullable: las
// sesiones del shim no lo tienen; el syncer de CC lo usa (D1). StartedAt es
// el timestamp real del primer turno del transcript (G1, T-2): zero →
// time.Now().UTC() al insertar.
type CreateSessionParams struct {
	ProjectName string
	RootPath    string
	Agent       string
	Model       string
	ExternalID  *string
	SprintID    *int64
	StartedAt   time.Time
}

// AddRequestParams es la entrada de RequestRepo.AddRequest (RF-1).
// TS zero → time.Now(). CostUSD nil → cost_usd NULL (sin tarifa).
type AddRequestParams struct {
	SessionID        int64
	TS               time.Time
	InputTokens      int64
	OutputTokens     int64
	CachedTokens     int64
	CacheWriteTokens int64
	CostUSD          *float64
	CacheHit         bool
}

// SaveMemoryParams es la entrada de MemoryRepo.SaveMemory. El content ya
// debe venir redactado (RF-13 — el redactor vive en el dominio, T-13).
type SaveMemoryParams struct {
	ProjectID   int64
	SessionID   *int64
	SprintID    *int64
	EpisodeID   *int64
	Type        string
	Scope       string
	Source      string
	Content     string
	Tags        []string
	Snippet     *string
	Confidence  float64 // 0 → se usa el default 1.0 de la DB
	ContentHash string  // vacío → se computa automáticamente con ComputeContentHash
}

// MemoryQuery son los filtros de MemoryRepo.ListMemories. Limit/Offset
// <= 0 → defaults (20/0).
type MemoryQuery struct {
	ProjectID *int64
	SessionID *int64
	Type      string
	Scope     string
	Limit     int
	Offset    int
}

// StatsQuery son los filtros de StatsRepo.Stats. Todos opcionales.
type StatsQuery struct {
	ProjectID *int64
	From      *time.Time
	To        *time.Time
}
