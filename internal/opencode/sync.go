// sync.go — sync de una sesión de opencode.db a los repos del store
// (ADR-0016, homólogo de internal/claude/sync.go). A diferencia del shim en
// vivo (fetch por delta de mensaje, best-effort), el syncer lee los totales
// YA FINALES de cada mensaje completado directo de opencode.db: no hay
// deltas que trackear ni carrera de streaming.
package opencode

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math"

	"memwallet/internal/paths"
	"memwallet/internal/store"
	"memwallet/internal/wallet"
)

// sessionExternalIDAgent es el valor de Session.Agent para las sesiones
// sincronizadas por este paquete (distinto de "opencode" que ya usa el
// registro lazy del shim — mismo agente, pero estas SÍ traen ExternalID).
const sessionExternalIDAgent = "opencode"

// SessionRepo es la parte del repo de sesiones que el syncer consume (D3,
// mismo patrón que internal/claude).
type SessionRepo interface {
	CreateSession(ctx context.Context, p store.CreateSessionParams) (store.Session, error)
	SessionByExternalID(ctx context.Context, externalID string) (store.Session, error)
	CloseSession(ctx context.Context, id int64, note string) (store.ContextNote, error)
}

// RequestRepo es la parte del repo de requests que el syncer consume (D3).
type RequestRepo interface {
	AddRequest(ctx context.Context, p store.AddRequestParams) (store.Request, error)
}

// Pricer calcula el costo de un request normalizado (mismo seam que
// internal/claude y el daemon).
type Pricer interface {
	Price(modelID string, usage wallet.Usage) (wallet.Cost, error)
}

// SyncDeps son las dependencias del syncer (composición root en cmd/). El
// Syncer NO sostiene su propia conexión a opencode.db (a diferencia de v1
// de este diseño): la recibe por parámetro en cada SyncSession, dueña y
// abierta/cerrada por el Scanner (ADR-0016) — evita dos conexiones
// concurrentes al mismo archivo y no exige que opencode.db exista al
// arrancar el daemon (resiliencia: el founder puede instalar OpenCode
// después).
type SyncDeps struct {
	Sessions SessionRepo
	Requests RequestRepo
	Pricer   Pricer
	Logger   *log.Logger
}

// Syncer sincroniza sesiones de opencode.db a los repos de memwallet.
type Syncer struct {
	sessions SessionRepo
	requests RequestRepo
	pricer   Pricer
	logger   *log.Logger
}

// NewSyncer construye un Syncer con sus dependencias.
func NewSyncer(deps SyncDeps) *Syncer {
	return &Syncer{
		sessions: deps.Sessions,
		requests: deps.Requests,
		pricer:   deps.Pricer,
		logger:   deps.Logger,
	}
}

func (s *Syncer) logf(format string, args ...any) {
	if s.logger != nil {
		s.logger.Printf("opencode/sync: "+format, args...)
	}
}

// SessionSynced reporta si el external_id ya está sincronizado (el scanner
// lo usa para saltear sesiones ANTES de leer sus mensajes).
func (s *Syncer) SessionSynced(ctx context.Context, externalID string) bool {
	_, err := s.sessions.SessionByExternalID(ctx, externalID)
	return err == nil
}

