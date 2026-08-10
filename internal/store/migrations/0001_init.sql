-- 0001_init.sql — Esquema inicial v0.1 (design §2, ADR-0004).
--
-- PRAGMA foreign_keys = ON se reafirma por CONEXIÓN en store.Open()
-- (ADR-0002, RNF-11), no por migración: dentro de una transacción no surte
-- efecto. Todo este archivo se ejecuta en UNA transacción por el runner
-- (ADR-0003): si algo falla, rollback completo y la versión no se registra.

CREATE TABLE projects (
    id         INTEGER PRIMARY KEY,
    name       TEXT    NOT NULL,
    root_path  TEXT    NOT NULL UNIQUE,
    created_at TEXT    NOT NULL
);

CREATE TABLE sprints (
    id         INTEGER PRIMARY KEY,
    project_id INTEGER NOT NULL REFERENCES projects(id),
    goal       TEXT,
    status     TEXT    NOT NULL DEFAULT 'planned',  -- planned|active|closed
    started_at TEXT,
    closed_at  TEXT
);
-- sprints: tabla reservada para SCRUM (Fase 2). Sin lógica en v0.1.

CREATE TABLE sessions (
    id         INTEGER PRIMARY KEY,
    project_id INTEGER NOT NULL REFERENCES projects(id),
    sprint_id  INTEGER REFERENCES sprints(id),     -- NULL en v0.1
    agent      TEXT    NOT NULL,                   -- 'opencode' | 'claude-code'
    model      TEXT    NOT NULL,                   -- id de modelo, p.ej. 'kimi-k3'
    started_at TEXT    NOT NULL,
    ended_at   TEXT
);

CREATE TABLE requests (
    id            INTEGER PRIMARY KEY,
    session_id    INTEGER NOT NULL REFERENCES sessions(id),
    ts            TEXT    NOT NULL,
    input_tokens  INTEGER NOT NULL CHECK (input_tokens >= 0),
    output_tokens INTEGER NOT NULL CHECK (output_tokens >= 0),
    cached_tokens INTEGER NOT NULL DEFAULT 0 CHECK (cached_tokens >= 0),
    cost_usd      REAL    CHECK (cost_usd IS NULL OR cost_usd >= 0), -- NULL = modelo sin tarifa
    cache_hit     INTEGER NOT NULL DEFAULT 0 CHECK (cache_hit IN (0,1))
);

CREATE TABLE memories (
    id             INTEGER PRIMARY KEY,
    project_id     INTEGER NOT NULL REFERENCES projects(id),
    session_id     INTEGER REFERENCES sessions(id),
    type           TEXT    NOT NULL CHECK (type IN ('fact','pattern','lesson','decision')),
    scope          TEXT    NOT NULL CHECK (scope IN ('project','sprint','session')),
    source         TEXT    NOT NULL CHECK (source IN ('shim','manual')),
    content        TEXT    NOT NULL,               -- SIEMPRE redactado antes de persistir (RF-13)
    tags           TEXT,                           -- JSON array de strings
    snippet        TEXT,
    confidence     REAL    NOT NULL DEFAULT 1.0,
    hits           INTEGER NOT NULL DEFAULT 0,
    last_hit_at    TEXT,
    vitality       REAL    NOT NULL DEFAULT 0.0,   -- decay (Fase 3) lee/escribe esto
    created_at     TEXT    NOT NULL,
    invalidated_at TEXT,
    invalidated_by INTEGER REFERENCES memories(id) -- contradicciones (Fase 2): nunca borrar
);

CREATE INDEX idx_sessions_project ON sessions(project_id);
CREATE INDEX idx_requests_session ON requests(session_id, ts);
CREATE INDEX idx_requests_ts      ON requests(ts);
CREATE INDEX idx_memories_project ON memories(project_id, created_at DESC);
CREATE INDEX idx_memories_session ON memories(session_id);
CREATE INDEX idx_memories_invalid ON memories(invalidated_at);
