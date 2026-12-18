package syncgit

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"memwallet/internal/redact"
	"memwallet/internal/store"
)

// DefaultRelativePath es la ruta relativa versionada en Git por defecto dentro de un repo.
const DefaultRelativePath = ".memwallet/memory.jsonl"

// SchemaVersion identifica el formato de línea JSONL para compatibilidad futura.
const SchemaVersion = 1

// Exporter define el contrato mínimo para leer memorias activas de un proyecto.
type Exporter interface {
	ProjectMemories(ctx context.Context, projectID int64, includeInvalidated bool) ([]store.Memory, error)
}

// Importer define el contrato mínimo para deduplicar y persistir memorias sanitizadas.
type Importer interface {
	ExistsByHash(ctx context.Context, projectID int64, hash string) (bool, error)
	SaveMemory(ctx context.Context, p store.SaveMemoryParams) (store.Memory, error)
}

// Record representa una línea autocontenida del archivo .memwallet/memory.jsonl.
type Record struct {
	SchemaVersion int      `json:"schema_version"`
	ContentHash   string   `json:"content_hash"`
	Type          string   `json:"type"`
	Scope         string   `json:"scope"`
	Source        string   `json:"source"`
	Content       string   `json:"content"`
	Tags          []string `json:"tags,omitempty"`
	Snippet       *string  `json:"snippet,omitempty"`
	Confidence    float64  `json:"confidence"`
	CreatedAt     string   `json:"created_at"`
}

// ExportResult resume una exportación hacia JSONL versionable en Git.
type ExportResult struct {
	Path          string `json:"path"`
	Exported      int    `json:"exported"`
	Skipped       int    `json:"skipped"`
	RedactionHits int    `json:"redaction_hits"`
}

// ImportResult resume una importación idempotente desde JSONL versionado en Git.
type ImportResult struct {
	Path          string `json:"path"`
	Imported      int    `json:"imported"`
	Skipped       int    `json:"skipped"`
	Invalid       int    `json:"invalid"`
	RedactionHits int    `json:"redaction_hits"`
}

