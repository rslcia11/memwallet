// Package memory implementa el ciclo mínimo de memoria (RF-5, RF-6, RF-12):
// guardar la nota de contexto al cerrar sesión, recuperarla para reinyección
// al inicio de la siguiente, y el remember manual. Es un paquete hoja que
// consume interfaces chicas (seams): no importa daemon ni SQL (ADR-0011).
//
// ADR-0006: la redacción de secretos (RF-13, RNF-10) se inyecta como Redactor
// (seam #2, RNF-2) y es el punto ÚNICO por donde pasa toda memoria antes de
// persistir (SaveMemory y CloseSession) — el store nunca redacta y los
// handlers nunca redactan.
package memory

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"memwallet/internal/llm"
	"memwallet/internal/redact"
	"memwallet/internal/store"
)

// Redactor es el seam #2 del design §4 (RNF-2, ADR-0006): la implementación
// por defecto es redact.Redact; el daemon (composición root) inyecta la real
// y los tests pueden inyectar un fake. Sin singletons: DI explícita.
type Redactor interface {
	Redact(input string) (redact.Redaction, error)
}

// RedactorFunc adapta una función con la firma de Redact a la interfaz
// Redactor (patrón func-adapter). Uso: New(RedactorFunc(redact.Redact), ...).
type RedactorFunc func(string) (redact.Redaction, error)

// Redact implementa Redactor delegando en la función.
func (f RedactorFunc) Redact(input string) (redact.Redaction, error) { return f(input) }

// Repo son las operaciones de memorias que consume el Service (interfaces
// chicas en el lado del consumidor, AGENTS.md). Las implementa
// *store.MemoryRepo. ListMemories devuelve MemoryList (página + total, nota
// apply B1 — el endpoint /v1/memories exige total).
type Repo interface {
	SaveMemory(ctx context.Context, p store.SaveMemoryParams) (store.Memory, error)
	LatestContext(ctx context.Context, projectID int64) (store.Memory, error)
	ListMemories(ctx context.Context, q store.MemoryQuery) (store.MemoryList, error)
	RecordHits(ctx context.Context, updates map[int64]float64, hitAt time.Time) error
	StableMemories(ctx context.Context, projectID int64, limit int) ([]store.Memory, error)
	SearchMemories(ctx context.Context, q store.MemorySearchQuery) ([]store.MemorySearchHit, error)
	MemoryByID(ctx context.Context, id int64) (store.Memory, error)
	ProjectMemories(ctx context.Context, projectID int64, includeInvalidated bool) ([]store.Memory, error)
	ExistsByHash(ctx context.Context, projectID int64, hash string) (bool, error)
	SupersedeMemory(ctx context.Context, oldID, newID int64, at time.Time) error
	MemoryHistory(ctx context.Context, id int64) ([]store.Memory, error)
}

// SessionRepo son las operaciones de sesiones que consume el Service. Las
// implementa *store.SessionRepo.
type SessionRepo interface {
	CloseSession(ctx context.Context, id int64, note string) (store.ContextNote, error)
}

// ContextBundle agrupa el contexto estable (scope='project', cache-friendly)
// y el dinámico (última nota de sesión) recuperados para reinyección.
type ContextBundle struct {
	Stable  []store.Memory
	Dynamic []store.Memory
}

// SearchResult combina el resultado FTS5 BM25 con su vitalidad viva.
type SearchResult struct {
	Memory   store.Memory
	Score    float64
	BM25     float64
	Vitality float64
}

// Service implementa el ciclo de memoria: nota al cerrar (RF-5),
// reinyección cache-aware con hits/vitality (RF-6/REQ-M1), remember manual
// con redacción + guard anti-poisoning (RF-12/REQ-SEC1) y búsqueda FTS5.
type Service struct {
	redactor  Redactor
	memory    Repo
	sessions  SessionRepo
	judge     ContradictionJudge
	embedder  llm.EmbeddingClient
	embedRepo EmbeddingRepo
	now       func() time.Time
	decay     DecayConfig
}

