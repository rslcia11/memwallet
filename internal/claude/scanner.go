// scanner.go — backfill manual de transcripts de Claude Code (REQ-14.6):
// escanea ~/.claude/projects (<proyecto-manglado>/<session>.jsonl, SOLO
// main, G6) y sincroniza las sesiones pendientes reutilizando el Syncer
// (parse + sync + pricing + guarda-races G4). Los skips se deciden con un
// probe acotado (D2), sin parsear transcripts de varios MB.
package claude

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"memwallet/internal/paths"
	"memwallet/internal/store"
)

// probeWindow es el tamaño de cada ventana del probe (head/tail, D2):
// ~130KB de IO por transcript para decidir un skip sin parsearlo entero.
const probeWindow = 64 << 10 // 64 KB

// defaultScanThreshold es el umbral de actividad por defecto (G2): sesiones
// con actividad en las últimas 24h se consideran posiblemente activas y se
// saltean (el ticker o --force las retoman).
const defaultScanThreshold = 24 * time.Hour

// ScannerDeps son las dependencias del scanner (D1): reutiliza el Syncer
// (que ya trae repos, pricer y G4). ProjectsDir "" → paths.ClaudeProjectsPath()
// (SC-15); inyectable para fixtures.
type ScannerDeps struct {
	Syncer      *Syncer
	Logger      *log.Logger
	ProjectsDir string
}

// ScanOptions son los filtros del scan (D9/G2): Project filtra por prefijo
// del cwd derivado, Since limita el backfill window, Force ignora el umbral
// de actividad (mantiene el dedupe), Threshold 0 → defaultScanThreshold,
// DryRun contabiliza sin escribir.
type ScanOptions struct {
	Project   string
	Since     time.Time
	Force     bool
	Threshold time.Duration
	DryRun    bool
}

// ScanResult es el resultado del scan (D1): Scanned = transcripts main
// evaluados; Synced = sesiones sincronizadas (o candidatas en DryRun);
// Skipped = ya sincronizadas + umbral + since + project + too large + race;
// Errors = errores de scan/parse no recuperables. Sessions lista los
// session_ids de las synced (o candidatas en DryRun).
type ScanResult struct {
	Scanned  int
	Synced   int
	Skipped  int
	Errors   int
	Sessions []string
}

// Scanner escanea <projectsDir>/*/*.jsonl (solo main, G6) y sincroniza las
// sesiones pendientes (D1). Puro dominio: sin HTTP (el ticker del lote 2 lo
// corre directo en cmd/, G5).
type Scanner struct {
	syncer      *Syncer
	logger      *log.Logger
	projectsDir string
}

// NewScanner construye un Scanner con sus dependencias.
func NewScanner(deps ScannerDeps) *Scanner {
	return &Scanner{
		syncer:      deps.Syncer,
		logger:      deps.Logger,
		projectsDir: deps.ProjectsDir,
	}
}

func (s *Scanner) logf(format string, args ...any) {
	if s.logger != nil {
		s.logger.Printf("claude/scanner: "+format, args...)
	}
}

// Run escanea y sincroniza (Data Flow del design). projectsDir inexistente
// → ScanResult cero sin error (el ticker no debe explotar en un dir aún no
// creado). Los filtros se evalúan en orden: dedupe → cwd → since → umbral →
// project (D1/D2/D9).
func (s *Scanner) Run(ctx context.Context, opts ScanOptions) (ScanResult, error) {
	projectsDir := s.projectsDir
	if projectsDir == "" {
		dir, err := paths.ClaudeProjectsPath()
		if err != nil {
			return ScanResult{}, fmt.Errorf("claude/scanner: resolver projects dir: %w", err)
		}
		projectsDir = dir
	}

	threshold := opts.Threshold
	if threshold == 0 {
		threshold = defaultScanThreshold
	}

	var res ScanResult
	projectDirs, err := filepath.Glob(filepath.Join(projectsDir, "*"))
	if err != nil {
		return res, fmt.Errorf("claude/scanner: glob %s: %w", projectsDir, err)
	}
	for _, projectDir := range projectDirs {
		files, err := filepath.Glob(filepath.Join(projectDir, "*.jsonl")) // solo main (G6)
		if err != nil {
			return res, fmt.Errorf("claude/scanner: glob %s: %w", projectDir, err)
		}
		for _, file := range files {
			res.Scanned++
			sessionID := strings.TrimSuffix(filepath.Base(file), filepath.Ext(file))

			// Dedupe por external_id (D1): ya sincronizada → skip, sin probe.
			if s.syncer.SessionSynced(ctx, sessionID) {
				res.Skipped++
				continue
			}

			// Probe acotado (D2): cwd + última actividad sin parsear todo.
			cwd, last, ok := probeTranscript(file)
			if !ok {
				// Sin cwd no-`memory/` no hay raíz de proyecto confiable:
				// skip + error (no se crea un proyecto bogus, D2).
				res.Errors++
				s.logf("transcript %s sin cwd (skip+error)", file)
				continue
			}

			// Backfill window (SC-7): actividad anterior a --since → skip.
			if !opts.Since.IsZero() && last.Before(opts.Since) {
				res.Skipped++
				continue
			}
			// Umbral de actividad (G2, SC-3): posiblemente activa → skip,
			// salvo --force (SC-4). Fail-open D2: last zero → no umbral.
			if !opts.Force && !last.IsZero() && time.Since(last) < threshold {
				res.Skipped++
				continue
			}
			// Prefijo del cwd (D9, SC-6): proyecto distinto → skip.
			if opts.Project != "" && !strings.HasPrefix(cwd, opts.Project) {
				res.Skipped++
				continue
			}

			if opts.DryRun {
				// Contabiliza candidatas SIN escrituras (SC-1).
				res.Synced++
				res.Sessions = append(res.Sessions, sessionID)
				continue
			}

			err := s.syncer.SyncSession(ctx, SyncParams{
				SessionID:      sessionID,
				TranscriptPath: file,
				Cwd:            cwd,
			})
			switch {
			case err == nil:
				res.Synced++
				res.Sessions = append(res.Sessions, sessionID)
			case errors.Is(err, ErrTranscriptTooLarge):
				res.Skipped++ // best-effort: el límite lo decide el syncer
			case errors.Is(err, store.ErrAlreadySynced):
				res.Skipped++ // race hook↔scanner (G4)
			default:
				res.Errors++
				s.logf("sesión %s: %v", sessionID, err)
			}
		}
	}
	return res, nil
}