// SyncSession sincroniza UNA sesión de opencode (id "ses_...", directory =
// cwd de la sesión) contra los repos, leyendo sus turnos de db (dueña y
// abierta/cerrada por el llamador, ADR-0016). Idempotente por external_id
// (D1): si la sesión ya existe con ese id, no duplica nada. Sesiones sin
// turnos contabilizables (todo abortado/cero tokens) no crean fila.
func (s *Syncer) SyncSession(ctx context.Context, db *DB, sessionID, directory string) error {
	turns, err := db.AssistantTurns(ctx, sessionID)
	if err != nil {
		return fmt.Errorf("opencode/sync: turnos de %s: %w", sessionID, err)
	}

	var billable []Turn
	for _, t := range turns {
		// Mismo filtro que reportTokens del shim (shim.mjs): un turno sin
		// input ni output (abortado, MessageAbortedError) no aporta costo.
		if t.Tokens.Input+t.Tokens.Output <= 0 {
			continue
		}
		billable = append(billable, t)
	}
	if len(billable) == 0 {
		s.logf("sesión %s: sin turnos contabilizables (skip)", sessionID)
		return nil
	}

	if s.SessionSynced(ctx, sessionID) {
		s.logf("sesión %s: ya sincronizada (skip idempotente)", sessionID)
		return nil
	}

	extID := sessionID
	sess, err := s.sessions.CreateSession(ctx, store.CreateSessionParams{
		ProjectName: paths.BaseName(directory),
		RootPath:    directory,
		Agent:       sessionExternalIDAgent,
		Model:       dominantModel(billable),
		ExternalID:  &extID,
		StartedAt:   billable[0].Timestamp,
	})
	if errors.Is(err, store.ErrAlreadySynced) {
		// Guarda-races: perdimos contra un scan/sync concurrente para la
		// misma sesión. El ganador ya persistió todo; no duplicamos nada.
		s.logf("sesión %s: ya sincronizada por proceso concurrente (skip)", sessionID)
		return nil
	}
	if err != nil {
		return fmt.Errorf("opencode/sync: crear sesión %s: %w", sessionID, err)
	}
	s.logf("sesión %s: creada (id=%d, modelo=%s, %d turnos)", sessionID, sess.ID, sess.Model, len(billable))

	for _, turn := range billable {
		s.addTurn(ctx, sessionID, sess.ID, turn)
	}

	if _, err := s.sessions.CloseSession(ctx, sess.ID, ""); err != nil {
		s.logf("sesión %s: close falló: %v", sessionID, err)
		return nil
	}
	s.logf("sesión %s: sincronizada y cerrada (id=%d)", sessionID, sess.ID)
	return nil
}

// addTurn normaliza, precia y registra UN turno. La forma de opencode.db
// (remanente no cacheado + cache read + cache write por separado) es
// estructuralmente la MISMA que la semántica Anthropic que ya resuelve
// wallet.NormalizerFor("anthropic") (gotcha Q2, internal/wallet/normalize.go)
// — se reusa ese normalizador sin importar de qué provider real vino el
// modelo: opencode ya desambiguó los campos por nosotros (ADR-0016). Errores
// de precio/registro individuales se loguean y se sigue con el resto
// (best-effort, mismo criterio que internal/claude).
func (s *Syncer) addTurn(ctx context.Context, sessionID string, sessID int64, turn Turn) {
	norm, ok := wallet.NormalizerFor("anthropic")
	if !ok {
		s.logf("sesión %s: sin normalizador anthropic (bug de build)", sessionID)
		return
	}
	u, err := norm.Normalize(wallet.ProviderUsage{
		InputTokens:              turn.Tokens.Input,
		OutputTokens:             turn.Tokens.Output,
		CacheReadInputTokens:     turn.Tokens.Cache.Read,
		CacheCreationInputTokens: turn.Tokens.Cache.Write,
	})
	if err != nil {
		s.logf("sesión %s: turno %s con usage inválido (skip): %v", sessionID, turn.MessageID, err)
		return
	}

	var costUSD *float64
	cost, err := s.pricer.Price(turn.Model, u)
	switch {
	case err == nil:
		c := round6(cost.USD)
		costUSD = &c
	case errors.Is(err, wallet.ErrNoRate):
		costUSD = nil // fail-soft: cost_usd NULL, cache_hit igual se registra
	default:
		s.logf("sesión %s: turno %s sin precio (skip): %v", sessionID, turn.MessageID, err)
		return
	}

	if _, err := s.requests.AddRequest(ctx, store.AddRequestParams{
		SessionID:        sessID,
		TS:               turn.Timestamp,
		InputTokens:      int64(u.Input),
		OutputTokens:     int64(u.Output),
		CachedTokens:     int64(u.Cached),
		CacheWriteTokens: int64(u.CacheWrite),
		CostUSD:          costUSD,
		CacheHit:         u.Cached > 0,
	}); err != nil {
		s.logf("sesión %s: turno %s no registrado: %v", sessionID, turn.MessageID, err)
	}
}

// dominantModel devuelve el modelo más frecuente entre los turnos
// facturables: una sesión puede cambiar de modelo a mitad de camino (se
// factura por turno, con el modelo real de CADA turno), pero la fila de
// Session necesita un modelo representativo único.
func dominantModel(turns []Turn) string {
	freq := map[string]int{}
	best, bestN := "", 0
	for _, t := range turns {
		if t.Model == "" {
			continue
		}
		freq[t.Model]++
		if freq[t.Model] > bestN {
			best, bestN = t.Model, freq[t.Model]
		}
	}
	return best
}

// round6 redondea el costo a 6 decimales (mismo criterio que
// internal/claude y el daemon).
func round6(v float64) float64 {
	return math.Round(v*1e6) / 1e6
}
