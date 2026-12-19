-- Fase 5 (v1.1): tabla de embeddings float32 little-endian en BLOB puro Go (CGO_ENABLED=0)
-- para búsqueda híbrida FTS5 + similitud coseno con Reciprocal Rank Fusion (RRF).

CREATE TABLE memory_embeddings (
    memory_id  INTEGER PRIMARY KEY REFERENCES memories(id) ON DELETE CASCADE,
    model      TEXT NOT NULL,
    dims       INTEGER NOT NULL CHECK (dims > 0),
    vector     BLOB NOT NULL,
    created_at TEXT NOT NULL
);

CREATE INDEX idx_memory_embeddings_model ON memory_embeddings(model);
