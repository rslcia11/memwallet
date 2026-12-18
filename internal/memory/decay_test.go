package memory

import (
	"testing"
	"time"

	"memwallet/internal/store"
)

func TestComputeVitality(t *testing.T) {
	cfg := DefaultDecayConfig()
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)

	t.Run("reciente y con hits supera a memoria fría de igual edad", func(t *testing.T) {
		age := now.Add(-4 * 24 * time.Hour)
		lastHit := now.Add(-6 * time.Hour)
		cold := store.Memory{Scope: "session", Confidence: 1.0, Hits: 0, CreatedAt: age}
		hot := store.Memory{Scope: "session", Confidence: 1.0, Hits: 3, CreatedAt: age, LastHitAt: &lastHit}

		vc := ComputeVitality(cold, now, cfg)
		vh := ComputeVitality(hot, now, cfg)
		if vh <= vc {
			t.Errorf("hot vitality (%v) <= cold (%v)", vh, vc)
		}
		if vc >= 0.30 {
			t.Errorf("cold session tras 4 días = %v, want < 0.30", vc)
		}
		if vh < 0.80 {
			t.Errorf("hot reinforced = %v, want >= 0.80", vh)
		}
	})

	t.Run("memoria de proyecto decae mucho más lento que sesión", func(t *testing.T) {
		age := now.Add(-15 * 24 * time.Hour)
		sessMem := store.Memory{Scope: "session", Confidence: 1.0, CreatedAt: age}
		projMem := store.Memory{Scope: "project", Confidence: 1.0, CreatedAt: age}

		if vp, vs := ComputeVitality(projMem, now, cfg), ComputeVitality(sessMem, now, cfg); vp <= vs || vp < 0.80 {
			t.Errorf("project=%v session=%v, want project >> session y >= 0.80", vp, vs)
		}
	})

	t.Run("clampa siempre en [0,1]", func(t *testing.T) {
		m := store.Memory{Scope: "project", Confidence: 1.0, Hits: 50, CreatedAt: now.Add(time.Hour)}
		v := ComputeVitality(m, now, cfg)
		if v < 0 || v > 1 {
			t.Errorf("vitality = %v fuera de [0,1]", v)
		}
	})
}

func TestRetrospectivePredicates(t *testing.T) {
	cfg := DefaultDecayConfig()
	now := time.Now().UTC()

	hot := store.Memory{Scope: "session", Hits: 3}
	if !ShouldPromote(hot, 0.82, cfg) {
		t.Error("ShouldPromote(hot) = false, want true")
	}
	if ShouldPromote(store.Memory{Scope: "project", Hits: 5}, 0.95, cfg) {
		t.Error("ShouldPromote(ya project) = true, want false")
	}
	if ShouldArchive(hot, 0.10, cfg) {
		t.Error("ShouldArchive(hits=3) = true, want false")
	}

	cold := store.Memory{Scope: "session", Hits: 0}
	if !ShouldArchive(cold, 0.10, cfg) {
		t.Error("ShouldArchive(cold) = false, want true")
	}
	if ShouldArchive(store.Memory{Scope: "sprint", Hits: 0}, 0.10, cfg) {
		t.Error("ShouldArchive(sprint) = true, want false (solo session)")
	}
	if ShouldArchive(store.Memory{Scope: "session", Hits: 0, InvalidatedAt: &now}, 0.10, cfg) {
		t.Error("ShouldArchive(ya invalidada) = true, want false")
	}
}
