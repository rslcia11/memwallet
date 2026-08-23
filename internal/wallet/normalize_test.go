package wallet

import (
	"math"
	"testing"
	"time"
)

// --- T-9: normalización por provider (gotcha del addendum Q2) --------------

func TestNormalizerAnthropic(t *testing.T) {
	// GOTCHA: para Anthropic, input_tokens es SOLO el remanente no cacheado;
	// el total = input_tokens + cache_read_input_tokens +
	// cache_creation_input_tokens.
	tests := []struct {
		name string
		pu   ProviderUsage
		want Usage
	}{
		{
			name: "suma los tres campos de entrada",
			pu:   ProviderUsage{InputTokens: 1000, CacheReadInputTokens: 8000, CacheCreationInputTokens: 1000, OutputTokens: 200},
			// Cached = SOLO reads (8000); CacheWrite = writes (1000);
			// Input = total inclusive (remanente + reads + writes).
			want: Usage{Input: 10000, Output: 200, Cached: 8000, CacheWrite: 1000},
		},
		{
			name: "cache creation va a CacheWrite, Cached queda solo reads",
			pu:   ProviderUsage{InputTokens: 100, CacheCreationInputTokens: 300, OutputTokens: 10},
			want: Usage{Input: 400, Output: 10, Cached: 0, CacheWrite: 300},
		},
		{
			name: "sin cacheado",
			pu:   ProviderUsage{InputTokens: 500, OutputTokens: 50},
			want: Usage{Input: 500, Output: 50, Cached: 0},
		},
		{
			name: "todo cacheado (reads)",
			pu:   ProviderUsage{CacheReadInputTokens: 7000, OutputTokens: 30},
			want: Usage{Input: 7000, Output: 30, Cached: 7000},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			n, ok := NormalizerFor("anthropic")
			if !ok {
				t.Fatal("NormalizerFor(anthropic) = false, want true")
			}
			got, err := n.Normalize(tt.pu)
			if err != nil {
				t.Fatalf("Normalize() error = %v", err)
			}
			if got != tt.want {
				t.Errorf("Normalize() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestNormalizerOpenAI(t *testing.T) {
	// OpenAI/Moonshot/DeepSeek/z.ai: prompt_tokens ES el total; cached es un
	// subconjunto (prompt_tokens_details.cached_tokens).
	tests := []struct {
		name string
		pu   ProviderUsage
		want Usage
	}{
		{
			name: "prompt_tokens total con subset cacheado",
			pu:   ProviderUsage{PromptTokens: 10000, CachedTokens: 9000, OutputTokens: 200},
			want: Usage{Input: 10000, Output: 200, Cached: 9000},
		},
		{
			name: "sin cacheado",
			pu:   ProviderUsage{PromptTokens: 500, OutputTokens: 50},
			want: Usage{Input: 500, Output: 50, Cached: 0},
		},
		{
			name: "cache creation ignorada (openai sin tarifa/uso de cache write)",
			pu:   ProviderUsage{PromptTokens: 10000, CachedTokens: 9000, CacheCreationInputTokens: 500, OutputTokens: 200},
			want: Usage{Input: 10000, Output: 200, Cached: 9000, CacheWrite: 0},
		},
		{
			name: "cached>prompt inconsistente: se recorta (clamp, sin crash)",
			pu:   ProviderUsage{PromptTokens: 1000, CachedTokens: 1500},
			want: Usage{Input: 1000, Output: 0, Cached: 1000},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			n, ok := NormalizerFor("openai")
			if !ok {
				t.Fatal("NormalizerFor(openai) = false, want true")
			}
			got, err := n.Normalize(tt.pu)
			if err != nil {
				t.Fatalf("Normalize() error = %v", err)
			}
			if got != tt.want {
				t.Errorf("Normalize() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestNormalizerErrors(t *testing.T) {
	anthropic, _ := NormalizerFor("anthropic")
	openai, _ := NormalizerFor("openai")

	tests := []struct {
		name string
		n    UsageNormalizer
		pu   ProviderUsage
	}{
		{"anthropic input negativo", anthropic, ProviderUsage{InputTokens: -1}},
		{"anthropic cache_read negativo", anthropic, ProviderUsage{CacheReadInputTokens: -5}},
		{"openai prompt negativo", openai, ProviderUsage{PromptTokens: -1}},
		{"openai output negativo", openai, ProviderUsage{OutputTokens: -10}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := tt.n.Normalize(tt.pu); err == nil {
				t.Error("Normalize() = nil error, want error")
			}
		})
	}
}

func TestNormalizerFor(t *testing.T) {
	tests := []struct {
		provider string
		wantOK   bool
	}{
		{"anthropic", true},
		{"openai", true},
		{"moonshot", true},
		{"deepseek", true},
		{"zai", true},
		{"ANTHROPIC", true}, // case-insensitive
		{"foo", false},
		{"", false},
	}
	for _, tt := range tests {
		if _, ok := NormalizerFor(tt.provider); ok != tt.wantOK {
			t.Errorf("NormalizerFor(%q) ok = %v, want %v", tt.provider, ok, tt.wantOK)
		}
	}
}

// TestPriceProvider integra Normalizer + Pricer: el adapter de proveedor
// normaliza el uso crudo y el Pricer calcula (conexión T-9 → T-8).
func TestPriceProvider(t *testing.T) {
	defP, err := LoadDefaultPricing()
	if err != nil {
		t.Fatalf("LoadDefaultPricing() error = %v", err)
	}
	p := NewPricer(defP)

	tests := []struct {
		name         string
		modelID      string
		pu           ProviderUsage
		wantUSD      float64
		wantCacheHit bool
		wantErr      bool
	}{
		{
			// kimi-k3 (moonshot, OpenAI-style): prompt_tokens total.
			// uncached 0.1M*3 + cached 0.9M*0.30 + output 0.1M*15 = 2.07
			name:         "moonshot openai-style vía PriceProvider",
			modelID:      "kimi-k3",
			pu:           ProviderUsage{PromptTokens: 1_000_000, CachedTokens: 900_000, OutputTokens: 100_000},
			wantUSD:      2.07,
			wantCacheHit: true,
		},
		{
			// claude-opus-5 (anthropic): input_tokens es solo el remanente.
			// total 10k, cached 9k, output 500 → 1000/1e6*5 + 9000/1e6*0.5
			// + 500/1e6*25 = 0.005 + 0.0045 + 0.0125 = 0.022
			name:         "anthropic suma remanente + cacheado (gotcha Q2)",
			modelID:      "claude-opus-5",
			pu:           ProviderUsage{InputTokens: 1000, CacheReadInputTokens: 9000, OutputTokens: 500},
			wantUSD:      0.022,
			wantCacheHit: true,
		},
		{
			name:    "provider sin normalizador registrado",
			modelID: "no-existe",
			pu:      ProviderUsage{PromptTokens: 100},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := p.PriceProvider(tt.modelID, tt.pu)
			if (err != nil) != tt.wantErr {
				t.Fatalf("PriceProvider() error = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantErr {
				return
			}
			if math.Abs(got.USD-tt.wantUSD) > 1e-9 {
				t.Errorf("PriceProvider().USD = %v, want %v", got.USD, tt.wantUSD)
			}
			if got.CacheHit != tt.wantCacheHit {
				t.Errorf("PriceProvider().CacheHit = %v, want %v", got.CacheHit, tt.wantCacheHit)
			}
		})
	}
}

// TestPriceProviderAnthropicSinCache verifica que un modelo Anthropic sin
// tokens cacheados no subfactura (gotcha Q2: sin normalizar, 10k de entrada
// se cobrarían como 1k).
func TestPriceProviderAnthropicSinCache(t *testing.T) {
	defP, err := LoadDefaultPricing()
	if err != nil {
		t.Fatalf("LoadDefaultPricing() error = %v", err)
	}
	p := NewPricer(defP)

	got, err := p.PriceProvider("claude-opus-5", ProviderUsage{
		InputTokens: 10_000, OutputTokens: 0,
	})
	if err != nil {
		t.Fatalf("PriceProvider() error = %v", err)
	}
	// 10000/1e6*5 = 0.05. Si se subfacturara (solo input_tokens como input)
	// daría lo mismo aquí porque no hay cacheado... el gotcha se manifiesta
	// cuando HAY cacheado: verificar la suma total de entrada.
	if got.USD != 0.05 {
		t.Errorf("PriceProvider().USD = %v, want 0.05", got.USD)
	}

	// Con cacheado: 10k totales (1k fresh + 9k cache) → 0.005 + 0.0045.
	got2, err := p.PriceProvider("claude-opus-5", ProviderUsage{
		InputTokens: 1_000, CacheReadInputTokens: 9_000,
	})
	if err != nil {
		t.Fatalf("PriceProvider() error = %v", err)
	}
	if math.Abs(got2.USD-0.0095) > 1e-12 {
		t.Errorf("PriceProvider().USD = %v, want 0.0095 (normalizado)", got2.USD)
	}
}

// TestPricerModelWithoutDate verifica ActiveAt con ventana nil (siempre
// vigente) — sanidad del default con el reloj actual.
func TestPricerModelWithoutDate(t *testing.T) {
	defP, err := LoadDefaultPricing()
	if err != nil {
		t.Fatalf("LoadDefaultPricing() error = %v", err)
	}
	p := NewPricer(defP) // time.Now() real
	got, err := p.Price("kimi-k3", Usage{Input: 1_000_000})
	if err != nil {
		t.Fatalf("Price(kimi-k3) error = %v", err)
	}
	if got.USD != 3.00 {
		t.Errorf("Price(kimi-k3).USD = %v, want 3.00", got.USD)
	}
	if got.CacheHit {
		t.Error("Price(kimi-k3).CacheHit = true, want false")
	}
	_ = time.Now
}
