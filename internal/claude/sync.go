// sync.go — sync de una sesión de CC a los repos del store (REQ-14.2/14.3).
//
// D3: el syncer define interfaces chicas propias (lado consumidor,
// AGENTS.md) implementadas por los repos concretos del store; el único
// seam compartido con el daemon es wallet.Pricer + el normalizador
// anthropic. Best-effort R4: un error de parse/sync/db NUNCA rompe la
// sesión de CC (el hook responde 204 igual).
package claude

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"os"
	"time"

	"memwallet/internal/paths"
	"memwallet/internal/store"
	"memwallet/internal/wallet"
)

// syncTimeout es el budget completo del sync (55s): el hook de CC expira
// a los 60s, dejamos headroom (design §errores).
const syncTimeout = 55 * time.Second

// transcriptRetries es el número de reintentos de espera del transcript
// (2×250ms): SessionEnd puede dispararse ANTES de que CC termine de
// escribir el archivo. Sin backoff exponencial (el hook no re-dispara).
const (
	transcriptRetries      = 2
	transcriptRetryDelay   = 250 * time.Millisecond
	sessionExternalIDAgent = "claude-code"
)

// SessionRepo es la parte del repo de sesiones que el syncer consume (D3).
type SessionRepo interface {
	CreateSession(ctx context.Context, p store.CreateSessionParams) (store.Session, error)
	SessionByExternalID(ctx context.Context, externalID string) (store.Session, error)
	CloseSession(ctx context.Context, id int64, note string) (store.ContextNote, error)
}

// RequestRepo es la parte del repo de requests que el syncer consume (D3).
type RequestRepo interface {
	AddRequest(ctx context.Context, p store.AddRequestParams) (store.Request, error)
}

// Pricer calcula el costo de un request normalizado (mismo seam que el
// daemon, design §3/D3).
type Pricer interface {
	Price(modelID string, usage wallet.Usage) (wallet.Cost, error)
}

// SyncedSessionInfo entrega metadata de la sesión recién sincronizada al hook OnSynced.
type SyncedSessionInfo struct {
	SessionID      int64
	ProjectID      int64
	ProjectName    string
	Cwd            string
	TranscriptPath string
}

// SyncDeps son las dependencias del syncer (composición root en cmd/).
// MaxLines 0 → DefaultMaxLines. OnSynced es opcional (auto-captura de fricción, ADR-0022).
type SyncDeps struct {
	Sessions SessionRepo
	Requests RequestRepo
	Pricer   Pricer
	Logger   *log.Logger
	MaxLines int
	OnSynced func(ctx context.Context, info SyncedSessionInfo) error
}

// SyncParams es la entrada de una sincronización: lo que CC manda en el
// hook SessionEnd.
type SyncParams struct {
	SessionID      string
	TranscriptPath string
	Cwd            string
}

// Syncer sincroniza transcripts de CC a los repos (REQ-14.3).
type Syncer struct {
	sessions SessionRepo
	requests RequestRepo
	pricer   Pricer
	logger   *log.Logger
	maxLines int
	onSynced func(ctx context.Context, info SyncedSessionInfo) error
}

// NewSyncer construye un Syncer con sus dependencias.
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
		onSynced: deps.OnSynced,
	}
}

func (s *Syncer) logf(format string, args ...any) {
	if s.logger != nil {
		s.logger.Printf("claude/sync: "+format, args...)
	}
}

// SyncSession sincroniza un transcript completo (main + subagentes) contra
// los repos (REQ-14.3). Idempotente por sessionId (D1): si la sesión ya
// existe con ese external_id, no duplica nada. Corre entera dentro de un
// context.WithTimeout de syncTimeout (budget CC 60s, headroom). Best-effort:
// devuelve nil cuando el transcript no existe (no-op) o el close falla.
func (s *Syncer) SyncSession(ctx context.Context, p SyncParams) error {
	syncCtx, cancel := context.WithTimeout(ctx, syncTimeout)
	defer cancel()

	if ok, err := s.transcriptAvailable(syncCtx, p.TranscriptPath); err != nil {
		s.logf("sesión %s: stat transcript: %v", p.SessionID, err)
		return nil
	} else if !ok {
		s.logf("sesión %s: transcript %s no disponible tras %d reintentos (no-op)",
			p.SessionID, p.TranscriptPath, transcriptRetries)
		return nil
	}

	tr, err := ParseTranscriptWithLimit(p.TranscriptPath, s.maxLines)
	if err != nil {
		return fmt.Errorf("claude/sync: parsear transcript %s: %w", p.TranscriptPath, err)
	}
	model := tr.DominantModel()
	if model == "" {
		// Cero turnos contabilizables: no se crea sesión (evita model=""
		// que viola la validación del repo, design §errores).
		s.logf("sesión %s: transcript sin turnos assistant (skip)", p.SessionID)
		return nil
	}

	// Dedupe por sessionId (D1): el índice UNIQUE parcial idx_sessions_external_id
	// es el guarda-races si dos SessionEnd concurren.
	if _, err := s.sessions.SessionByExternalID(syncCtx, p.SessionID); err == nil {
		s.logf("sesión %s: ya sincronizada (skip idempotente)", p.SessionID)
		return nil
	} else if !errors.Is(err, store.ErrNotFound) {
		return fmt.Errorf("claude/sync: dedupe sesión %s: %w", p.SessionID, err)
	}

	// G1 (T-5, SC-9): el timestamp real del PRIMER turno es el inicio de la
	// sesión. len==0 es imposible (DominantModel ya filtró cero turnos).
	var startedAt time.Time
	if len(tr.Turns) > 0 {
		startedAt = tr.Turns[0].Timestamp
	}

	extID := p.SessionID
	sess, err := s.sessions.CreateSession(syncCtx, store.CreateSessionParams{
		ProjectName: paths.BaseName(p.Cwd),
		RootPath:    p.Cwd,
		Agent:       sessionExternalIDAgent,
		Model:       model,
		ExternalID:  &extID,
		StartedAt:   startedAt,
	})
	if errors.Is(err, store.ErrAlreadySynced) {
		// G4 (T-6, D4): perdimos la carrera contra un proceso concurrente
		// (hook SessionEnd). El ganador persiste la sesión y sus turnos;
		// NOSOTROS no agregamos nada (evita el doble conteo).
		s.logf("sesión %s: ya sincronizada por proceso concurrente (skip)", p.SessionID)
		return nil
	}
	if err != nil {
		return fmt.Errorf("claude/sync: crear sesión %s: %w", p.SessionID, err)
	}
	s.logf("sesión %s: creada (id=%d, modelo=%s, %d turnos, %d descartados)",
		p.SessionID, sess.ID, model, len(tr.Turns), tr.Skipped)

	// Un request por turno assistant normalizado (REQ-14.2). Los errores de
	// repo/pricing se loguean y se sigue con el resto (best-effort R4).
	for _, turn := range tr.Turns {
		s.addTurn(syncCtx, p.SessionID, sess.ID, turn)
	}

	if _, err := s.sessions.CloseSession(syncCtx, sess.ID, ""); err != nil {
		// Sesión queda abierta; el dedupe por external_id evita re-sync.
		s.logf("sesión %s: close falló: %v", p.SessionID, err)
		return nil
	}
	s.logf("sesión %s: sincronizada y cerrada (id=%d)", p.SessionID, sess.ID)
	s.runOnSynced(syncCtx, p.SessionID, SyncedSessionInfo{
		SessionID:      sess.ID,
		ProjectID:      sess.ProjectID,
		ProjectName:    paths.BaseName(p.Cwd),
		Cwd:            p.Cwd,
		TranscriptPath: p.TranscriptPath,
	})
	return nil
}

