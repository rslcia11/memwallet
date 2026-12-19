package codex

import (
	"context"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"memwallet/internal/paths"
)

// DefaultActivityThreshold evita ingerir sesiones recién modificadas salvo con --force.
const DefaultActivityThreshold = 24 * time.Hour

// ScanOptions parametriza un escaneo de sesiones Codex CLI.
type ScanOptions struct {
	DryRun    bool
	Project   string
	Since     time.Time
	Force     bool
	Threshold time.Duration
}

// ScanResult resume el resultado del backfill de Codex CLI.
type ScanResult struct {
	Scanned  int      `json:"scanned"`
	Synced   int      `json:"synced"`
	Skipped  int      `json:"skipped"`
	Errors   int      `json:"errors"`
	Sessions []string `json:"sessions"`
}

// ScannerDeps inyecta el Syncer, logger y override opcional de SessionsDir.
type ScannerDeps struct {
	Syncer      *Syncer
	Logger      *log.Logger
	SessionsDir string
}

// Scanner recorre ~/.codex/sessions/**/rollout-*.jsonl y sincroniza sesiones pendientes.
type Scanner struct {
	syncer      *Syncer
	logger      *log.Logger
	sessionsDir string
}

// NewScanner construye un Scanner de sesiones de Codex CLI.
func NewScanner(deps ScannerDeps) *Scanner {
	return &Scanner{
		syncer:      deps.Syncer,
		logger:      deps.Logger,
		sessionsDir: deps.SessionsDir,
	}
}

func (s *Scanner) resolveDir() (string, error) {
	if s.sessionsDir != "" {
		return s.sessionsDir, nil
	}
	return paths.CodexSessionsPath()
}

// Run ejecuta el backfill idempotente de archivos rollout-*.jsonl.
func (s *Scanner) Run(ctx context.Context, opts ScanOptions) (ScanResult, error) {
	res := ScanResult{Sessions: []string{}}
	dir, err := s.resolveDir()
	if err != nil {
		return res, err
	}
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		return res, nil
	} else if err != nil {
		return res, err
	}

	threshold := opts.Threshold
	if threshold <= 0 {
		threshold = DefaultActivityThreshold
	}
	now := time.Now().UTC()

	walkErr := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			res.Errors++
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if d.IsDir() {
			return nil
		}
		base := d.Name()
		if !strings.HasPrefix(base, "rollout-") || !strings.HasSuffix(base, ".jsonl") {
			return nil
		}
		res.Scanned++

		info, iErr := d.Info()
		if iErr != nil {
			res.Errors++
			return nil
		}
		modTime := info.ModTime().UTC()
		if !opts.Since.IsZero() && modTime.Before(opts.Since) {
			res.Skipped++
			return nil
		}
		if !opts.Force && now.Sub(modTime) < threshold {
			res.Skipped++
			return nil
		}

		f, oErr := os.Open(path)
		if oErr != nil {
			res.Errors++
			return nil
		}
		ro, pErr := ParseRollout(f)
		_ = f.Close()
		if pErr != nil {
			res.Errors++
			return nil
		}
		if len(ro.Turns) == 0 || ro.Cwd == "" {
			res.Skipped++
			return nil
		}
		if opts.Project != "" && !strings.HasPrefix(strings.ToLower(ro.Cwd), strings.ToLower(opts.Project)) {
			res.Skipped++
			return nil
		}

		sid := ro.SessionID
		if sid == "" {
			sid = strings.TrimSuffix(base, ".jsonl")
		}
		synced, sErr := s.syncer.SessionSynced(ctx, sid)
		if sErr != nil {
			res.Errors++
			return nil
		}
		if synced {
			res.Skipped++
			return nil
		}

		if opts.DryRun {
			res.Synced++
			res.Sessions = append(res.Sessions, ExternalID(sid))
			return nil
		}

		didSync, syncErr := s.syncer.SyncFile(ctx, path)
		if syncErr != nil {
			if s.logger != nil {
				s.logger.Printf("codex/scanner: %s: %v", path, syncErr)
			}
			res.Errors++
			return nil
		}
		if didSync {
			res.Synced++
			res.Sessions = append(res.Sessions, ExternalID(sid))
		} else {
			res.Skipped++
		}
		return nil
	})
	return res, walkErr
}
