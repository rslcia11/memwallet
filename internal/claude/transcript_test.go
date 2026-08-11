package claude

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// transcript_test.go — fixtures INLINE (design: sin archivos en testdata):
// cada escenario de REQ-14.1 construye sus líneas JSONL con helpers y las
// escribe a un directorio temporal.

// assistantLine construye una línea JSONL de turno assistant con usage.
// keys son pares opcionales [requestId, message.id].
func assistantLine(model string, input, cacheRead, cacheCreation, output int, keys ...string) string {
	reqID, msgID := "", ""
	if len(keys) > 0 {
		reqID = keys[0]
	}
	if len(keys) > 1 {
		msgID = keys[1]
	}
	return fmt.Sprintf(
		`{"type":"assistant","requestId":%q,"message":{"id":%q,"model":%q,"usage":{"input_tokens":%d,"cache_read_input_tokens":%d,"cache_creation_input_tokens":%d,"output_tokens":%d}}}`,
		reqID, msgID, model, input, cacheRead, cacheCreation, output)
}

// assistantLineTS es como assistantLine pero con timestamp RFC3339Nano
// (G1, T-5: los turnos de backfill llevan su día real).
func assistantLineTS(model, ts string, input, cacheRead, cacheCreation, output int, keys ...string) string {
	reqID, msgID := "", ""
	if len(keys) > 0 {
		reqID = keys[0]
	}
	if len(keys) > 1 {
		msgID = keys[1]
	}
	return fmt.Sprintf(
		`{"type":"assistant","requestId":%q,"timestamp":%q,"message":{"id":%q,"model":%q,"usage":{"input_tokens":%d,"cache_read_input_tokens":%d,"cache_creation_input_tokens":%d,"output_tokens":%d}}}`,
		reqID, ts, msgID, model, input, cacheRead, cacheCreation, output)
}

// writeTranscript escribe las líneas a <tmp>/<name>.jsonl y devuelve el path.
func writeTranscript(t *testing.T, name string, lines []string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	var data []byte
	for _, l := range lines {
		data = append(data, l...)
		data = append(data, '\n')
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("WriteFile(%s) error = %v", path, err)
	}
	return path
}

// writeSubagent escribe un transcript de subagente en <dir>/subagents/agent-N.jsonl.
func writeSubagent(t *testing.T, mainPath string, agentName string, lines []string) {
	t.Helper()
	subDir := filepath.Join(filepath.Dir(mainPath), "subagents")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatalf("MkdirAll(%s) error = %v", subDir, err)
	}
	path := filepath.Join(subDir, agentName)
	var data []byte
	for _, l := range lines {
		data = append(data, l...)
		data = append(data, '\n')
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("WriteFile(%s) error = %v", path, err)
	}
}

