package memory

import (
	"math"
	"time"

	"memwallet/internal/store"
)

// DecayConfig define los parámetros determinísticos de vitalidad (Ebbinghaus +
// ACT-R) y los umbrales de la retrospectiva automática al cerrar un sprint
// (REQ-M1, REQ-M2).
type DecayConfig struct {
	StabilitySessionDays float64
	StabilitySprintDays  float64
	StabilityProjectDays float64
	HitReinforcementDays float64
	PromoteMinHits       int
	PromoteMinVitality   float64
	ArchiveMaxVitality   float64
}

// DefaultDecayConfig devuelve los valores por defecto de Slice 3A.
func DefaultDecayConfig() DecayConfig {
	return DecayConfig{
		StabilitySessionDays: 3.0,
		StabilitySprintDays:  14.0,
		StabilityProjectDays: 90.0,
		HitReinforcementDays: 2.0,
		PromoteMinHits:       2,
		PromoteMinVitality:   0.60,
		ArchiveMaxVitality:   0.25,
	}
}

func (c DecayConfig) baseStability(scope string) float64 {
	switch scope {
	case "project":
		if c.StabilityProjectDays > 0 {
			return c.StabilityProjectDays
		}
		return 90.0
	case "sprint":
		if c.StabilitySprintDays > 0 {
			return c.StabilitySprintDays
		}
		return 14.0
	default:
		if c.StabilitySessionDays > 0 {
			return c.StabilitySessionDays
		}
		return 3.0
	}
}

// ComputeVitality calcula la vitalidad ∈ [0,1] combinando curva de olvido de
// Ebbinghaus (R = exp(-t/S)) con refuerzo de frecuencia tipo ACT-R sobre
// hits, recencia (last_hit_at ?? created_at), scope y confidence (REQ-M1).
func ComputeVitality(m store.Memory, now time.Time, cfg DecayConfig) float64 {
	ref := m.CreatedAt
	if m.LastHitAt != nil && m.LastHitAt.After(ref) {
		ref = *m.LastHitAt
	}
	if ref.IsZero() {
		ref = now
	}
	days := now.Sub(ref).Hours() / 24.0
	if days < 0 {
		days = 0
	}
	hits := m.Hits
	if hits < 0 {
		hits = 0
	}
	stability := cfg.baseStability(m.Scope) + cfg.HitReinforcementDays*float64(hits)
	retention := math.Exp(-days / stability)

	conf := m.Confidence
	if conf <= 0 {
		conf = 1.0
	}
	v := conf * retention * (1.0 + 0.15*math.Log(1.0+float64(hits)))
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

// ShouldPromote indica si una memoria session/sprint alcanzó suficiente uso y
// vitalidad para promoverse a scope='project' al cerrar un sprint (REQ-M2).
func ShouldPromote(m store.Memory, vitality float64, cfg DecayConfig) bool {
	if m.Scope == "project" || m.InvalidatedAt != nil {
		return false
	}
	return m.Hits >= int64(cfg.PromoteMinHits) && vitality >= cfg.PromoteMinVitality
}

// ShouldArchive indica si una memoria de sesión fría (cero hits y vitalidad
// bajo umbral) debe archivarse lógicamente al cerrar un sprint (REQ-M2).
func ShouldArchive(m store.Memory, vitality float64, cfg DecayConfig) bool {
	if m.Scope != "session" || m.InvalidatedAt != nil {
		return false
	}
	return m.Hits == 0 && vitality < cfg.ArchiveMaxVitality
}
