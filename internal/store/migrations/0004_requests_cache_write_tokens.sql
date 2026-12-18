-- 0004_requests_cache_write_tokens.sql — persiste cache_write_tokens en
-- requests (cierre del gap de ADR-0015/ADR-0016, alineado con OpenTelemetry
-- GenAI gen_ai.usage.cache_creation.input_tokens). Aditiva: filas existentes
-- quedan con DEFAULT 0 sin alterar datos históricos.

ALTER TABLE requests ADD COLUMN cache_write_tokens INTEGER NOT NULL DEFAULT 0 CHECK (cache_write_tokens >= 0);
