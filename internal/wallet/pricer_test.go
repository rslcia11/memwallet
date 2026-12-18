package wallet

import (
	"errors"
	"math"
	"testing"
	"time"
)

// --- T-8: cálculo de costo (ES-10) ------------------------------------------

func TestPricerPrice(t *testing.T) {
	p := NewPricer(parseTestPricing(t, fakePricingYAML))

	tests := []struct {
		name         string
		usage        Usage
		wantUSD      float64
		wantCacheHit bool
		wantErr      bool
	}{
		{
			name:         "cache miss (ES-10): costo full input + output",
			usage:        Usage{Input: 1_000_000, Output: 100_000, Cached: 0},
			wantUSD:      2.00 + 0.50, // 1.0*2.00 + 0.1*5.00
			wantCacheHit: false,
		},
		{
			name:         "cache hit (ES-10): remanente a input, cacheado a cache_read",
			usage:        Usage{Input: 1_000_000, Output: 100_000, Cached: 250_000},
			wantUSD:      1.50 + 0.125 + 0.50, // 0.75*2 + 0.25*0.5 + 0.1*5
			wantCacheHit: true,
		},
		{
			name:         "todo cacheado",
			usage:        Usage{Input: 1_000_000, Output: 0, Cached: 1_000_000},
			wantUSD:      0.50, // 1.0*0.5
			wantCacheHit: true,
		},
		{
			name:         "edge cached>input: se cobra como cache completo",
			usage:        Usage{Input: 100, Output: 0, Cached: 150},
			wantUSD:      100.0 / million * 0.50,
			wantCacheHit: true,
		},
		{
			name:         "uso cero",
			usage:        Usage{},
			wantUSD:      0,
			wantCacheHit: false,
		},
		{
			name:    "input negativo es error",
			usage:   Usage{Input: -5, Output: 0, Cached: 0},
			wantErr: true,
		},
		{
			name:    "cache_write negativo es error",
			usage:   Usage{Input: 5, Output: 0, Cached: 0, CacheWrite: -3},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := p.Price("fake-model", tt.usage)
			if (err != nil) != tt.wantErr {
				t.Fatalf("Price() error = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantErr {
				return
			}
			if math.Abs(got.USD-tt.wantUSD) > 1e-9 {
				t.Errorf("Price().USD = %v, want %v", got.USD, tt.wantUSD)
			}
			if got.CacheHit != tt.wantCacheHit {
				t.Errorf("Price().CacheHit = %v, want %v", got.CacheHit, tt.wantCacheHit)
			}
		})
	}
}

// TestPricerUnknownModel verifica el fail-soft R4: modelo sin tarifa →
// ErrNoRate (el daemon registra cost_usd NULL).
func TestPricerUnknownModel(t *testing.T) {
	p := NewPricer(parseTestPricing(t, fakePricingYAML))
	_, err := p.Price("no-existe", Usage{Input: 1, Output: 1})
	if !errors.Is(err, ErrNoRate) {
		t.Errorf("Price() error = %v, want ErrNoRate", err)
	}
}

