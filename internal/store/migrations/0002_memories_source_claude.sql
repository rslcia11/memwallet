-- requires_fk_off
-- 0002_memories_source_claude.sql — amplía el CHECK de memories.source para
-- admitir 'claude-code' (REQ-14.6). Aditiva: no altera filas existentes.
--
-- SQLite no permite ampliar un CHECK existente: exige table-rebuild (D4).
-- La tabla memories tiene una FK self-referencial (invalidated_by REFERENCES
-- memories(id)), así que el rebuild requiere PRAGMA foreign_keys=OFF, que es
-- no-op dentro de una transacción. El runner detecta el marker de la primera
-- línea y aplica esta migración con una conexión dedicada con FK off FUERA
-- de la tx (ver internal/store/migrate.go).
--
-- La FK self-ref se define apuntando al nombre VIEJO (memories) antes del
-- DROP; tras el RENAME queda REFERENCES memories(id), la definición original.
-- Los índices de la tabla se caen con el DROP; se recrean al final.

CREATE TABLE memories_new (
    id             INTEGER PRIMARY KEY,
    project_id     INTEGER NOT NULL REFERENCES projects(id),
    session_id     INTEGER REFERENCES sessions(id),
    type           TEXT    NOT NULL CHECK (type IN ('fact','pattern','lesson','decision')),
    scope          TEXT    NOT NULL CHECK (scope IN ('project','sprint','session')),
    source         TEXT    NOT NULL CHECK (source IN ('shim','manual','claude-code')),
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

INSERT INTO memories_new (id, project_id, session_id, type, scope, source, content, tags, snippet, confidence, hits, last_hit_at, vitality, created_at, invalidated_at, invalidated_by)
    SELECT id, project_id, session_id, type, scope, source, content, tags, snippet, confidence, hits, last_hit_at, vitality, created_at, invalidated_at, invalidated_by FROM memories;

DROP TABLE memories;

ALTER TABLE memories_new RENAME TO memories;

CREATE INDEX idx_memories_project ON memories(project_id, created_at DESC);
CREATE INDEX idx_memories_session ON memories(session_id);
CREATE INDEX idx_memories_invalid ON memories(invalidated_at);
