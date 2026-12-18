// Package sprint implementa la gobernanza SCRUM de memwallet (Fase 3A):
// ciclo de vida de sprints (1 activo por proyecto), retrospectiva automática
// con promoción/archivo por vitalidad y cálculo de token burndown (REQ-S1..S3,
// REQ-M2).
package sprint

import (
	"context"
	"path/filepath"
	"strings"
	"time"

	"memwallet/internal/memory"
	"memwallet/internal/store"
	"memwallet/internal/wallet"
)

// Repo define las operaciones de persistencia de sprints requeridas por el
// servicio (interfaz chica en el lado del consumidor).
type Repo interface {
	StartSprint(ctx context.Context, projectID int64, goal string, startedAt time.Time) (store.Sprint, error)
	ActiveSprint(ctx context.Context, projectID int64) (store.Sprint, error)
	SprintByID(ctx context.Context, id int64) (store.Sprint, error)
	CloseSprint(ctx context.Context, id int64, closedAt time.Time) (store.Sprint, error)
	SprintReport(ctx context.Context, sprintID int64) (store.SprintReport, error)
}

// MemoryLifecycleRepo agrupa las operaciones del ciclo de vida de memorias
// ejecutadas durante la retrospectiva de cierre de sprint.
type MemoryLifecycleRepo interface {
	SprintMemories(ctx context.Context, projectID, sprintID int64) ([]store.Memory, error)
	PromoteMemory(ctx context.Context, id int64, vitality float64) error
	ArchiveMemory(ctx context.Context, id int64, vitality float64, archivedAt time.Time) error
}

// ProjectRepo resuelve proyectos por root_path (upsert en start, lookup en
// active).
type ProjectRepo interface {
	UpsertProject(ctx context.Context, name, rootPath string) (store.Project, error)
	ProjectByRootPath(ctx context.Context, rootPath string) (store.Project, error)
}

// Deps agrupa las dependencias explícitas de sprint.Service.
type Deps struct {
	Sprints  Repo
	Memories MemoryLifecycleRepo
	Projects ProjectRepo
	Pricing  wallet.Pricing
	Now      func() time.Time
	Decay    memory.DecayConfig
}

// CloseResult resume el cierre de sprint y las acciones de la retrospectiva
// automática (REQ-M2).
type CloseResult struct {
	Sprint      store.Sprint
	PromotedIDs []int64
	ArchivedIDs []int64
	KeptCount   int
	Report      store.SprintReport
}

// Service orquesta el ciclo SCRUM y los reportes de economía de tokens.
type Service struct {
	sprints  Repo
	memories MemoryLifecycleRepo
	projects ProjectRepo
	pricing  wallet.Pricing
	now      func() time.Time
	decay    memory.DecayConfig
}

// New construye un Service con DI explícita.
func New(deps Deps) *Service {
	now := deps.Now
	if now == nil {
		now = time.Now
	}
	decay := deps.Decay
	if decay.StabilitySessionDays == 0 {
		decay = memory.DefaultDecayConfig()
	}
	return &Service{
		sprints:  deps.Sprints,
		memories: deps.Memories,
		projects: deps.Projects,
		pricing:  deps.Pricing,
		now:      now,
		decay:    decay,
	}
}

// Start abre un sprint activo para rootPath con el objetivo dado (REQ-S1).
func (s *Service) Start(ctx context.Context, projectName, rootPath, goal string) (store.Sprint, error) {
	if strings.TrimSpace(rootPath) == "" {
		return store.Sprint{}, store.ErrInvalid
	}
	if strings.TrimSpace(projectName) == "" {
		projectName = filepath.Base(rootPath)
	}
	proj, err := s.projects.UpsertProject(ctx, projectName, rootPath)
	if err != nil {
		return store.Sprint{}, err
	}
	return s.sprints.StartSprint(ctx, proj.ID, goal, s.now().UTC())
}

// Active devuelve el sprint activo del proyecto identificado por rootPath.
func (s *Service) Active(ctx context.Context, rootPath string) (store.Sprint, error) {
	proj, err := s.projects.ProjectByRootPath(ctx, rootPath)
	if err != nil {
		return store.Sprint{}, err
	}
	return s.sprints.ActiveSprint(ctx, proj.ID)
}

// Close ejecuta la retrospectiva automática sobre las memorias del sprint
// (promoción a project / archivo lógico de frías), cierra el sprint y devuelve
// el reporte final (REQ-S1, REQ-M2, REQ-S3).
func (s *Service) Close(ctx context.Context, sprintID int64) (CloseResult, error) {
	sp, err := s.sprints.SprintByID(ctx, sprintID)
	if err != nil {
		return CloseResult{}, err
	}
	if sp.Status == "closed" {
		return CloseResult{}, store.ErrAlreadyClosed
	}

	now := s.now().UTC()
	mems, err := s.memories.SprintMemories(ctx, sp.ProjectID, sp.ID)
	if err != nil {
		return CloseResult{}, err
	}

	res := CloseResult{
		PromotedIDs: []int64{},
		ArchivedIDs: []int64{},
	}
	for _, m := range mems {
		v := memory.ComputeVitality(m, now, s.decay)
		switch {
		case memory.ShouldPromote(m, v, s.decay):
			if err := s.memories.PromoteMemory(ctx, m.ID, v); err != nil {
				return CloseResult{}, err
			}
			res.PromotedIDs = append(res.PromotedIDs, m.ID)
		case memory.ShouldArchive(m, v, s.decay):
			if err := s.memories.ArchiveMemory(ctx, m.ID, v, now); err != nil {
				return CloseResult{}, err
			}
			res.ArchivedIDs = append(res.ArchivedIDs, m.ID)
		default:
			res.KeptCount++
		}
	}

	closed, err := s.sprints.CloseSprint(ctx, sp.ID, now)
	if err != nil {
		return CloseResult{}, err
	}
	res.Sprint = closed

	rep, err := s.Report(ctx, closed.ID)
	if err != nil {
		return CloseResult{}, err
	}
	res.Report = rep
	return res, nil
}

// Report devuelve las métricas de economía del sprint enriquecidas con el
// ahorro estimado por cache hits según el pricing vigente (REQ-S3).
func (s *Service) Report(ctx context.Context, sprintID int64) (store.SprintReport, error) {
	rep, err := s.sprints.SprintReport(ctx, sprintID)
	if err != nil {
		return store.SprintReport{}, err
	}
	now := s.now().UTC()
	var savings float64
	for _, mc := range rep.CachedByModel {
		for _, m := range s.pricing.ModelsFor(mc.Model) {
			if m.ActiveAt(now) {
				diff := m.InputPerMtok - m.CacheReadRate()
				if diff > 0 {
					savings += float64(mc.CachedTokens) / 1_000_000.0 * diff
				}
				break
			}
		}
	}
	rep.EstimatedCacheSavingsUSD = savings
	return rep, nil
}