// TestParseTranscriptScenarios cubre los escenarios de REQ-14.1.
func TestParseTranscriptScenarios(t *testing.T) {
	t.Run("N turnos assistant con cache se acumulan", func(t *testing.T) {
		path := writeTranscript(t, "session-a.jsonl", []string{
			assistantLine("claude-opus-4-8", 100, 40, 10, 20, "req-1", "msg-1"),
			assistantLine("claude-opus-4-8", 200, 0, 0, 5, "req-2", "msg-2"),
			`{"type":"user","message":{"id":"u1"}}`, // sin usage: no genera turno
			assistantLine("claude-opus-4-8", 50, 5, 0, 3, "req-3", "msg-3"),
		})

		tr, err := ParseTranscript(path)
		if err != nil {
			t.Fatalf("ParseTranscript() error = %v", err)
		}
		if len(tr.Turns) != 3 {
			t.Fatalf("Turns = %d, want 3 (la línea user no genera turno)", len(tr.Turns))
		}
		first := tr.Turns[0]
		if first.RequestID != "req-1" || first.Model != "claude-opus-4-8" {
			t.Errorf("turno[0] = %+v, want req-1/claude-opus-4-8", first)
		}
		if first.InputTokens != 100 || first.CacheReadInputTokens != 40 ||
			first.CacheCreationInputTokens != 10 || first.OutputTokens != 20 {
			t.Errorf("usage[0] = %+v, want 100/40/10/20", first)
		}
		if tr.ModelFreq["claude-opus-4-8"] != 3 {
			t.Errorf("ModelFreq = %v, want 3", tr.ModelFreq)
		}
		if tr.Skipped != 0 {
			t.Errorf("Skipped = %d, want 0", tr.Skipped)
		}
		if tr.SessionID != "session-a" {
			t.Errorf("SessionID = %q, want session-a (nombre del archivo)", tr.SessionID)
		}
	})

	t.Run("línea no-JSON al medio se saltea sin romper el parse", func(t *testing.T) {
		path := writeTranscript(t, "session-b.jsonl", []string{
			assistantLine("claude-opus-4-8", 10, 0, 0, 1, "req-1", "msg-1"),
			"esto no es JSON {{{",
			assistantLine("claude-opus-4-8", 20, 0, 0, 2, "req-2", "msg-2"),
		})

		tr, err := ParseTranscript(path)
		if err != nil {
			t.Fatalf("ParseTranscript() error = %v", err)
		}
		if len(tr.Turns) != 2 {
			t.Errorf("Turns = %d, want 2 (línea corrupta salteada)", len(tr.Turns))
		}
		if tr.Skipped != 1 {
			t.Errorf("Skipped = %d, want 1", tr.Skipped)
		}
	})

	t.Run("<synthetic> descartado", func(t *testing.T) {
		path := writeTranscript(t, "session-c.jsonl", []string{
			assistantLine("claude-opus-4-8", 10, 0, 0, 1, "req-1", "msg-1"),
			assistantLine("<synthetic>", 999, 0, 0, 999, "req-2", "msg-2"),
			assistantLine("claude-opus-4-8", 20, 0, 0, 2, "req-3", "msg-3"),
		})

		tr, err := ParseTranscript(path)
		if err != nil {
			t.Fatalf("ParseTranscript() error = %v", err)
		}
		if len(tr.Turns) != 2 {
			t.Errorf("Turns = %d, want 2 (synthetic no contabiliza)", len(tr.Turns))
		}
		if tr.Skipped != 1 {
			t.Errorf("Skipped = %d, want 1 (synthetic)", tr.Skipped)
		}
		if tr.ModelFreq["<synthetic>"] != 0 {
			t.Errorf("ModelFreq[synthetic] = %d, want 0", tr.ModelFreq["<synthetic>"])
		}
	})

	t.Run("requestIds duplicados se deduplican", func(t *testing.T) {
		path := writeTranscript(t, "session-d.jsonl", []string{
			assistantLine("claude-opus-4-8", 10, 0, 0, 1, "req-1", "msg-1"),
			assistantLine("claude-opus-4-8", 50, 0, 0, 5, "req-1", "msg-1"), // mismo requestId
			assistantLine("claude-opus-4-8", 30, 0, 0, 3, "req-2", "msg-2"),
		})

		tr, err := ParseTranscript(path)
		if err != nil {
			t.Fatalf("ParseTranscript() error = %v", err)
		}
		if len(tr.Turns) != 2 {
			t.Errorf("Turns = %d, want 2 (dedupe por requestId)", len(tr.Turns))
		}
		if tr.Skipped != 1 {
			t.Errorf("Skipped = %d, want 1 (duplicado)", tr.Skipped)
		}
	})

	t.Run("sin requestId deduplica por message.id", func(t *testing.T) {
		path := writeTranscript(t, "session-e.jsonl", []string{
			assistantLine("claude-opus-4-8", 10, 0, 0, 1, "", "msg-1"),
			assistantLine("claude-opus-4-8", 50, 0, 0, 5, "", "msg-1"), // mismo message.id
		})

		tr, err := ParseTranscript(path)
		if err != nil {
			t.Fatalf("ParseTranscript() error = %v", err)
		}
		if len(tr.Turns) != 1 {
			t.Errorf("Turns = %d, want 1 (dedupe por message.id)", len(tr.Turns))
		}
	})

	t.Run("transcript gigante → ErrTranscriptTooLarge sin crash", func(t *testing.T) {
		// Límite chico inyectado: 3 líneas con maxLines=2.
		path := writeTranscript(t, "session-f.jsonl", []string{
			assistantLine("claude-opus-4-8", 1, 0, 0, 1, "req-1", "msg-1"),
			assistantLine("claude-opus-4-8", 1, 0, 0, 1, "req-2", "msg-2"),
			assistantLine("claude-opus-4-8", 1, 0, 0, 1, "req-3", "msg-3"),
		})

		_, err := ParseTranscriptWithLimit(path, 2)
		if !errors.Is(err, ErrTranscriptTooLarge) {
			t.Errorf("error = %v, want ErrTranscriptTooLarge", err)
		}
	})

	t.Run("main + subagentes sumados en la misma sesión", func(t *testing.T) {
		main := writeTranscript(t, "session-g.jsonl", []string{
			assistantLine("claude-opus-4-8", 100, 40, 10, 20, "req-main-1", "msg-main-1"),
		})
		writeSubagent(t, main, "agent-1.jsonl", []string{
			assistantLine("claude-sonnet-4-6", 50, 5, 0, 3, "req-sub-1", "msg-sub-1"),
		})
		writeSubagent(t, main, "agent-2.jsonl", []string{
			assistantLine("claude-sonnet-4-6", 25, 0, 0, 2, "req-sub-2", "msg-sub-2"),
		})

		tr, err := ParseTranscript(main)
		if err != nil {
			t.Fatalf("ParseTranscript() error = %v", err)
		}
		if len(tr.Turns) != 3 {
			t.Fatalf("Turns = %d, want 3 (main + 2 subagentes)", len(tr.Turns))
		}
		// RequestIds disjuntos: no se descartó ninguno.
		if tr.Skipped != 0 {
			t.Errorf("Skipped = %d, want 0", tr.Skipped)
		}
		if tr.ModelFreq["claude-opus-4-8"] != 1 || tr.ModelFreq["claude-sonnet-4-6"] != 2 {
			t.Errorf("ModelFreq = %v, want opus 1 / sonnet 2", tr.ModelFreq)
		}
	})

	t.Run("requestId duplicado entre main y subagente se deduplica", func(t *testing.T) {
		main := writeTranscript(t, "session-h.jsonl", []string{
			assistantLine("claude-opus-4-8", 100, 0, 0, 20, "req-compartido", "msg-a"),
		})
		writeSubagent(t, main, "agent-1.jsonl", []string{
			assistantLine("claude-sonnet-4-6", 50, 0, 0, 3, "req-compartido", "msg-b"),
		})

		tr, err := ParseTranscript(main)
		if err != nil {
			t.Fatalf("ParseTranscript() error = %v", err)
		}
		if len(tr.Turns) != 1 {
			t.Errorf("Turns = %d, want 1 (dedupe global entre archivos)", len(tr.Turns))
		}
	})

	t.Run("archivo inexistente da error", func(t *testing.T) {
		if _, err := ParseTranscript(filepath.Join(t.TempDir(), "no-existe.jsonl")); err == nil {
			t.Error("ParseTranscript(missing) = nil error, want error")
		}
	})
}