func (s *Syncer) runOnSynced(ctx context.Context, extID string, info SyncedSessionInfo) {
	if s.onSynced == nil {
		return
	}
	defer func() {
		if r := recover(); r != nil {
			s.logf("sesión %s: onSynced panic (fail-soft): %v", extID, r)
		}
	}()
	if err := s.onSynced(ctx, info); err != nil {
		s.logf("sesión %s: onSynced error (fail-soft): %v", extID, err)
	}
}

// addTurn normaliza, precio y registra UN turno (REQ-14.2). Nunca rompe el
// sync: errores de turno individuales se loguean y se siguen.
func (s *Syncer) addTurn(ctx context.Context, sessionID string, sessID int64, turn Turn) {
	norm, ok := wallet.NormalizerFor("anthropic")
	if !ok {
		s.logf("sesión %s: sin normalizador anthropic (bug de build)", sessionID)
		return
	}
	u, err := norm.Normalize(wallet.ProviderUsage{
		InputTokens:              turn.InputTokens,
		OutputTokens:             turn.OutputTokens,
		CacheReadInputTokens:     turn.CacheReadInputTokens,
		CacheCreationInputTokens: turn.CacheCreationInputTokens,
	})
	if err != nil {
		s.logf("sesión %s: turno %s con usage inválido (skip): %v", sessionID, turn.RequestID, err)
		return
	}

	var costUSD *float64
	cost, err := s.pricer.Price(turn.Model, u)
	switch {
	case err == nil:
		c := round6(cost.USD)
		costUSD = &c
	case errors.Is(err, wallet.ErrNoRate):
		costUSD = nil // fail-soft REQ-14.7: cost_usd NULL, cache_hit igual
	default:
		s.logf("sesión %s: turno %s sin precio (skip): %v", sessionID, turn.RequestID, err)
		return
	}

	if _, err := s.requests.AddRequest(ctx, store.AddRequestParams{
		SessionID:        sessID,
		TS:               turn.Timestamp, // G1 (T-5, SC-8): día REAL del turno
		InputTokens:      int64(u.Input),
		OutputTokens:     int64(u.Output),
		CachedTokens:     int64(u.Cached),
		CacheWriteTokens: int64(u.CacheWrite),
		CostUSD:          costUSD,
		CacheHit:         u.Cached > 0,
	}); err != nil {
		s.logf("sesión %s: turno %s no registrado: %v", sessionID, turn.RequestID, err)
	}
}

// transcriptAvailable espera hasta transcriptRetries×250ms a que exista el
// transcript (SessionEnd puede dispararse antes de que CC termine de
// escribir). Devuelve (true, nil) si existe; (false, nil) si no existe tras
// los reintentos; (false, err) ante un error de stat distinto de IsNotExist
// o cancelación.
func (s *Syncer) transcriptAvailable(ctx context.Context, path string) (bool, error) {
	for attempt := 0; attempt <= transcriptRetries; attempt++ {
		if _, err := os.Stat(path); err == nil {
			return true, nil
		} else if !os.IsNotExist(err) {
			return false, err
		}
		if attempt < transcriptRetries {
			select {
			case <-time.After(transcriptRetryDelay):
			case <-ctx.Done():
				return false, ctx.Err()
			}
		}
	}
	return false, nil
}

// round6 redondea el costo a 6 decimales (mismo criterio que el daemon,
// design §5: cost_usd con hasta 6 decimales).
func round6(v float64) float64 {
	return math.Round(v*1e6) / 1e6
}
