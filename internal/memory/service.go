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
	"fmt"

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

// MemoryRepo son las operaciones de memorias que consume el Service
// (interfaces chicas en el lado del consumidor, AGENTS.md). Las implementa
// *store.MemoryRepo. ListMemories devuelve MemoryList (página + total, nota
// apply B1 — el endpoint /v1/memories exige total).
type MemoryRepo interface {
	SaveMemory(ctx context.Context, p store.SaveMemoryParams) (store.Memory, error)
	LatestContext(ctx context.Context, projectID int64) (store.Memory, error)
	ListMemories(ctx context.Context, q store.MemoryQuery) (store.MemoryList, error)
}

// SessionRepo son las operaciones de sesiones que consume el Service. Las
// implementa *store.SessionRepo.
type SessionRepo interface {
	CloseSession(ctx context.Context, id int64, note string) (store.ContextNote, error)
}

// Service implementa el ciclo mínimo de memoria: nota al cerrar (RF-5),
// reinyección (RF-6) y remember manual (RF-12), con redacción obligatoria
// antes de persistir (RF-13, RNF-10).
type Service struct {
	redactor Redactor
	memory   MemoryRepo
	sessions SessionRepo
}

// New construye el Service con DI explícita (RNF-2): redactor inyectable y
// repos de store. Sin singletons ni estado global.
func New(redactor Redactor, memory MemoryRepo, sessions SessionRepo) *Service {
	return &Service{redactor: redactor, memory: memory, sessions: sessions}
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
// redactado en el punto ÚNICO (RF-13, ADR-0006). Tags y snippet no se
// redactan en v0.1: ningún path de entrada los puebla (el content es el único
// campo de texto libre; documentado por si entra un path futuro).
func (s *Service) SaveMemory(ctx context.Context, p store.SaveMemoryParams) (store.Memory, error) {
	red, err := s.redactor.Redact(p.Content)
	if err != nil {
		return store.Memory{}, fmt.Errorf("memory: redactar content: %w", err)
	}
	p.Content = red.Text
	return s.memory.SaveMemory(ctx, p)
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
