// Package redact redacta secretos con reglas estilo gitleaks y
// placeholders {{TIPO}} (RF-13, RNF-10, §7.2 del maestro).
//
// ADR-0006: reglas embebidas (orden específica → genérica), primer match
// por posición gana, avance desde el final del match (sin solapes),
// min-length 8 por regla, tope de reemplazos por texto (anti false
// positives). Redact nunca falla en runtime: regex precompiladas; el
// error de la firma queda para la forma del contrato.
package redact

import (
	"regexp"
	"strings"
)

// Redaction es el resultado de Redact: el texto con los secretos
// reemplazados por placeholders y la cantidad de reemplazos (hits).
type Redaction struct {
	Text string
	Hits int
}

// maxHitsPorTexto es el tope de reemplazos por llamada: un texto con más
// coincidencias queda parcialmente redactado (comportamiento documentado,
// anti false positives en textos patológicos).
const maxHitsPorTexto = 1000

// rule es una regla de redacción. El orden en `rules` es la prioridad:
// específica → genérica; en empate de posición gana la que aparece
// primero (design §6).
type rule struct {
	name        string
	re          *regexp.Regexp
	placeholder string // estático; si dynamicPH es true se calcula de la captura
	dynamicPH   bool
	minLen      int
}

// rules: 11 reglas del design §6 (tabla v0.1). Orden específico → genérico.
var rules = []rule{
	{
		name:        "private-key",
		re:          regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?-----END [A-Z ]*PRIVATE KEY-----`),
		placeholder: "{{PRIVATE_KEY}}",
		minLen:      8,
	},
	{
		name:        "anthropic-key",
		re:          regexp.MustCompile(`sk-ant-[A-Za-z0-9\-_]{20,}`),
		placeholder: "{{ANTHROPIC_KEY}}",
		minLen:      8,
	},
	{
		name:        "openai-proj-key",
		re:          regexp.MustCompile(`sk-proj-[A-Za-z0-9\-_]{20,}`),
		placeholder: "{{OPENAI_KEY}}",
		minLen:      8,
	},
	{
		name:        "openai-generic-key",
		re:          regexp.MustCompile(`sk-[A-Za-z0-9\-_]{24,}`),
		placeholder: "{{OPENAI_KEY}}",
		minLen:      8,
	},
	{
		name:        "github-token",
		re:          regexp.MustCompile(`(ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{36,}`),
		placeholder: "{{GITHUB_TOKEN}}",
		minLen:      8,
	},
	{
		name:        "aws-access-key-id",
		re:          regexp.MustCompile(`AKIA[0-9A-Z]{16}`),
		placeholder: "{{AWS_ACCESS_KEY_ID}}",
		minLen:      8,
	},
	{
		name:        "aws-secret-access-key",
		re:          regexp.MustCompile(`(?i)aws_secret_access_key\s*=\s*\S+`),
		placeholder: "{{AWS_SECRET_ACCESS_KEY}}",
		minLen:      8,
	},
	{
		name:        "slack-token",
		re:          regexp.MustCompile(`xox[baprs]-[A-Za-z0-9\-]{10,}`),
		placeholder: "{{SLACK_TOKEN}}",
		minLen:      8,
	},
	{
		name:        "google-api-key",
		re:          regexp.MustCompile(`AIza[0-9A-Za-z_\-]{35}`),
		placeholder: "{{GOOGLE_API_KEY}}",
		minLen:      8,
	},
	{
		name:        "db-uri",
		re:          regexp.MustCompile(`(?i)(postgres|mysql|mongodb)(\+srv)?://[^\s"'<>]{3,}`),
		placeholder: "{{DB_URI}}",
		minLen:      8,
	},
	{
		// Regla 11: key=valor genérico. El charset del valor incluye
		// ":" "/" "@" "?" "#" "&" "=" "+" "%" "!" "~" para consumir
		// URIs/URLs completas como valor — evita fugas tipo
		// "db_password: postgres://user:pass@host" (la regla db-uri no
		// matchea primero porque la key empieza antes).
		// "jwt" está en las claves (tokens JWT).
		name:        "generic-key-value",
		re:          regexp.MustCompile(`(?i)(api[_-]?key|apikey|secret|password|passwd|token|jwt)\s*[=:]\s*["']?[A-Za-z0-9_\-.:/@?#&=+%!~]{8,}`),
		placeholder: "{{UPPER(clave)}}",
		dynamicPH:   true,
		minLen:      8,
	},
}

// match es un match encontrado por findMatch, con offsets relativos al
// slice analizado.
type match struct {
	loc  []int  // [start, end) del match completo
	key  string // grupo 1 (reglas dinámicas: nombre de la clave)
	rule rule
}

// Redact reemplaza los secretos de input por placeholders (RF-13,
// RNF-10). Nunca falla en runtime.
func Redact(input string) (Redaction, error) {
	text := input
	hits := 0
	pos := 0
	for pos < len(text) && hits < maxHitsPorTexto {
		m, ok := findMatch(text[pos:])
		if !ok {
			break
		}
		ph := m.rule.placeholder
		if m.rule.dynamicPH {
			ph = "{{" + strings.ToUpper(m.key) + "}}"
		}
		// Reemplazo y avance desde el final del match (sin solapes).
		text = text[:pos+m.loc[0]] + ph + text[pos+m.loc[1]:]
		hits++
		pos += m.loc[0] + len(ph)
	}
	return Redaction{Text: text, Hits: hits}, nil
}

// findMatch busca el primer match válido en s: el de posición más
// temprana; en empate de posición, la regla más específica (primera de
// la tabla). Matches más cortos que minLen se descartan.
func findMatch(s string) (match, bool) {
	var best match
	found := false
	for _, r := range rules {
		idx := r.re.FindStringSubmatchIndex(s)
		if idx == nil {
			continue
		}
		start, end := idx[0], idx[1]
		if end-start < r.minLen {
			continue
		}
		if !found || start < best.loc[0] {
			best = match{
				loc:  []int{start, end},
				rule: r,
			}
			if r.dynamicPH && len(idx) >= 4 {
				best.key = s[idx[2]:idx[3]]
			}
			found = true
		}
	}
	return best, found
}
