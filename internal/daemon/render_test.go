package daemon_test

import (
	"testing"
	"unicode/utf8"

	"memwallet/internal/daemon"
)

// TestRenderContextEnvelope verifica que el renderer Go produce el MISMO
// formato que renderEnvelope del shim.mjs: un bloque markdown por item de
// dynamic (header + content), join con \n\n, items con content vacío
// salteados, timestamp RFC3339 cuando existe. Movido desde
// cmd/memwallet/cli_test.go junto con la función (ADR-0017, fuente única).
func TestRenderContextEnvelope(t *testing.T) {
	t.Run("un item: header + content", func(t *testing.T) {
		env := daemon.ContextEnvelope{
			Dynamic: []daemon.EnvelopeItem{{
				ID:      42,
				Content: "nota redactada",
				// CreatedAt zero → sin timestamp en el header (mismo
				// comportamiento que el shim con when == "").
			}},
		}
		want := "## Memwallet — contexto de la sesión anterior (memoria #42)\n\nnota redactada"
		if got := daemon.RenderContextEnvelope(env); got != want {
			t.Errorf("render =\n%s\nwant\n%s", got, want)
		}
	})

	t.Run("varios items separados por blank line", func(t *testing.T) {
		env := daemon.ContextEnvelope{
			Dynamic: []daemon.EnvelopeItem{
				{ID: 1, Content: "uno"},
				{ID: 2, Content: "dos"},
			},
		}
		want := "## Memwallet — contexto de la sesión anterior (memoria #1)\n\nuno\n\n" +
			"## Memwallet — contexto de la sesión anterior (memoria #2)\n\ndos"
		if got := daemon.RenderContextEnvelope(env); got != want {
			t.Errorf("render =\n%s\nwant\n%s", got, want)
		}
	})

	t.Run("items con content vacío se saltean", func(t *testing.T) {
		env := daemon.ContextEnvelope{
			Dynamic: []daemon.EnvelopeItem{
				{ID: 1, Content: ""},
				{ID: 2, Content: "x"},
			},
		}
		want := "## Memwallet — contexto de la sesión anterior (memoria #2)\n\nx"
		if got := daemon.RenderContextEnvelope(env); got != want {
			t.Errorf("render =\n%s\nwant\n%s", got, want)
		}
	})

	t.Run("envelope vacío → cadena vacía", func(t *testing.T) {
		if got := daemon.RenderContextEnvelope(daemon.ContextEnvelope{}); got != "" {
			t.Errorf("render = %q, want cadena vacía", got)
		}
	})
}

// TestRenderMemoryListTruncaPorRuneNoPorByte cubre el hallazgo de
// /code-review: "sesión" tiene una "ó" de 2 bytes en UTF-8 (s-e-s-i-ó-n = 6
// runes, 7 bytes). Truncar por índice de BYTE en 5 cortaría la "ó" a la
// mitad y produciría UTF-8 inválido; truncar por RUNE en 5 preserva el
// carácter completo ("sesió").
func TestRenderMemoryListTruncaPorRuneNoPorByte(t *testing.T) {
	list := daemon.ListMemoriesResponse{
		Total: 1,
		Memories: []daemon.MemoryView{{
			ID: 1, Type: "fact", Scope: "project", Source: "manual",
			Content: "sesión de prueba",
		}},
	}
	got := daemon.RenderMemoryList(list, 5)
	if !utf8.ValidString(got) {
		t.Fatalf("render produjo UTF-8 inválido: %q", got)
	}
	want := "1 memoria(s)\n#1 fact/project (manual) 0001-01-01T00:00:00Z\n  sesió…\n"
	if got != want {
		t.Errorf("render =\n%q\nwant\n%q", got, want)
	}
}