// New construye el Service con DI explícita (RNF-2): redactor inyectable y
// repos de store. Sin singletons ni estado global.
func New(redactor Redactor, memory Repo, sessions SessionRepo) *Service {
	return &Service{
		redactor: redactor,
		memory:   memory,
		sessions: sessions,
		now:      time.Now,
		decay:    DefaultDecayConfig(),
	}
}

// WithJudge configura un ContradictionJudge opcional para resolver contradicciones.
func (s *Service) WithJudge(judge ContradictionJudge) *Service {
	s.judge = judge
	return s
}

// WithEmbedder configura búsqueda híbrida opcional (FTS5 + embeddings BLOB + RRF).
func (s *Service) WithEmbedder(embedder llm.EmbeddingClient, repo EmbeddingRepo) *Service {
	s.embedder = embedder
	s.embedRepo = repo
	return s
}

// WithClock inyecta un reloj determinístico para tests de decay/vitality.
func (s *Service) WithClock(now func() time.Time) *Service {
	if now != nil {
		s.now = now
	}
	return s
}

// CloseSession cierra la sesión y, si note != "", persiste la nota de
// contexto como memoria fact/session/source=shim (RF-5). La nota se redacta
// ANTES de persistir (RF-13, ADR-0006): punto único de redacción, el store
// recibe solo el texto ya redactado. Nota vacía → cierre sin memoria.
func (s *Service) CloseSession(ctx context.Context, sessionID int64, note string) (store.ContextNote, error) {
	if note == "" {
		return s.sessions.CloseSession(ctx, sessionID, "")
	}
	red, err := s.redactor.Redact(note)
	if err != nil {
		return store.ContextNote{}, fmt.Errorf("memory: redactar nota: %w", err)
	}
	return s.sessions.CloseSession(ctx, sessionID, red.Text)
}

// SaveMemory persiste una memoria (remember manual, RF-12) con el content
// redactado en el punto ÚNICO (RF-13, ADR-0006) e inspeccionado por el guard
// anti-poisoning (REQ-SEC1, modo flag+neutralización fail-soft R4).
func (s *Service) SaveMemory(ctx context.Context, p store.SaveMemoryParams) (store.Memory, error) {
	red, err := s.redactor.Redact(p.Content)
	if err != nil {
		return store.Memory{}, fmt.Errorf("memory: redactar content: %w", err)
	}
	p.Content = red.Text
	if InspectContent(p.Content).Suspect {
		p.Tags = AppendUniqueTag(p.Tags, TagInjectionSuspect)
	}
	saved, err := s.memory.SaveMemory(ctx, p)
	if err != nil {
		return store.Memory{}, err
	}
	// Embedding best-effort sobre el contenido YA redactado (nunca rompe SaveMemory).
	if s.embedder != nil && s.embedder.Enabled() && s.embedRepo != nil {
		if vec, eErr := s.embedder.Embed(ctx, saved.Content); eErr == nil && len(vec) > 0 {
			_ = s.embedRepo.UpsertEmbedding(ctx, saved.ID, s.embedder.Model(), vec)
		}
	}
	return saved, nil
}

// Context devuelve memorias estables (scope='project') y la última nota de
// sesión del proyecto para reinyección cache-aware, incrementando hits y
// refrescando la vitalidad de las memorias devueltas (REQ-M1, REQ-SEC1).
func (s *Service) Context(ctx context.Context, projectID int64) (ContextBundle, error) {
	stable, err := s.memory.StableMemories(ctx, projectID, 5)
	if err != nil {
		return ContextBundle{}, err
	}
	var dynamic []store.Memory
	latest, err := s.memory.LatestContext(ctx, projectID)
	switch {
	case err == nil:
		dynamic = []store.Memory{latest}
	case errors.Is(err, store.ErrNoContext):
		if len(stable) == 0 {
			return ContextBundle{}, err
		}
	default:
		return ContextBundle{}, err
	}

	now := s.now().UTC()
	updates := make(map[int64]float64, len(stable)+len(dynamic))
	for i := range stable {
		stable[i].Hits++
		stable[i].LastHitAt = &now
		v := ComputeVitality(stable[i], now, s.decay)
		stable[i].Vitality = v
		updates[stable[i].ID] = v
	}
	for i := range dynamic {
		dynamic[i].Hits++
		dynamic[i].LastHitAt = &now
		v := ComputeVitality(dynamic[i], now, s.decay)
		dynamic[i].Vitality = v
		updates[dynamic[i].ID] = v
	}
	// Best-effort: el tracking de hits nunca debe romper una lectura de contexto.
	_ = s.memory.RecordHits(ctx, updates, now)
	return ContextBundle{Stable: stable, Dynamic: dynamic}, nil
}

