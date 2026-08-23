// scanner.go — backfill manual/periódico de opencode.db (ADR-0016): escanea
// las sesiones de OpenCode y sincroniza las pendientes reutilizando el
// Syncer. Homólogo de internal/claude/scanner.go; misma forma de
// ScanOptions/ScanResult para que el daemon y el CLI traten ambos scanners
// de manera simétrica.
package opencode

import (
	"context"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"memwallet/internal/paths"
)

// defaultScanThreshold es el umbral de actividad por defecto (mismo
// criterio que internal/claude/scanner.go): sesiones con actividad en las
// últimas 24h se consideran posiblemente activas y se saltean (el ticker o
// --force las retoman).
const defaultScanThreshold = 24 * time.Hour

// ScannerDeps son las dependencias del scanner. DBPath "" → resuelve
// paths.OpencodeDBPath(); inyectable para fixtures de test.
type ScannerDeps struct {
	Syncer *Syncer
	Logger *log.Logger
	DBPath string
}

// ScanOptions son los filtros del scan (mismo contrato que
// claude.ScanOptions): Project filtra por prefijo del directory de la
// sesión, Since limita el backfill window, Force ignora el umbral de
// actividad (mantiene el dedupe), Threshold 0 → defaultScanThreshold,
// DryRun contabiliza sin escribir.
type ScanOptions struct {
	Project   string
	Since     time.Time
	Force     bool
	Threshold time.Duration
	DryRun    bool
}

// ScanResult es el resultado del scan (mismo contrato que
// claude.ScanResult).
type ScanResult struct {
	Scanned  int
	Synced   int
	Skipped  int
	Errors   int
	Sessions []string
}

// Scanner escanea opencode.db y sincroniza las sesiones pendientes.
type Scanner struct {
	syncer *Syncer
	logger *log.Logger
	dbPath string
}

// NewScanner construye un Scanner con sus dependencias.
func NewScanner(deps ScannerDeps) *Scanner {
	return &Scanner{syncer: deps.Syncer, logger: deps.Logger, dbPath: deps.DBPath}
}

func (s *Scanner) logf(format string, args ...any) {
	if s.logger != nil {
		s.logger.Printf("opencode/scanner: "+format, args...)
	}
}

// Run escanea opencode.db y sincroniza (ADR-0016). opencode.db inexistente
// (OpenCode nunca se instaló, o el founder no lo usó todavía) → ScanResult
// cero sin error: el ticker no debe explotar por eso. Los filtros se
// evalúan en orden: dedupe → since → umbral → project (mismo orden que
// internal/claude/scanner.go).
func (s *Scanner) Run(ctx context.Context, opts ScanOptions) (ScanResult, error) {
	dbPath := s.dbPath
	if dbPath == "" {
		p, err := paths.OpencodeDBPath()
		if err != nil {
			return ScanResult{}, fmt.Errorf("opencode/scanner: resolver db path: %w", err)
		}
		dbPath = p
	}

	if _, err := os.Stat(dbPath); err != nil {
		if os.IsNotExist(err) {
			return ScanResult{}, nil
		}
		return ScanResult{}, fmt.Errorf("opencode/scanner: stat %s: %w", dbPath, err)
	}

	db, err := OpenReadOnly(dbPath)
	if err != nil {
		return ScanResult{}, fmt.Errorf("opencode/scanner: abrir %s: %w", dbPath, err)
	}
	defer db.Close()

	threshold := opts.Threshold
	if threshold == 0 {
		threshold = defaultScanThreshold
	}

	sessions, err := db.Sessions(ctx)
	if err != nil {
		return ScanResult{}, fmt.Errorf("opencode/scanner: listar sesiones: %w", err)
	}

	var res ScanResult
	for _, sess := range sessions {
		res.Scanned++

		// Dedupe por external_id (D1): ya sincronizada → skip sin leer
		// mensajes.
		if s.syncer.SessionSynced(ctx, sess.ID) {
			res.Skipped++
			continue
		}
		// Backfill window: actividad anterior a --since → skip.
		if !opts.Since.IsZero() && sess.TimeUpdated.Before(opts.Since) {
			res.Skipped++
			continue
		}
		// Umbral de actividad: posiblemente activa → skip, salvo --force.
		if !opts.Force && time.Since(sess.TimeUpdated) < threshold {
			res.Skipped++
			continue
		}
		// Prefijo del directory: proyecto distinto → skip.
		if opts.Project != "" && !strings.HasPrefix(sess.Directory, opts.Project) {
			res.Skipped++
			continue
		}

		if opts.DryRun {
			res.Synced++
			res.Sessions = append(res.Sessions, sess.ID)
			continue
		}

		if err := s.syncer.SyncSession(ctx, db, sess.ID, sess.Directory); err != nil {
			res.Errors++
			s.logf("sesión %s: %v", sess.ID, err)
			continue
		}
		res.Synced++
		res.Sessions = append(res.Sessions, sess.ID)
	}
	return res, nil
}