// SessionSynced reporta si el external_id ya está sincronizado (D1): el
// scanner lo usa para saltear transcripts ANTES del probe. El syncer expone
// el dedupe de sus repos sin filtrar el tipo store hacia el scanner.
func (s *Syncer) SessionSynced(ctx context.Context, externalID string) bool {
	_, err := s.sessions.SessionByExternalID(ctx, externalID)
	return err == nil
}

// probeTranscript lee head 64KB (primer cwd no-`memory/`) + tail 64KB
// (última línea completa con timestamp) para decidir skips sin parsear el
// transcript completo (D2). Fail-open: si no se puede leer last → zero (no
// se aplica el umbral; el parse del syncer tiene la verdad). ok = se
// encontró cwd (si no, el scanner salta el transcript con error).
func probeTranscript(path string) (cwd string, last time.Time, ok bool) {
	if f, err := os.Open(path); err == nil {
		buf := make([]byte, probeWindow)
		n, _ := f.Read(buf)
		_ = f.Close()
		cwd = firstCwdNoMemory(buf[:n])
	}
	last, _ = lastTimestamp(path)
	return cwd, last, cwd != ""
}

// firstCwdNoMemory devuelve el primer cwd del head cuyo path no tiene un
// segmento "memory" (D2: el init de CC a veces registra el cwd de su
// carpeta interna de memoria en vez del proyecto). "" si no hay ninguno.
func firstCwdNoMemory(data []byte) string {
	for _, raw := range strings.Split(string(data), "\n") {
		if raw == "" {
			continue
		}
		var line struct {
			Cwd string `json:"cwd"`
		}
		if json.Unmarshal([]byte(raw), &line) != nil {
			continue // línea truncada/corrupta
		}
		if line.Cwd != "" && !hasMemorySegment(line.Cwd) {
			return line.Cwd
		}
	}
	return ""
}

// hasMemorySegment reporta si el path tiene un segmento "memory" (la carpeta
// interna de CC, D2). Normaliza separadores para cubrir Windows y Unix.
func hasMemorySegment(path string) bool {
	norm := strings.ReplaceAll(path, `\`, "/")
	for _, part := range strings.Split(norm, "/") {
		if part == "memory" {
			return true
		}
	}
	return false
}

// lastTimestamp escanea el tail (64KB) de un transcript en busca del último
// timestamp válido (D2): recorre las líneas completas de atrás hacia
// adelante, descartando truncadas (sesión activa, línea a medio escribir)
// o con timestamp inválido. Si ninguna parsea → zero (fail-open).
func lastTimestamp(path string) (time.Time, error) {
	f, err := os.Open(path)
	if err != nil {
		return time.Time{}, err
	}
	defer f.Close()

	st, err := f.Stat()
	if err != nil {
		return time.Time{}, err
	}
	start := st.Size() - probeWindow
	if start < 0 {
		start = 0
	}
	buf := make([]byte, st.Size()-start)
	if _, err := f.ReadAt(buf, start); err != nil {
		return time.Time{}, err
	}

	parts := strings.Split(string(buf), "\n")
	for i := len(parts) - 1; i >= 0; i-- {
		raw := parts[i]
		if raw == "" {
			continue
		}
		var line struct {
			Timestamp string `json:"timestamp"`
		}
		if json.Unmarshal([]byte(raw), &line) != nil {
			continue // línea truncada/corrupta → probar la previa
		}
		t, err := time.Parse(time.RFC3339Nano, line.Timestamp)
		if err != nil {
			continue // timestamp inválido → probar la previa
		}
		return t, nil
	}
	return time.Time{}, nil
}