// Search ejecuta búsqueda FTS5 BM25 y, si hay EmbeddingClient habilitado,
// fusiona resultados semánticos mediante Reciprocal Rank Fusion (k=60) × vitalidad.
// Ante ausencia o fallo del embedder degrada silenciosamente a FTS5 puro.
func (s *Service) Search(ctx context.Context, q store.MemorySearchQuery) ([]SearchResult, error) {
	ftsHits, err := s.memory.SearchMemories(ctx, q)
	if err != nil {
		return nil, err
	}
	now := s.now().UTC()
	limit := q.Limit
	if limit <= 0 {
		limit = 20
	}

	if s.embedder != nil && s.embedder.Enabled() && s.embedRepo != nil {
		if hybrid, ok := s.searchHybridRRF(ctx, q, ftsHits, limit, now); ok {
			return hybrid, nil
		}
	}

	out := make([]SearchResult, 0, len(ftsHits))
	for _, h := range ftsHits {
		v := ComputeVitality(h.Memory, now, s.decay)
		h.Memory.Vitality = v
		score := h.BM25 * (0.2 + 0.8*v)
		out = append(out, SearchResult{
			Memory:   h.Memory,
			Score:    score,
			BM25:     h.BM25,
			Vitality: v,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		return out[i].Memory.ID > out[j].Memory.ID
	})
	return out, nil
}

func (s *Service) searchHybridRRF(ctx context.Context, q store.MemorySearchQuery, ftsHits []store.MemorySearchHit, limit int, now time.Time) ([]SearchResult, bool) {
	qVec, err := s.embedder.Embed(ctx, q.Query)
	if err != nil || len(qVec) == 0 {
		return nil, false
	}
	stored, err := s.embedRepo.ListEmbeddingsByProject(ctx, q.ProjectID, s.embedder.Model(), q.IncludeInvalidated)
	if err != nil || len(stored) == 0 {
		return nil, false
	}

	type vecCandidate struct {
		id  int64
		sim float64
	}
	vecCands := make([]vecCandidate, 0, len(stored))
	for _, emb := range stored {
		sim := CosineSimilarity(qVec, emb.Vector)
		if sim > minCosineThreshold {
			vecCands = append(vecCands, vecCandidate{id: emb.MemoryID, sim: sim})
		}
	}
	sort.Slice(vecCands, func(i, j int) bool {
		if vecCands[i].sim != vecCands[j].sim {
			return vecCands[i].sim > vecCands[j].sim
		}
		return vecCands[i].id > vecCands[j].id
	})

	ftsIDs := make([]int64, 0, len(ftsHits))
	byID := make(map[int64]store.Memory, len(ftsHits)+len(vecCands))
	bm25ByID := make(map[int64]float64, len(ftsHits))
	for _, h := range ftsHits {
		ftsIDs = append(ftsIDs, h.Memory.ID)
		byID[h.Memory.ID] = h.Memory
		bm25ByID[h.Memory.ID] = h.BM25
	}
	vecIDs := make([]int64, 0, len(vecCands))
	for _, vc := range vecCands {
		vecIDs = append(vecIDs, vc.id)
	}
	if len(vecIDs) == 0 {
		return nil, false
	}

	rrfScores := FuseRRF(ftsIDs, vecIDs)
	out := make([]SearchResult, 0, len(rrfScores))
	for id, rrfScore := range rrfScores {
		m, ok := byID[id]
		if !ok {
			fetched, fErr := s.memory.MemoryByID(ctx, id)
			if fErr != nil || (!q.IncludeInvalidated && fetched.InvalidatedAt != nil) {
				continue
			}
			m = fetched
		}
		v := ComputeVitality(m, now, s.decay)
		m.Vitality = v
		out = append(out, SearchResult{
			Memory:   m,
			Score:    rrfScore * (0.2 + 0.8*v),
			BM25:     bm25ByID[id],
			Vitality: v,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		return out[i].Memory.ID > out[j].Memory.ID
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out, true
}

// LatestContext devuelve la última nota fact/session no invalidada del
// proyecto para reinyección al inicio de la siguiente sesión (RF-6, ES-3).
// El contenido ya está redactado (se persiste redactado): no hay redacción
// en la lectura. Sin notas → store.ErrNoContext (el daemon responde 404
// no_context).
func (s *Service) LatestContext(ctx context.Context, projectID int64) (store.Memory, error) {
	return s.memory.LatestContext(ctx, projectID)
}

// ListMemories lista memorias con filtros y paginación (RF-12: remember
// manual recuperable/listable, ES-5).
func (s *Service) ListMemories(ctx context.Context, q store.MemoryQuery) (store.MemoryList, error) {
	return s.memory.ListMemories(ctx, q)
}

// SaveMemoryAndResolve guarda una memoria nueva y evalúa contradicciones contra las
// memorias activas más similares (top-K=5 FTS5) si hay un ContradictionJudge configurado.
func (s *Service) SaveMemoryAndResolve(ctx context.Context, p store.SaveMemoryParams) (ResolutionResult, error) {
	saved, err := s.SaveMemory(ctx, p)
	if err != nil {
		return ResolutionResult{}, err
	}
	return s.ResolveContradictions(ctx, saved)
}

// ResolveContradictions compara una memoria recién guardada contra candidatos
// FTS5 del mismo proyecto e invalida las contradicciones/refinamientos de alta confianza.
func (s *Service) ResolveContradictions(ctx context.Context, saved store.Memory) (ResolutionResult, error) {
	res := ResolutionResult{Memory: saved}
	if s.judge == nil {
		return res, nil
	}
	candidates, err := s.memory.SearchMemories(ctx, store.MemorySearchQuery{
		ProjectID: &saved.ProjectID,
		Query:     saved.Content,
		Limit:     contradictionCandidateLimit + 1,
		MatchAny:  true,
	})
	if err != nil {
		// Fail-soft: no bloquear el flujo si FTS5 falla con query especial.
		return res, nil
	}
	res.UsedJudge = true
	now := s.now().UTC()
	for _, cand := range candidates {
		if cand.Memory.ID == saved.ID || cand.Memory.InvalidatedAt != nil {
			continue
		}
		if res.JudgedCount >= contradictionCandidateLimit {
			break
		}
		res.JudgedCount++
		j, jErr := s.judge.Judge(ctx, cand.Memory, saved)
		if jErr != nil {
			continue
		}
		if (j.Relation == RelationContradicts || j.Relation == RelationRefines) && j.Confidence >= contradictionConfidenceThreshold {
			if err := s.memory.SupersedeMemory(ctx, cand.Memory.ID, saved.ID, now); err == nil {
				res.SupersededIDs = append(res.SupersededIDs, cand.Memory.ID)
			}
		}
	}
	return res, nil
}

// Supersede marca manualmente una memoria previa como invalidada por otra nueva.
func (s *Service) Supersede(ctx context.Context, oldID, newID int64) error {
	return s.memory.SupersedeMemory(ctx, oldID, newID, s.now().UTC())
}

// History devuelve la línea evolutiva completa de una memoria (predecesoras y sucesoras).
func (s *Service) History(ctx context.Context, id int64) ([]store.Memory, error) {
	return s.memory.MemoryHistory(ctx, id)
}

// ProjectMemories lista todas las memorias del proyecto en orden determinista.
func (s *Service) ProjectMemories(ctx context.Context, projectID int64, includeInvalidated bool) ([]store.Memory, error) {
	return s.memory.ProjectMemories(ctx, projectID, includeInvalidated)
}

// ExistsByHash consulta si ya existe una memoria con ese content_hash en el proyecto.
func (s *Service) ExistsByHash(ctx context.Context, projectID int64, hash string) (bool, error) {
	return s.memory.ExistsByHash(ctx, projectID, hash)
}

// MemoryByID devuelve una memoria por su identificador.
func (s *Service) MemoryByID(ctx context.Context, id int64) (store.Memory, error) {
	return s.memory.MemoryByID(ctx, id)
}