// TestTurnTimestamp verifica el timestamp real por turno (G1, T-4): parse
// RFC3339Nano con ms; ausente o inválido → zero (aditivo, retrocompatible).
func TestTurnTimestamp(t *testing.T) {
	tests := []struct {
		name string
		line string
		want time.Time
	}{
		{
			name: "timestamp con milisegundos parseado",
			line: `{"type":"assistant","requestId":"req-1","timestamp":"2026-08-05T21:00:00.123456789Z","message":{"id":"msg-1","model":"m","usage":{"input_tokens":1,"output_tokens":1}}}`,
			want: time.Date(2026, 8, 5, 21, 0, 0, 123456789, time.UTC),
		},
		{
			name: "sin timestamp → zero",
			line: `{"type":"assistant","requestId":"req-2","message":{"id":"msg-2","model":"m","usage":{"input_tokens":1,"output_tokens":1}}}`,
			want: time.Time{},
		},
		{
			name: "timestamp inválido → zero",
			line: `{"type":"assistant","requestId":"req-3","timestamp":"ayer","message":{"id":"msg-3","model":"m","usage":{"input_tokens":1,"output_tokens":1}}}`,
			want: time.Time{},
		},
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := writeTranscript(t, fmt.Sprintf("ts-%d.jsonl", i), []string{tt.line})
			tr, err := ParseTranscript(path)
			if err != nil {
				t.Fatalf("ParseTranscript() error = %v", err)
			}
			if len(tr.Turns) != 1 {
				t.Fatalf("Turns = %d, want 1", len(tr.Turns))
			}
			if !tr.Turns[0].Timestamp.Equal(tt.want) {
				t.Errorf("Timestamp = %v, want %v", tr.Turns[0].Timestamp, tt.want)
			}
		})
	}
}

// TestTranscriptCwd verifica que el parser captura el cwd de la línea
// `subtype:"init"` (T-4, D9): la raíz del proyecto para el filtro --project.
func TestTranscriptCwd(t *testing.T) {
	path := writeTranscript(t, "session-init.jsonl", []string{
		`{"type":"system","subtype":"init","cwd":"C:\\repo\\personal","timestamp":"2026-08-05T20:59:00Z"}`,
		assistantLine("claude-opus-4-8", 100, 40, 10, 20, "req-1", "msg-1"),
	})
	tr, err := ParseTranscript(path)
	if err != nil {
		t.Fatalf("ParseTranscript() error = %v", err)
	}
	if tr.Cwd != `C:\repo\personal` {
		t.Errorf("Cwd = %q, want %q", tr.Cwd, `C:\repo\personal`)
	}
}

// TestDominantModel verifica el modelo más frecuente no-synthetic (D2).
func TestDominantModel(t *testing.T) {
	tests := []struct {
		name string
		tr   Transcript
		want string
	}{
		{"sin turnos", Transcript{ModelFreq: map[string]int{}}, ""},
		{"mayoría clara", Transcript{ModelFreq: map[string]int{"a": 3, "b": 1}}, "a"},
		{"synthetic ignorado aunque sea mayoría", Transcript{ModelFreq: map[string]int{"a": 1, "<synthetic>": 5}}, "a"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.tr.DominantModel(); got != tt.want {
				t.Errorf("DominantModel() = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestDominantModelTie: con empate el resultado es no determinístico (el
// primer máximo en la iteración del map), pero NUNCA <synthetic>.
func TestDominantModelTie(t *testing.T) {
	tr := Transcript{ModelFreq: map[string]int{"a": 1, "b": 1, "<synthetic>": 2}}
	got := tr.DominantModel()
	if got != "a" && got != "b" {
		t.Errorf("DominantModel() = %q, want a o b (empate real)", got)
	}
}
