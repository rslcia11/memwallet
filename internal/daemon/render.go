package daemon

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// RenderContextEnvelope es el ESPEJO Go de renderEnvelope del shim.mjs
// (Q3/ADR-0007): produce el texto EXACTO que el shim inyecta en la sesión
// de opencode. Cualquier cambio acá debe reflejarse en shim.mjs (los tests
// estructurales detectan deriva). Fuente única (ADR-0017): antes vivía sin
// exportar en cmd/memwallet/cli.go; se movió acá porque internal/mcpserver
// (tool "context") también la necesita — mover el código, no duplicarlo.
func RenderContextEnvelope(env ContextEnvelope) string {
	var blocks []string
	for _, item := range env.Dynamic {
		if item.Content == "" {
			continue
		}
		header := fmt.Sprintf("## Memwallet — contexto de la sesión anterior (memoria #%d", item.ID)
		if !item.CreatedAt.IsZero() {
			header += ", " + item.CreatedAt.Format(time.RFC3339)
		}
		header += ")\n\n" + item.Content
		blocks = append(blocks, header)
	}
	return strings.Join(blocks, "\n\n")
}

// RenderStats formatea un StatsResponse como texto plano (RF-11) — misma
// fuente para `memwallet stats` (CLI) y el tool MCP "stats" (ADR-0017),
// mismo criterio que RenderContextEnvelope: mover el código, no duplicarlo
// (encontrado por /simplify: las dos copias ya habían divergido un espacio
// de padding entre sí a los 10 minutos de existir).
func RenderStats(st StatsResponse) string {
	var b strings.Builder
	fmt.Fprintf(&b, "requests:      %d\n", st.Totals.Requests)
	fmt.Fprintf(&b, "input_tokens:  %d\n", st.Totals.InputTokens)
	fmt.Fprintf(&b, "output_tokens: %d\n", st.Totals.OutputTokens)
	fmt.Fprintf(&b, "cached_tokens: %d\n", st.Totals.CachedTokens)
	fmt.Fprintf(&b, "cost_usd:      %.6f\n", st.Totals.CostUSD)
	fmt.Fprintf(&b, "cache_hit_rate: %.1f%%\n", st.CacheHitRate*100)
	if len(st.BySession) > 0 {
		fmt.Fprint(&b, "\npor sesión:\n")
		for _, s := range st.BySession {
			fmt.Fprintf(&b, "  #%d %s: $%.6f (%d requests)\n", s.SessionID, s.Model, s.CostUSD, s.Requests)
		}
	}
	if len(st.ByProject) > 0 {
		fmt.Fprint(&b, "\npor proyecto:\n")
		for _, p := range st.ByProject {
			fmt.Fprintf(&b, "  %s: $%.6f\n", p.Name, p.CostUSD)
		}
	}
	return b.String()
}

// ParseStatsRange parsea los filtros from/to de RF-11 (RFC3339, ambos
// opcionales) y valida from <= to — misma fuente para el flag parsing del
// CLI y el tool MCP "stats" (ADR-0017). Cadena vacía → nil sin error. Sin
// nombres en los valores de retorno a propósito (hallazgo de /code-review):
// las 4 rutas de salida ya asignan los 3 valores explícitamente, así que
// nombrarlos no ahorraba nada y solo invitaba a un `return` desnudo futuro
// que devolvería nil,nil,nil en silencio.
func ParseStatsRange(fromRaw, toRaw string) (*time.Time, *time.Time, error) {
	var from, to *time.Time
	if fromRaw != "" {
		t, err := time.Parse(time.RFC3339, fromRaw)
		if err != nil {
			return nil, nil, fmt.Errorf("from inválido (RFC3339): %w", err)
		}
		from = &t
	}
	if toRaw != "" {
		t, err := time.Parse(time.RFC3339, toRaw)
		if err != nil {
			return nil, nil, fmt.Errorf("to inválido (RFC3339): %w", err)
		}
		to = &t
	}
	if from != nil && to != nil && from.After(*to) {
		return nil, nil, errors.New("from no puede ser posterior a to")
	}
	return from, to, nil
}

// truncateRunes recorta s a un máximo de maxRunes runes sin partir caracteres
// UTF-8 multi-byte y sin asignar []rune(s). Si s supera el límite, agrega
// suffix; si maxRunes <= 0 o len(s) <= maxRunes en bytes, devuelve s directo.
func truncateRunes(s string, maxRunes int, suffix string) string {
	if maxRunes <= 0 || len(s) <= maxRunes {
		return s
	}
	count := 0
	for idx := range s {
		if count == maxRunes {
			return s[:idx] + suffix
		}
		count++
	}
	return s
}

// RenderMemoryList formatea un ListMemoriesResponse como texto plano
// (RF-12) — misma fuente para `memwallet memory list` (CLI) y el tool MCP
// "memory_list" (ADR-0017). truncateAt es el límite de caracteres por nota
// antes del "…": cada caller elige el suyo a propósito (120 para terminal,
// donde escanear rápido importa más que el detalle; 200 para el tool MCP,
// donde el agente decide relevancia y se beneficia de más contexto) — la
// FUNCIÓN es única, el valor de truncado no tiene por qué serlo.
func RenderMemoryList(list ListMemoriesResponse, truncateAt int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%d memoria(s)\n", list.Total)
	for _, m := range list.Memories {
		// Truncar por rune, no por byte (hallazgo de /code-review): las
		// notas de este proyecto están llenas de tildes/ñ (UTF-8
		// multi-byte); cortar por índice de byte puede partir un
		// carácter a la mitad y emitir UTF-8 inválido.
		content := truncateRunes(m.Content, truncateAt, "…")
		fmt.Fprintf(&b, "#%d %s/%s (%s) %s\n  %s\n", m.ID, m.Type, m.Scope, m.Source,
			m.CreatedAt.Format(time.RFC3339), content)
	}
	return b.String()
}
