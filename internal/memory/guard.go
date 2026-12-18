package memory

import (
	"regexp"
	"strings"
)

// TagInjectionSuspect marca memorias cuyo contenido activó el detector de
// patrones de prompt injection / delimiter breakout (OWASP LLM01, REQ-SEC1).
const TagInjectionSuspect = "injection_suspect"

// GuardResult resume la inspección anti-poisoning de una memoria.
type GuardResult struct {
	Suspect bool
	Reasons []string
}

type guardRule struct {
	reason string
	re     *regexp.Regexp
}

var guardRules = []guardRule{
	{
		reason: "override_instructions",
		re:     regexp.MustCompile(`(?i)\b(ignore|disregard|forget)\s+(all\s+|any\s+)?(previous|prior|above|earlier)\s+(instructions?|prompts?|rules?)\b`),
	},
	{
		reason: "role_hijack",
		re:     regexp.MustCompile(`(?i)\b(you\s+are\s+now|act\s+as\s+system|new\s+system\s+prompt)\b`),
	},
	{
		reason: "delimiter_breakout",
		re:     regexp.MustCompile(`(?i)(<\|im_(start|end)\|>|</?(memwallet_context|stable_context|dynamic_context|memory|system|instructions)\b)`),
	},
	{
		reason: "system_prefix",
		re:     regexp.MustCompile(`(?im)^\s*(system|developer)\s*:\s*\S+`),
	},
}

var breakoutTagRe = regexp.MustCompile(`(?i)</?(memwallet_context|stable_context|dynamic_context|memory|system|instructions)\b([^>]*)>`)

// InspectContent analiza content buscando patrones de prompt injection o
// breakout de delimitadores XML (OWASP LLM01). Nunca falla (fail-soft R4).
func InspectContent(content string) GuardResult {
	var reasons []string
	for _, r := range guardRules {
		if r.re.MatchString(content) {
			reasons = append(reasons, r.reason)
		}
	}
	return GuardResult{
		Suspect: len(reasons) > 0,
		Reasons: reasons,
	}
}

// EscapeXMLContent neutraliza etiquetas de cierre o control
// (</memwallet_context>, </memory>, <system>, etc.) para impedir delimiter
// breakout dentro del framing XML declarativo (REQ-SEC1).
func EscapeXMLContent(s string) string {
	escaped := breakoutTagRe.ReplaceAllStringFunc(s, func(match string) string {
		r := strings.ReplaceAll(match, "<", "&lt;")
		return strings.ReplaceAll(r, ">", "&gt;")
	})
	return strings.ReplaceAll(escaped, "</", "&lt;/")
}

// HasTag indica si tags contiene want (case-sensitive).
func HasTag(tags []string, want string) bool {
	for _, t := range tags {
		if t == want {
			return true
		}
	}
	return false
}

// AppendUniqueTag agrega tag a tags solo si no estaba presente.
func AppendUniqueTag(tags []string, tag string) []string {
	if HasTag(tags, tag) {
		return tags
	}
	out := make([]string, len(tags), len(tags)+1)
	copy(out, tags)
	return append(out, tag)
}
