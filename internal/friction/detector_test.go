package friction

import (
	"strings"
	"testing"
)

func TestDetector_AnalyzeSignals(t *testing.T) {
	det := New(DefaultConfig())

	tests := []struct {
		name         string
		events       []ToolEvent
		wantDetected bool
		wantSeverity string
		wantKinds    []Kind
	}{
		{
			name:         "vacío sin fricción",
			events:       nil,
			wantDetected: false,
		},
		{
			name: "flujo normal sin señales",
			events: []ToolEvent{
				{ToolName: "Read", Target: "a.go"},
				{ToolName: "Edit", Target: "a.go"},
				{ToolName: "Bash", Target: "go test ./...", IsError: false},
			},
			wantDetected: false,
		},
		{
			name: "error repetido normalizando rutas y líneas",
			events: []ToolEvent{
				{ToolName: "Bash", IsError: true, ErrorText: `C:\repo\a.go:12:5: undefined: Foo`},
				{ToolName: "Edit", Target: "a.go"},
				{ToolName: "Bash", IsError: true, ErrorText: `/home/u/repo/a.go:99:1: undefined: Foo`},
				{ToolName: "Edit", Target: "b.go"},
				{ToolName: "Bash", IsError: true, ErrorText: `C:\other\x.go:4: undefined: Foo`},
			},
			wantDetected: true,
			wantSeverity: "medium",
			wantKinds:    []Kind{KindRepeatedError},
		},
		{
			name: "edit rollback mismo archivo",
			events: []ToolEvent{
				{ToolName: "Edit", Target: "internal/store/x.go"},
				{ToolName: "Bash", IsError: false},
				{ToolName: "Write", Target: "internal/store/x.go"},
				{ToolName: "Bash", IsError: false},
				{ToolName: "MultiEdit", Target: "internal/store/x.go"},
			},
			wantDetected: true,
			wantSeverity: "medium",
			wantKinds:    []Kind{KindEditRollback},
		},
		{
			name: "search thrashing consecutivo",
			events: []ToolEvent{
				{ToolName: "Grep", Target: "foo"},
				{ToolName: "Read", Target: "a.go"},
				{ToolName: "Glob", Target: "*.go"},
				{ToolName: "Read", Target: "b.go"},
			},
			wantDetected: true,
			wantSeverity: "medium",
			wantKinds:    []Kind{KindSearchThrashing},
		},
		{
			name: "fallos consecutivos + múltiples señales -> severidad high",
			events: []ToolEvent{
				{ToolName: "Bash", IsError: true, ErrorText: "err1"},
				{ToolName: "Bash", IsError: true, ErrorText: "err2"},
				{ToolName: "Bash", IsError: true, ErrorText: "err3"},
				{ToolName: "Grep", Target: "a"},
				{ToolName: "Grep", Target: "b"},
				{ToolName: "Read", Target: "c"},
				{ToolName: "Read", Target: "d"},
			},
			wantDetected: true,
			wantSeverity: "high",
			wantKinds:    []Kind{KindConsecutiveFailures, KindSearchThrashing},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ep := det.Analyze(tc.events)
			if ep.Detected != tc.wantDetected {
				t.Fatalf("Detected = %v, want %v (ep=%+v)", ep.Detected, tc.wantDetected, ep)
			}
			if !tc.wantDetected {
				return
			}
			if ep.Severity != tc.wantSeverity {
				t.Errorf("Severity = %q, want %q", ep.Severity, tc.wantSeverity)
			}
			gotKinds := map[Kind]bool{}
			for _, s := range ep.Signals {
				gotKinds[s.Kind] = true
			}
			for _, wk := range tc.wantKinds {
				if !gotKinds[wk] {
					t.Errorf("falta señal %q en %+v", wk, ep.Signals)
				}
			}
			if strings.TrimSpace(ep.Summary) == "" {
				t.Error("Summary vacío cuando Detected=true")
			}
		})
	}
}

func TestDetector_ResolvedErrorCycleWithScore(t *testing.T) {
	det := New(DefaultConfig())
	ep := det.Analyze([]ToolEvent{
		{ToolName: "Bash", Target: "go test ./...", IsError: true, ErrorText: "undefined: Foo"},
		{ToolName: "Bash", Target: "go test ./...", IsError: true, ErrorText: "undefined: Foo"},
		{ToolName: "Edit", Target: "internal/foo/foo.go"},
		{ToolName: "Bash", Target: "go test ./...", IsError: false},
	})
	if !ep.Detected {
		t.Fatalf("esperaba episodio detectado en ciclo resuelto 2x error + edit + pass: %+v", ep)
	}
	if !ep.Resolved {
		t.Fatalf("esperaba Resolved=true tras reanudar ejecución limpia: %+v", ep)
	}
	if ep.FrictionScore < 2.0 {
		t.Fatalf("FrictionScore = %.2f, want >= 2.0", ep.FrictionScore)
	}
	if len(ep.Signals) == 0 || ep.Signals[0].Kind != KindRepeatedError {
		t.Fatalf("Signals inesperadas: %+v", ep.Signals)
	}
}