// TestPricerCustomPricing (T-10, RNF-1, ES-7): pricing YAML custom inyectado
// con un modelo NUEVO (fake-model) y tarifas arbitrarias → cálculo EXACTO sin
// tocar código de producción. Cubre cache hit/miss (ES-10), cached>input,
// modelo desconocido (costo NULL) y un modelo real para sanidad.
func TestPricerCustomPricing(t *testing.T) {
	p := NewPricer(parseTestPricing(t, fakePricingYAML))

	// fake-model: input $2/MTok, output $5/MTok, cache_read $0.5/MTok.
	tests := []struct {
		name         string
		modelID      string
		usage        Usage
		wantUSD      float64
		wantCacheHit bool
		wantNoRate   bool
	}{
		{
			name:         "ES-7: cálculo exacto cache miss",
			modelID:      "fake-model",
			usage:        Usage{Input: 1_000_000, Output: 0, Cached: 0},
			wantUSD:      2.00,
			wantCacheHit: false,
		},
		{
			name:         "ES-7: cálculo exacto cache hit",
			modelID:      "fake-model",
			usage:        Usage{Input: 1_000_000, Output: 0, Cached: 1_000_000},
			wantUSD:      0.50,
			wantCacheHit: true,
		},
		{
			name:         "ES-10: edge cached>input sin crash",
			modelID:      "fake-model",
			usage:        Usage{Input: 1_000, Output: 0, Cached: 5_000},
			wantUSD:      1000.0 / million * 0.50, // cache completo
			wantCacheHit: true,
		},
		{
			name:       "modelo desconocido → costo NULL (fail-soft R4)",
			modelID:    "desconocido",
			usage:      Usage{Input: 1, Output: 1},
			wantNoRate: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := p.Price(tt.modelID, tt.usage)
			if tt.wantNoRate {
				if !errors.Is(err, ErrNoRate) {
					t.Errorf("Price() error = %v, want ErrNoRate", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Price() error = %v", err)
			}
			if math.Abs(got.USD-tt.wantUSD) > 1e-9 {
				t.Errorf("Price().USD = %v, want %v", got.USD, tt.wantUSD)
			}
			if got.CacheHit != tt.wantCacheHit {
				t.Errorf("Price().CacheHit = %v, want %v", got.CacheHit, tt.wantCacheHit)
			}
		})
	}

	// Sanidad con un modelo real del default (claude-sonnet-5 intro $2/$10).
	defP, err := LoadDefaultPricing()
	if err != nil {
		t.Fatalf("LoadDefaultPricing() error = %v", err)
	}
	realP := NewPricerAt(defP, func() time.Time {
		return time.Date(2026, 8, 10, 0, 0, 0, 0, time.UTC) // antes de la expiración
	})
	got, err := realP.Price("claude-sonnet-5", Usage{Input: 1_000_000, Output: 100_000})
	if err != nil {
		t.Fatalf("Price(claude-sonnet-5) error = %v", err)
	}
	want := 2.00 + 0.1*10.00 // 1.0*2 + 0.1*10
	if math.Abs(got.USD-want) > 1e-9 {
		t.Errorf("Price(claude-sonnet-5).USD = %v, want %v", got.USD, want)
	}
}

// TestPricerDateWindows verifica que el Pricer elige la tarifa vigente
// (date_effective/date_expires) y que un modelo expirado → ErrNoRate
// (cost_usd NULL, fail-soft).
func TestPricerDateWindows(t *testing.T) {
	pricing := parseTestPricing(t, `
version: 1
models:
  - id: intro-model
    provider: openai
    input_per_mtok: 10
    output_per_mtok: 20
    cache_read_per_mtok: 5
    date_effective: 2026-01-01
    date_expires: 2026-06-01
  - id: intro-model
    provider: openai
    input_per_mtok: 1
    output_per_mtok: 2
    cache_read_per_mtok: 0.5
    date_effective: 2026-06-01
`)

	tests := []struct {
		name       string
		now        time.Time
		usage      Usage
		wantUSD    float64
		wantNoRate bool
	}{
		{
			name:    "intro vigente: usa tarifa intro",
			now:     time.Date(2026, 3, 15, 12, 0, 0, 0, time.UTC),
			usage:   Usage{Input: 1_000_000},
			wantUSD: 10.00,
		},
		{
			name:    "tarifa nueva vigente: usa la post-intro",
			now:     time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC),
			usage:   Usage{Input: 1_000_000},
			wantUSD: 1.00,
		},
		{
			name:  "intro cache hit",
			now:   time.Date(2026, 3, 15, 12, 0, 0, 0, time.UTC),
			usage: Usage{Input: 1_000_000, Cached: 400_000},
			// 0.6*10 + 0.4*5 = 6 + 2
			wantUSD: 8.00,
		},
		{
			name:       "antes de date_effective: sin tarifa vigente",
			now:        time.Date(2025, 12, 31, 0, 0, 0, 0, time.UTC),
			usage:      Usage{Input: 1_000_000},
			wantNoRate: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := NewPricerAt(pricing, func() time.Time { return tt.now })
			got, err := p.Price("intro-model", tt.usage)
			if tt.wantNoRate {
				if !errors.Is(err, ErrNoRate) {
					t.Errorf("Price() error = %v, want ErrNoRate", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Price() error = %v", err)
			}
			if math.Abs(got.USD-tt.wantUSD) > 1e-9 {
				t.Errorf("Price().USD = %v, want %v", got.USD, tt.wantUSD)
			}
		})
	}
}

// TestPricerModelExpiradoSingleEntry verifica un modelo con una sola entrada
// cuya date_expires ya pasó → ErrNoRate (fail-soft R4), y que el default
// vigente de claude-sonnet-5 sigue operando tras el fin de su ventana intro.
func TestPricerModelExpiradoSingleEntry(t *testing.T) {
	expPricing := parseTestPricing(t, `
version: 1
models:
  - id: only-intro
    provider: anthropic
    input_per_mtok: 2.00
    output_per_mtok: 10.00
    date_expires: 2026-08-31
`)
	p := NewPricerAt(expPricing, func() time.Time {
		return time.Date(2026, 9, 15, 0, 0, 0, 0, time.UTC)
	})
	if _, err := p.Price("only-intro", Usage{Input: 1_000_000}); !errors.Is(err, ErrNoRate) {
		t.Errorf("Price() error = %v, want ErrNoRate (entrada expirada → cost_usd NULL)", err)
	}

	defP, err := LoadDefaultPricing()
	if err != nil {
		t.Fatalf("LoadDefaultPricing() error = %v", err)
	}
	defNow := NewPricerAt(defP, func() time.Time {
		return time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC)
	})
	got, err := defNow.Price("claude-sonnet-5", Usage{
		Input: 1_000_000, Output: 100_000, Cached: 500_000, CacheWrite: 100_000,
	})
	if err != nil {
		t.Fatalf("Price(claude-sonnet-5 post-intro) error = %v", err)
	}
	// 400k*2 + 500k*0.20 + 100k*2.50 + 100k*10 = 0.80 + 0.10 + 0.25 + 1.00 = 2.15
	if math.Abs(got.USD-2.15) > 1e-9 || !got.CacheHit {
		t.Errorf("Price(claude-sonnet-5 post-intro) = %+v, want {USD:2.15 CacheHit:true}", got)
	}
}

