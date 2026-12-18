package buildinfo

import (
	"strings"
	"testing"
)

func TestGetDefaultsAndOverride(t *testing.T) {
	origVer, origCommit, origDate := Version, Commit, Date
	t.Cleanup(func() {
		Version, Commit, Date = origVer, origCommit, origDate
	})

	def := Get()
	if def.Version != "0.1.0" || def.Commit != "dev" || def.Date != "unknown" {
		t.Fatalf("defaults inesperados: %+v", def)
	}
	if !strings.Contains(def.String(), "memwallet 0.1.0") {
		t.Fatalf("String() inesperado: %q", def.String())
	}

	Version = "1.0.0"
	Commit = "abc1234"
	Date = "2026-12-18T00:00:00Z"

	got := Get()
	if got.Version != "1.0.0" || got.Commit != "abc1234" || got.Date != "2026-12-18T00:00:00Z" {
		t.Fatalf("override inesperado: %+v", got)
	}
	if !strings.Contains(got.String(), "memwallet 1.0.0 (commit=abc1234") {
		t.Fatalf("String() override inesperado: %q", got.String())
	}
}
