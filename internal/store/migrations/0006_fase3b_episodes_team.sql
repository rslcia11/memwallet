-- Fase 3B: tabla episodes para detector de fricción + episode_id y content_hash en memories (sync Git / deduplicación).

CREATE TABLE episodes (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    project_id   INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    session_id   INTEGER REFERENCES sessions(id) ON DELETE SET NULL,
    sprint_id    INTEGER REFERENCES sprints(id) ON DELETE SET NULL,
    kind         TEXT NOT NULL CHECK (kind IN ('friction', 'breakthrough', 'decision')),
    severity     TEXT NOT NULL DEFAULT 'medium' CHECK (severity IN ('low', 'medium', 'high')),
    summary      TEXT NOT NULL,
    signal_count INTEGER NOT NULL DEFAULT 0 CHECK (signal_count >= 0),
    signals_json TEXT NOT NULL DEFAULT '[]',
    resolved     INTEGER NOT NULL DEFAULT 0 CHECK (resolved IN (0, 1)),
    created_at   TEXT NOT NULL
);

CREATE INDEX idx_episodes_project_created ON episodes(project_id, created_at DESC);
CREATE INDEX idx_episodes_session ON episodes(session_id) WHERE session_id IS NOT NULL;

ALTER TABLE memories ADD COLUMN episode_id INTEGER REFERENCES episodes(id) ON DELETE SET NULL;
ALTER TABLE memories ADD COLUMN content_hash TEXT;

-- Índice parcial NO-UNIQUE: proyectos locales pueden guardar memorias manuales repetidas;
-- la deduplicación por content_hash se aplica idempotentemente en import team-sync (ExistsByHash).
CREATE INDEX idx_memories_project_hash ON memories(project_id, content_hash) WHERE content_hash IS NOT NULL;