// TestPricerCacheWrite cubre la tarificación separada de cache write
// (Bug 2): las escrituras se cobran a CacheWriteRate() y NO entran en el
// bucket Cached (evita la subfacturación ~10-30x del path Anthropic).
func TestPricerCacheWrite(t *testing.T) {
	defP, err := LoadDefaultPricing()
	if err != nil {
		t.Fatalf("LoadDefaultPricing() error = %v", err)
	}
	fakeP := parseTestPricing(t, fakePricingYAML) // fake-model: cache_write null

	tests := []struct {
		name         string
		pricer       *DefaultPricer
		modelID      string
		usage        Usage
		wantUSD      float64
		wantCacheHit bool
	}{
		{
			// claude-opus-4-8 del default: input $5, cache_read $0.50,
			// cache_write (write-5m) $6.25, output $25 — por 1M.
			// uncached 50k*5 + cached 900k*0.50 + write 50k*6.25 + out 100k*25
			name:    "anthropic: writes cobrados a cache_write_rate",
			pricer:  NewPricer(defP),
			modelID: "claude-opus-4-8",
			usage:   Usage{Input: 1_000_000, Output: 100_000, Cached: 900_000, CacheWrite: 50_000},
			wantUSD: 0.25 + 0.45 + 0.3125 + 2.50,
			// CacheHit = reads > 0 (writes NO cuentan como cache hit).
			wantCacheHit: true,
		},
		{
			// fake-model: cache_write_per_mtok null → gratis (0).
			// uncached 500k*2 + write 500k*0 + output 0 = 1.00.
			name:    "cache_write null → gratis (0)",
			pricer:  NewPricer(fakeP),
			modelID: "fake-model",
			usage:   Usage{Input: 1_000_000, Cached: 0, CacheWrite: 500_000},
			wantUSD: 1.00,
		},
		{
			// Edge datos inconsistentes: cached + writes > input → el
			// remanente se clampa a 0 (sin crash ni costo negativo).
			// fake-model cache_read $0.50: solo se cobran los reads.
			name:    "edge uncached<0 → clamp a 0",
			pricer:  NewPricer(fakeP),
			modelID: "fake-model",
			usage:   Usage{Input: 100, Cached: 100, CacheWrite: 50},
			wantUSD: 100.0 / million * 0.50,
			// reads = 100 > 0 → cache hit (las writes no suman, pero no
			// lo quitan: hay reads reales).
			wantCacheHit: true,
		},
		{
			// CacheWrite sin Cached (solo escrituras) NO es cache hit.
			name:    "solo writes no es cache hit",
			pricer:  NewPricer(fakeP),
			modelID: "fake-model",
			usage:   Usage{Input: 1_000_000, Cached: 0, CacheWrite: 100_000},
			wantUSD: 900_000.0 / million * 2.00,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := tt.pricer.Price(tt.modelID, tt.usage)
			if err != nil {
				t.Fatalf("Price() error = %v", err)
			}
			if math.Abs(got.USD-tt.wantUSD) > 1e-9 {
				t.Errorf("Price().USD = %v, want %v", got.USD, tt.wantUSD)
			}
			if got.CacheHit != tt.wantCacheHit {
				t.Errorf("Price().CacheHit = %v, want %v", got.CacheHit, tt.wantCacheHit)
			}
		})
	}
}
