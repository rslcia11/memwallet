-- 0003_sessions_external_id.sql — columna external_id nullable (D1) para el
-- dedupe por sessionId del transcript de Claude Code (REQ-14.3). Aditiva.
--
-- Las sesiones del shim de opencode NO tienen external_id (NULL). El índice
-- UNIQUE parcial deja los NULLs fuera del índice (idioma SQLite): solo
-- colisionan los valores no-NULL, que es el guarda-races de dos SessionEnd
-- concurrentes. Runner actual, sin marker (ALTER TABLE aditivo).

ALTER TABLE sessions ADD COLUMN external_id TEXT;

CREATE UNIQUE INDEX idx_sessions_external_id ON sessions(external_id) WHERE external_id IS NOT NULL;
