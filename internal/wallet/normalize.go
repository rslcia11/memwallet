package wallet

import (
	"errors"
	"fmt"
	"strings"
)

// ProviderUsage es el uso CRUDO reportado por un provider. La semántica
// de "input tokens" difiere por proveedor (GOTCHA del addendum Q2) y la
// normalización vive en el ADAPTER de proveedor, no en el config loader:
//
//   - Anthropic: InputTokens es SOLO el remanente NO cacheado; el total
//     es InputTokens + CacheReadInputTokens + CacheCreationInputTokens.
//     Si no normalizás, subfacturás MUCHO.
//   - OpenAI/Moonshot/DeepSeek/z.ai: PromptTokens ES el total; CachedTokens
//     es un subconjunto (prompt_tokens_details.cached_tokens).
type ProviderUsage struct {
	InputTokens              int // Anthropic: remanente no cacheado
	OutputTokens             int
	CacheReadInputTokens     int // Anthropic: leídos de caché
	CacheCreationInputTokens int // Anthropic: escritos a caché
	PromptTokens             int // OpenAI-style: total de entrada
	CachedTokens             int // OpenAI-style: subset dentro de PromptTokens
}

// UsageNormalizer es la seam de normalización por provider (T-9).
type UsageNormalizer interface {
	// Normalize convierte el uso crudo del provider a Usage normalizado
	// (lo que el Pricer entiende).
	Normalize(pu ProviderUsage) (Usage, error)
}

// anthropicNormalizer implementa la semántica Anthropic (gotcha Q2).
type anthropicNormalizer struct{}

func (anthropicNormalizer) Normalize(pu ProviderUsage) (Usage, error) {
	if pu.InputTokens < 0 || pu.OutputTokens < 0 ||
		pu.CacheReadInputTokens < 0 || pu.CacheCreationInputTokens < 0 {
		return Usage{}, errors.New("wallet: ProviderUsage anthropic con tokens negativos")
	}
	total := pu.InputTokens + pu.CacheReadInputTokens + pu.CacheCreationInputTokens
	return Usage{
		Input:      total,
		Output:     pu.OutputTokens,
		Cached:     pu.CacheReadInputTokens,
		CacheWrite: pu.CacheCreationInputTokens,
	}, nil
}

// openaiNormalizer implementa la semántica OpenAI/Moonshot/DeepSeek/z.ai:
// prompt_tokens ES el total; cached es un subconjunto.
type openaiNormalizer struct{}

func (openaiNormalizer) Normalize(pu ProviderUsage) (Usage, error) {
	if pu.PromptTokens < 0 || pu.OutputTokens < 0 || pu.CachedTokens < 0 {
		return Usage{}, errors.New("wallet: ProviderUsage openai con tokens negativos")
	}
	cached := pu.CachedTokens
	if cached > pu.PromptTokens {
		// Dato inconsistente del provider: se recorta (sin crash, mismo
		// criterio que el edge cached>input del Pricer).
		cached = pu.PromptTokens
	}
	return Usage{
		Input:      pu.PromptTokens,
		Output:     pu.OutputTokens,
		Cached:     cached,
		CacheWrite: 0, // OpenAI-compatible: sin tarifa/uso de cache write
	}, nil
}

// NormalizerFor registra el normalizador por provider (registro en el
// package, tabla read-only — no es un singleton de estado).
func NormalizerFor(provider string) (UsageNormalizer, bool) {
	switch strings.ToLower(provider) {
	case "anthropic":
		return anthropicNormalizer{}, true
	case "openai", "moonshot", "deepseek", "zai":
		return openaiNormalizer{}, true
	}
	return nil, false
}

// String formatea ProviderUsage para logs (debug).
func (pu ProviderUsage) String() string {
	return fmt.Sprintf("ProviderUsage{input=%d cache_read=%d cache_creation=%d prompt=%d cached=%d output=%d}",
		pu.InputTokens, pu.CacheReadInputTokens, pu.CacheCreationInputTokens,
		pu.PromptTokens, pu.CachedTokens, pu.OutputTokens)
}
