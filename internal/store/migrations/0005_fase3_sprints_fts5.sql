-- 0005_fase3_sprints_fts5.sql — Fase 3A: gobernanza SCRUM + índice FTS5 de
-- memorias (ADR-0019). Aditiva: filas existentes quedan intactas y se indexan
-- con 'rebuild' en la misma transacción.

ALTER TABLE memories ADD COLUMN sprint_id INTEGER REFERENCES sprints(id);

CREATE INDEX idx_memories_sprint ON memories(sprint_id);

-- Invariante atómico (REQ-S1): a lo sumo un sprint 'active' por proyecto.
CREATE UNIQUE INDEX idx_sprints_active_project
    ON sprints(project_id) WHERE status = 'active';

-- Índice FTS5 external-content sobre memories(content, tags) con soporte de
-- diacríticos en español (sesion → sesión).
CREATE VIRTUAL TABLE memories_fts USING fts5(
    content,
    tags,
    content='memories',
    content_rowid='id',
    tokenize='unicode61 remove_diacritics 2'
);

CREATE TRIGGER memories_fts_ai AFTER INSERT ON memories BEGIN
    INSERT INTO memories_fts(rowid, content, tags)
    VALUES (new.id, new.content, COALESCE(new.tags, ''));
END;

CREATE TRIGGER memories_fts_ad AFTER DELETE ON memories BEGIN
    INSERT INTO memories_fts(memories_fts, rowid, content, tags)
    VALUES ('delete', old.id, old.content, COALESCE(old.tags, ''));
END;

CREATE TRIGGER memories_fts_au AFTER UPDATE OF content, tags ON memories BEGIN
    INSERT INTO memories_fts(memories_fts, rowid, content, tags)
    VALUES ('delete', old.id, old.content, COALESCE(old.tags, ''));
    INSERT INTO memories_fts(rowid, content, tags)
    VALUES (new.id, new.content, COALESCE(new.tags, ''));
END;

-- Indexar memorias preexistentes al migrar.
INSERT INTO memories_fts(memories_fts) VALUES('rebuild');
