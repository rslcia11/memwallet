package codex

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"os"
	"path/filepath"
	"strings"

	"memwallet/internal/paths"
	"memwallet/internal/store"
	"memwallet/internal/wallet"
)

const (
	agentName        = "codex"
	externalIDPrefix = "codex:"
)

// SessionRepo define las operaciones de sesiones que consume el syncer de Codex.
type SessionRepo interface {
	CreateSession(ctx context.Context, p store.CreateSessionParams) (store.Session, error)
	SessionByExternalID(ctx context.Context, externalID string) (store.Session, error)
	CloseSession(ctx context.Context, id int64, note string) (store.ContextNote, error)
}

// RequestRepo define las operaciones de requests que consume el syncer de Codex.
type RequestRepo interface {
	AddRequest(ctx context.Context, p store.AddRequestParams) (store.Request, error)
}

// Pricer calcula el costo USD de un request normalizado.
type Pricer interface {
	Price(modelID string, usage wallet.Usage) (wallet.Cost, error)
}

// SyncDeps agrupa las dependencias del Syncer de Codex CLI.
type SyncDeps struct {
	Sessions SessionRepo
	Requests RequestRepo
	Pricer   Pricer
	Logger   *log.Logger
	MaxLines int
}

// Syncer ingesta archivos rollout-*.jsonl de Codex CLI de forma idempotente.
type Syncer struct {
	sessions SessionRepo
	requests RequestRepo
	pricer   Pricer
	logger   *log.Logger
	maxLines int
}

// NewSyncer construye un Syncer de Codex CLI.
func NewSyncer(deps SyncDeps) *Syncer {
	maxLines := deps.MaxLines
	if maxLines <= 0 {
		maxLines = DefaultMaxLines
	}
	return &Syncer{
		sessions: deps.Sessions,
		requests: deps.Requests,
		pricer:   deps.Pricer,
		logger:   deps.Logger,
		maxLines: maxLines,
	}
}

func (s *Syncer) logf(format string, args ...any) {
	if s.logger != nil {
		s.logger.Printf("codex/sync: "+format, args...)
	}
}

// ExternalID devuelve la clave de deduplicación estable para una sesión de Codex.
func ExternalID(sessionID string) string {
	id := strings.TrimSpace(sessionID)
	if strings.HasPrefix(id, externalIDPrefix) {
		return id
	}
	return externalIDPrefix + id
}

// SessionSynced informa si la sesión ya existe en el store.
func (s *Syncer) SessionSynced(ctx context.Context, sessionID string) (bool, error) {
	_, err := s.sessions.SessionByExternalID(ctx, ExternalID(sessionID))
	if err == nil {
		return true, nil
	}
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	return false, err
}

// SyncFile parsea e ingesta un único archivo rollout-*.jsonl de forma idempotente.
func (s *Syncer) SyncFile(ctx context.Context, path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer func() { _ = f.Close() }()

	ro, err := ParseRolloutWithLimit(f, s.maxLines)
	if err != nil {
		return false, err
	}
	if len(ro.Turns) == 0 || ro.Cwd == "" {
		return false, nil
	}
	sid := ro.SessionID
	if sid == "" {
		sid = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	}
	extID := ExternalID(sid)

	model := ro.Model
	if model == "" {
		model = "unknown"
	}
	startedAt := ro.Turns[0].Timestamp

	sess, err := s.sessions.CreateSession(ctx, store.CreateSessionParams{
		ProjectName: paths.BaseName(ro.Cwd),
		RootPath:    ro.Cwd,
		Agent:       agentName,
		Model:       model,
		ExternalID:  &extID,
		StartedAt:   startedAt,
	})
	if errors.Is(err, store.ErrAlreadySynced) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("codex/sync: crear sesión %s: %w", extID, err)
	}

	norm, ok := wallet.NormalizerFor("openai")
	for _, turn := range ro.Turns {
		m := turn.Model
		if m == "" {
			m = model
		}
		var u wallet.Usage
		if ok {
			nu, nErr := norm.Normalize(wallet.ProviderUsage{
				PromptTokens: int(turn.InputTokens),
				OutputTokens: int(turn.OutputTokens),
				CachedTokens: int(turn.CachedInputTokens),
			})
			if nErr != nil {
				s.logf("sesión %s: usage inválido (skip): %v", extID, nErr)
				continue
			}
			u = nu
		} else {
			u = wallet.Usage{
				Input:  int(turn.InputTokens),
				Output: int(turn.OutputTokens),
				Cached: int(turn.CachedInputTokens),
			}
		}

		var costUSD *float64
		cost, pErr := s.pricer.Price(m, u)
		switch {
		case pErr == nil:
			c := math.Round(cost.USD*1e6) / 1e6
			costUSD = &c
		case errors.Is(pErr, wallet.ErrNoRate):
			costUSD = nil
		default:
			s.logf("sesión %s: error de pricing %s: %v", extID, m, pErr)
			continue
		}

		if _, aErr := s.requests.AddRequest(ctx, store.AddRequestParams{
			SessionID:    sess.ID,
			TS:           turn.Timestamp,
			InputTokens:  int64(u.Input),
			OutputTokens: int64(u.Output),
			CachedTokens: int64(u.Cached),
			CostUSD:      costUSD,
			CacheHit:     u.Cached > 0,
		}); aErr != nil {
			s.logf("sesión %s: add request falló: %v", extID, aErr)
		}
	}
	if _, err := s.sessions.CloseSession(ctx, sess.ID, ""); err != nil {
		s.logf("sesión %s: close falló: %v", extID, err)
	}
	return true, nil
}