// Export vuelca de forma atómica y determinista las memorias estables activas
// del proyecto (excluyendo scope="session") en formato JSONL redactado.
func Export(ctx context.Context, repo Exporter, projectID int64, outPath string) (ExportResult, error) {
	if repo == nil {
		return ExportResult{}, fmt.Errorf("syncgit: exporter requerido")
	}
	if strings.TrimSpace(outPath) == "" {
		return ExportResult{}, fmt.Errorf("syncgit: outPath requerido")
	}
	mems, err := repo.ProjectMemories(ctx, projectID, false)
	if err != nil {
		return ExportResult{}, err
	}

	records := make([]Record, 0, len(mems))
	seen := make(map[string]bool, len(mems))
	var skipped, redHits int

	for _, m := range mems {
		if m.Scope == "session" {
			skipped++
			continue
		}
		red, rErr := redact.Redact(m.Content)
		if rErr != nil {
			return ExportResult{}, fmt.Errorf("syncgit: redact export: %w", rErr)
		}
		redHits += red.Hits
		hash := strings.TrimSpace(m.ContentHash)
		if hash == "" || red.Hits > 0 {
			hash = store.ComputeContentHash(m.Type, m.Scope, red.Text)
		}
		if seen[hash] {
			skipped++
			continue
		}
		seen[hash] = true

		tags := append([]string(nil), m.Tags...)
		sort.Strings(tags)

		records = append(records, Record{
			SchemaVersion: SchemaVersion,
			ContentHash:   hash,
			Type:          m.Type,
			Scope:         m.Scope,
			Source:        m.Source,
			Content:       red.Text,
			Tags:          tags,
			Snippet:       m.Snippet,
			Confidence:    m.Confidence,
			CreatedAt:     m.CreatedAt.UTC().Format(time.RFC3339Nano),
		})
	}

	sort.Slice(records, func(i, j int) bool {
		if records[i].CreatedAt != records[j].CreatedAt {
			return records[i].CreatedAt < records[j].CreatedAt
		}
		return records[i].ContentHash < records[j].ContentHash
	})

	dir := filepath.Dir(outPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return ExportResult{}, fmt.Errorf("syncgit: crear directorio %q: %w", dir, err)
	}

	tmp, err := os.CreateTemp(dir, ".memory-*.jsonl.tmp")
	if err != nil {
		return ExportResult{}, fmt.Errorf("syncgit: temp file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	bw := bufio.NewWriter(tmp)
	for _, rec := range records {
		line, mErr := json.Marshal(rec)
		if mErr != nil {
			_ = tmp.Close()
			return ExportResult{}, fmt.Errorf("syncgit: marshal record: %w", mErr)
		}
		if _, wErr := bw.Write(line); wErr != nil {
			_ = tmp.Close()
			return ExportResult{}, fmt.Errorf("syncgit: write record: %w", wErr)
		}
		if wErr := bw.WriteByte('\n'); wErr != nil {
			_ = tmp.Close()
			return ExportResult{}, fmt.Errorf("syncgit: write newline: %w", wErr)
		}
	}
	if err := bw.Flush(); err != nil {
		_ = tmp.Close()
		return ExportResult{}, fmt.Errorf("syncgit: flush: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return ExportResult{}, fmt.Errorf("syncgit: sync: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return ExportResult{}, fmt.Errorf("syncgit: close temp: %w", err)
	}
	if err := os.Rename(tmpPath, outPath); err != nil {
		return ExportResult{}, fmt.Errorf("syncgit: rename %q: %w", outPath, err)
	}
	cleanupTmp = false

	return ExportResult{
		Path:          outPath,
		Exported:      len(records),
		Skipped:       skipped,
		RedactionHits: redHits,
	}, nil
}

// Import lee un JSONL en streaming, deduplica por content_hash, re-sanitiza cada
// contenido y guarda mediante Importer (que aplica guard anti-poisoning).
func Import(ctx context.Context, svc Importer, projectID int64, inPath string) (ImportResult, error) {
	if svc == nil {
		return ImportResult{}, fmt.Errorf("syncgit: importer requerido")
	}
	f, err := os.Open(inPath)
	if err != nil {
		return ImportResult{}, fmt.Errorf("syncgit: abrir %q: %w", inPath, err)
	}
	defer func() { _ = f.Close() }()

	res := ImportResult{Path: inPath}
	seenInFile := map[string]bool{}

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), 1<<20)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var rec Record
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			res.Invalid++
			continue
		}
		rec.Type = strings.TrimSpace(rec.Type)
		rec.Scope = strings.TrimSpace(rec.Scope)
		rec.Content = strings.TrimSpace(rec.Content)
		if rec.Type == "" || rec.Scope == "" || rec.Content == "" {
			res.Invalid++
			continue
		}

		red, rErr := redact.Redact(rec.Content)
		if rErr != nil {
			return res, fmt.Errorf("syncgit: redact import: %w", rErr)
		}
		res.RedactionHits += red.Hits

		hash := store.ComputeContentHash(rec.Type, rec.Scope, red.Text)
		if seenInFile[hash] {
			res.Skipped++
			continue
		}
		seenInFile[hash] = true

		dup, dErr := svc.ExistsByHash(ctx, projectID, hash)
		if dErr != nil {
			return res, dErr
		}
		if !dup && strings.TrimSpace(rec.ContentHash) != "" && rec.ContentHash != hash {
			dup, dErr = svc.ExistsByHash(ctx, projectID, rec.ContentHash)
			if dErr != nil {
				return res, dErr
			}
		}
		if dup {
			res.Skipped++
			continue
		}

		source := normalizeSource(rec.Source)
		if _, err := svc.SaveMemory(ctx, store.SaveMemoryParams{
			ProjectID:   projectID,
			Type:        rec.Type,
			Scope:       rec.Scope,
			Source:      source,
			Content:     red.Text,
			Tags:        rec.Tags,
			Snippet:     rec.Snippet,
			Confidence:  rec.Confidence,
			ContentHash: hash,
		}); err != nil {
			res.Invalid++
			continue
		}
		res.Imported++
	}
	if err := scanner.Err(); err != nil {
		return res, fmt.Errorf("syncgit: scan %q: %w", inPath, err)
	}
	return res, nil
}

func normalizeSource(src string) string {
	switch strings.TrimSpace(src) {
	case "shim", "manual", "claude-code":
		return strings.TrimSpace(src)
	default:
		return "manual"
	}
}
