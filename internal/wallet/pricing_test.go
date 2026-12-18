package wallet

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// --- Helpers ----------------------------------------------------------------

// parseTestPricing inyecta YAML custom (RNF-1/ES-7): el test construye su
// propia config sin tocar código de producción.
func parseTestPricing(t *testing.T, yamlSrc string) Pricing {
	t.Helper()
	p, err := ParsePricing([]byte(yamlSrc))
	if err != nil {
		t.Fatalf("ParsePricing() error = %v", err)
	}
	return p
}

const fakePricingYAML = `
version: 1
currency: USD
per_million_tokens: true
models:
  - id: fake-model
    provider: openai
    input_per_mtok: 2.00
    output_per_mtok: 5.00
    cache_read_per_mtok: 0.50
    cache_write_per_mtok: null
`

// --- T-6: ParsePricing válido ----------------------------------------------

func TestParsePricingValid(t *testing.T) {
	p := parseTestPricing(t, fakePricingYAML)

	if p.Version != 1 {
		t.Errorf("Version = %d, want 1", p.Version)
	}
	if p.Currency != "USD" {
		t.Errorf("Currency = %q, want USD", p.Currency)
	}
	if !p.PerMTok() {
		t.Error("PerMTok() = false, want true")
	}
	if len(p.Models) != 1 {
		t.Fatalf("Models = %d, want 1", len(p.Models))
	}
	m := p.Models[0]
	if m.ID != "fake-model" || m.Provider != "openai" {
		t.Errorf("Model = %+v, want id=fake-model provider=openai", m)
	}
	if m.InputPerMtok != 2.00 || m.OutputPerMtok != 5.00 {
		t.Errorf("tarifas = input %v output %v, want 2.00/5.00", m.InputPerMtok, m.OutputPerMtok)
	}
	if m.CacheReadPerMtok == nil || *m.CacheReadPerMtok != 0.50 {
		t.Errorf("CacheReadPerMtok = %v, want 0.50", m.CacheReadPerMtok)
	}
	if m.CacheWritePerMtok != nil {
		t.Errorf("CacheWritePerMtok = %v, want nil (null = gratis/automático)", *m.CacheWritePerMtok)
	}
	if m.Estimate {
		t.Error("Estimate = true, want false")
	}
	if m.DateEffective != nil || m.DateExpires != nil {
		t.Errorf("fechas = %v/%v, want nil", m.DateEffective, m.DateExpires)
	}
}

// TestParsePricingDefaults verifica defaults canónicos: currency y
// per_million_tokens ausentes → USD / true.
func TestParsePricingDefaults(t *testing.T) {
	p := parseTestPricing(t, `
version: 1
models:
  - id: m1
    provider: openai
    input_per_mtok: 1
    output_per_mtok: 1
`)
	if p.Currency != "USD" {
		t.Errorf("Currency = %q, want default USD", p.Currency)
	}
	if !p.PerMTok() {
		t.Error("PerMTok() = false, want default true")
	}
}

// TestParsePricingCurrencyOverride verifica el override de currency por
// modelo (USD canónico + override).
func TestParsePricingCurrencyOverride(t *testing.T) {
	p := parseTestPricing(t, `
version: 1
currency: USD
models:
  - id: m1
    provider: openai
    currency: EUR
    input_per_mtok: 1
    output_per_mtok: 1
`)
	if len(p.Models) != 1 {
		t.Fatalf("Models = %d, want 1", len(p.Models))
	}
	m := p.Models[0]
	if m.Currency == nil || *m.Currency != "EUR" {
		t.Errorf("Currency = %v, want override EUR", m.Currency)
	}
	if got := m.ResolvedCurrency(p); got != "EUR" {
		t.Errorf("ResolvedCurrency() = %q, want EUR", got)
	}
}

// TestParsePricingCacheReadFallback verifica "cache_read ausente → fallback
// input" (T-6).
func TestParsePricingCacheReadFallback(t *testing.T) {
	p := parseTestPricing(t, `
version: 1
models:
  - id: m1
    provider: openai
    input_per_mtok: 3.00
    output_per_mtok: 15.00
`)
	if got := p.Models[0].CacheReadRate(); got != 3.00 {
		t.Errorf("CacheReadRate() = %v, want fallback input 3.00", got)
	}
}

// TestCacheWriteRate verifica la semántica nullable del cache write
// (Bug 2): null → 0 (gratis/automático), con valor → el valor. A
// diferencia de CacheReadRate NO hay fallback a input: null significa
// gratis, no "precio de input".
func TestCacheWriteRate(t *testing.T) {
	null := parseTestPricing(t, `
version: 1
models:
  - id: m1
    provider: anthropic
    input_per_mtok: 3.00
    output_per_mtok: 15.00
`)
	if got := null.Models[0].CacheWriteRate(); got != 0 {
		t.Errorf("CacheWriteRate() null = %v, want 0 (gratis/automático)", got)
	}

	withRate := parseTestPricing(t, `
version: 1
models:
  - id: m1
    provider: anthropic
    input_per_mtok: 3.00
    output_per_mtok: 15.00
    cache_read_per_mtok: 0.30
    cache_write_per_mtok: 6.25
`)
	if got := withRate.Models[0].CacheWriteRate(); got != 6.25 {
		t.Errorf("CacheWriteRate() = %v, want 6.25", got)
	}
}

// TestParsePricingDateWindow verifica date_effective/date_expires y la
// regla de IDs únicos por ventana: dos entradas del mismo id son válidas
// si las ventanas no se solapan (intro pricing → tarifa regular).
func TestParsePricingDateWindow(t *testing.T) {
	p := parseTestPricing(t, `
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
	entries := p.ModelsFor("intro-model")
	if len(entries) != 2 {
		t.Fatalf("ModelsFor() = %d entries, want 2", len(entries))
	}
	want := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	if entries[0].DateExpires == nil || !entries[0].DateExpires.Equal(want) {
		t.Errorf("DateExpires[0] = %v, want %v", entries[0].DateExpires, want)
	}
	if entries[1].DateEffective == nil || !entries[1].DateEffective.Equal(want) {
		t.Errorf("DateEffective[1] = %v, want %v", entries[1].DateEffective, want)
	}
}

// --- T-6: validación fail-fast (config inválida → daemon no arranca) --------

func TestParsePricingErrors(t *testing.T) {
	tests := []struct {
		name string
		src  string
	}{
		{"version distinta de 1", "version: 2\nmodels: [{id: a, provider: openai, input_per_mtok: 1, output_per_mtok: 1}]"},
		{"version ausente", "currency: USD\nmodels: [{id: a, provider: openai, input_per_mtok: 1, output_per_mtok: 1}]"},
		{"ids duplicados sin ventanas", "version: 1\nmodels: [{id: a, provider: openai, input_per_mtok: 1, output_per_mtok: 1}, {id: a, provider: openai, input_per_mtok: 2, output_per_mtok: 2}]"},
		{"ventanas solapadas", `version: 1
models:
  - id: a
    provider: openai
    input_per_mtok: 1
    output_per_mtok: 1
    date_effective: 2026-01-01
    date_expires: 2026-06-01
  - id: a
    provider: openai
    input_per_mtok: 2
    output_per_mtok: 2
    date_effective: 2026-05-01
`},
		{"precio input negativo", "version: 1\nmodels: [{id: a, provider: openai, input_per_mtok: -1, output_per_mtok: 1}]"},
		{"precio output negativo", "version: 1\nmodels: [{id: a, provider: openai, input_per_mtok: 1, output_per_mtok: -0.5}]"},
		{"cache_read negativo", "version: 1\nmodels: [{id: a, provider: openai, input_per_mtok: 1, output_per_mtok: 1, cache_read_per_mtok: -1}]"},
		{"cache_write 0 ilegal", "version: 1\nmodels: [{id: a, provider: openai, input_per_mtok: 1, output_per_mtok: 1, cache_write_per_mtok: 0}]"},
		{"cache_write negativo", "version: 1\nmodels: [{id: a, provider: openai, input_per_mtok: 1, output_per_mtok: 1, cache_write_per_mtok: -2}]"},
		{"cache_write_1h 0 ilegal", "version: 1\nmodels: [{id: a, provider: openai, input_per_mtok: 1, output_per_mtok: 1, cache_write_1h_per_mtok: 0}]"},
		{"campo desconocido (typo)", "version: 1\nmodels: [{id: a, provider: openai, intput_per_mtok: 1, output_per_mtok: 1}]"},
		{"fecha quoted (debe ser unquoted)", `version: 1
models:
  - id: a
    provider: openai
    input_per_mtok: 1
    output_per_mtok: 1
    date_expires: "2026-08-31"
`},
		{"per_million_tokens false no soportado", "version: 1\nper_million_tokens: false\nmodels: [{id: a, provider: openai, input_per_mtok: 1, output_per_mtok: 1}]"},
		{"currency lowercase", "version: 1\ncurrency: usd\nmodels: [{id: a, provider: openai, input_per_mtok: 1, output_per_mtok: 1}]"},
		{"currency formato inválido", "version: 1\ncurrency: US\nmodels: [{id: a, provider: openai, input_per_mtok: 1, output_per_mtok: 1}]"},
		{"currency modelo inválido", "version: 1\nmodels: [{id: a, provider: openai, currency: eur, input_per_mtok: 1, output_per_mtok: 1}]"},
		{"sin modelos", "version: 1\nmodels: []"},
		{"modelo sin id", "version: 1\nmodels: [{provider: openai, input_per_mtok: 1, output_per_mtok: 1}]"},
		{"modelo sin provider", "version: 1\nmodels: [{id: a, input_per_mtok: 1, output_per_mtok: 1}]"},
		{"expira antes de efectiva", `version: 1
models:
  - id: a
    provider: openai
    input_per_mtok: 1
    output_per_mtok: 1
    date_effective: 2026-06-01
    date_expires: 2026-01-01
`},
		{"yaml roto", "version: 1\nmodels: [unclosed"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := ParsePricing([]byte(tt.src)); err == nil {
				t.Errorf("ParsePricing() = nil error, want error para: %s", tt.name)
			}
		})
	}
}

func TestParsePricingEmpty(t *testing.T) {
	if _, err := ParsePricing([]byte("")); err == nil {
		t.Error("ParsePricing(empty) = nil error, want error")
	}
}

// TestLoadPricingFile verifica la carga desde archivo (path).
func TestLoadPricingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pricing.yaml")
	if err := os.WriteFile(path, []byte(fakePricingYAML), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	p, err := LoadPricing(path)
	if err != nil {
		t.Fatalf("LoadPricing() error = %v", err)
	}
	if len(p.Models) != 1 || p.Models[0].ID != "fake-model" {
		t.Errorf("LoadPricing() = %+v, want fake-model", p.Models)
	}
}

func TestLoadPricingMissingFile(t *testing.T) {
	if _, err := LoadPricing(filepath.Join(t.TempDir(), "nope.yaml")); err == nil {
		t.Error("LoadPricing(missing) = nil error, want error")
	}
}

// --- T-7: pricing.default.yaml embebido (tarifas oficiales, addendum Q2) ---

func TestLoadDefaultPricing(t *testing.T) {
	p, err := LoadDefaultPricing()
	if err != nil {
		t.Fatalf("LoadDefaultPricing() error = %v (default embebido inválido)", err)
	}
	if p.Version != 1 {
		t.Errorf("Version = %d, want 1", p.Version)
	}
	if p.Currency != "USD" {
		t.Errorf("Currency = %q, want USD", p.Currency)
	}
	if !p.PerMTok() {
		t.Error("PerMTok() = false, want true")
	}

	// 12 modelos únicos (13 entradas: claude-sonnet-5 tiene ventana intro +
	// ventana regular no solapada desde 2026-08-31). Cada entrada tiene
	// source_url y estimate: false (T-7).
	if len(p.Models) != 13 {
		t.Fatalf("Models = %d, want 13 (12 modelos + ventana vigente claude-sonnet-5)", len(p.Models))
	}

	byID := map[string]Model{}
	for _, m := range p.Models {
		if m.ID == "" {
			t.Error("modelo sin id en default")
		}
		if m.Provider == "" {
			t.Errorf("modelo %q sin provider", m.ID)
		}
		if m.InputPerMtok < 0 || m.OutputPerMtok < 0 {
			t.Errorf("modelo %q: tarifas negativas", m.ID)
		}
		if m.Estimate {
			t.Errorf("modelo %q: estimate = true, todas las tarifas del default son oficiales", m.ID)
		}
		if m.SourceURL == "" {
			t.Errorf("modelo %q sin source_url (T-7)", m.ID)
		}
		if !strings.HasPrefix(m.SourceURL, "https://") {
			t.Errorf("modelo %q: source_url %q no es https oficial", m.ID, m.SourceURL)
		}
		byID[m.ID] = m
	}
	if len(byID) != 12 {
		t.Errorf("modelos únicos = %d, want 12", len(byID))
	}

	wantIDs := []string{"kimi-k3", "kimi-k2.7-code", "kimi-k2.5", "claude-opus-5",
		"claude-sonnet-5", "claude-haiku-4.5", "claude-opus-4-8", "claude-sonnet-4-6",
		"gpt-5.6-sol", "deepseek-v4-flash", "deepseek-v4-pro", "glm-5.2"}
	for _, id := range wantIDs {
		if _, ok := byID[id]; !ok {
			t.Errorf("modelo %q ausente del default (T-7)", id)
		}
	}

	// Sanidad de tarifas oficiales puntuales (addendum Q2, 2026-08-05):
	checks := []struct {
		id      string
		in, out float64
	}{
		{"kimi-k3", 3.00, 15.00},
		{"kimi-k2.7-code", 0.95, 4.00},
		{"kimi-k2.5", 0.60, 3.00},
		{"claude-opus-5", 5.00, 25.00},
		{"claude-sonnet-5", 2.00, 10.00},
		{"claude-haiku-4.5", 1.00, 5.00},
		{"claude-opus-4-8", 5.00, 25.00},
		{"claude-sonnet-4-6", 3.00, 15.00},
		{"gpt-5.6-sol", 5.00, 30.00},
		{"deepseek-v4-flash", 0.14, 0.28},
		{"deepseek-v4-pro", 0.435, 0.87},
		{"glm-5.2", 1.40, 4.40},
	}
	for _, c := range checks {
		m := byID[c.id]
		if m.InputPerMtok != c.in || m.OutputPerMtok != c.out {
			t.Errorf("%s: tarifas = %v/%v, want %v/%v", c.id, m.InputPerMtok, m.OutputPerMtok, c.in, c.out)
		}
	}

	// kimi-k3: sin fee de cache write (null) y cache read 0.30 (90% off).
	k3 := byID["kimi-k3"]
	if k3.CacheWritePerMtok != nil {
		t.Errorf("kimi-k3 CacheWritePerMtok = %v, want nil (sin fee cache write)", *k3.CacheWritePerMtok)
	}
	if k3.CacheReadPerMtok == nil || *k3.CacheReadPerMtok != 0.30 {
		t.Errorf("kimi-k3 CacheReadPerMtok = %v, want 0.30", k3.CacheReadPerMtok)
	}

	// claude-sonnet-5: ventana intro hasta 2026-08-31 + ventana regular
	// vigente desde 2026-08-31 con cache_read/write completos.
	sonnetWindows := p.ModelsFor("claude-sonnet-5")
	if len(sonnetWindows) != 2 {
		t.Fatalf("claude-sonnet-5 windows = %d, want 2", len(sonnetWindows))
	}
	wantBoundary := time.Date(2026, 8, 31, 0, 0, 0, 0, time.UTC)
	if sonnetWindows[0].DateExpires == nil || !sonnetWindows[0].DateExpires.Equal(wantBoundary) {
		t.Errorf("claude-sonnet-5[0].DateExpires = %v, want %v", sonnetWindows[0].DateExpires, wantBoundary)
	}
	reg := sonnetWindows[1]
	if reg.DateEffective == nil || !reg.DateEffective.Equal(wantBoundary) || reg.DateExpires != nil {
		t.Errorf("claude-sonnet-5[1] ventana = %v..%v, want %v..nil", reg.DateEffective, reg.DateExpires, wantBoundary)
	}
	if reg.CacheReadPerMtok == nil || *reg.CacheReadPerMtok != 0.20 {
		t.Errorf("claude-sonnet-5[1].CacheReadPerMtok = %v, want 0.20", reg.CacheReadPerMtok)
	}
	if reg.CacheWritePerMtok == nil || *reg.CacheWritePerMtok != 2.50 {
		t.Errorf("claude-sonnet-5[1].CacheWritePerMtok = %v, want 2.50", reg.CacheWritePerMtok)
	}
	if reg.CacheWrite1hPerMtok == nil || *reg.CacheWrite1hPerMtok != 4.00 {
		t.Errorf("claude-sonnet-5[1].CacheWrite1hPerMtok = %v, want 4.00", reg.CacheWrite1hPerMtok)
	}

	// claude-opus-5: cache_write_1h opcional presente (write-1h $10).
	opus := byID["claude-opus-5"]
	if opus.CacheWrite1hPerMtok == nil || *opus.CacheWrite1hPerMtok != 10.00 {
		t.Errorf("claude-opus-5 CacheWrite1hPerMtok = %v, want 10.00", opus.CacheWrite1hPerMtok)
	}

	// claude-opus-4-8: $5/$0.50/$6.25-write5m/$10-write1h, sin date_expires
	// (no es intro, REQ-14.7).
	opus48 := byID["claude-opus-4-8"]
	if opus48.DateExpires != nil {
		t.Errorf("claude-opus-4-8 DateExpires = %v, want nil (no es intro)", opus48.DateExpires)
	}
	if opus48.CacheReadPerMtok == nil || *opus48.CacheReadPerMtok != 0.50 {
		t.Errorf("claude-opus-4-8 CacheReadPerMtok = %v, want 0.50", opus48.CacheReadPerMtok)
	}
	if opus48.CacheWritePerMtok == nil || *opus48.CacheWritePerMtok != 6.25 {
		t.Errorf("claude-opus-4-8 CacheWritePerMtok = %v, want 6.25", opus48.CacheWritePerMtok)
	}
	if opus48.CacheWrite1hPerMtok == nil || *opus48.CacheWrite1hPerMtok != 10.00 {
		t.Errorf("claude-opus-4-8 CacheWrite1hPerMtok = %v, want 10.00", opus48.CacheWrite1hPerMtok)
	}

	// claude-sonnet-4-6: $3/$0.30/$3.75-write5m/$6-write1h, sin date_expires
	// (no es intro, REQ-14.7).
	sonnet46 := byID["claude-sonnet-4-6"]
	if sonnet46.DateExpires != nil {
		t.Errorf("claude-sonnet-4-6 DateExpires = %v, want nil (no es intro)", sonnet46.DateExpires)
	}
	if sonnet46.CacheReadPerMtok == nil || *sonnet46.CacheReadPerMtok != 0.30 {
		t.Errorf("claude-sonnet-4-6 CacheReadPerMtok = %v, want 0.30", sonnet46.CacheReadPerMtok)
	}
	if sonnet46.CacheWritePerMtok == nil || *sonnet46.CacheWritePerMtok != 3.75 {
		t.Errorf("claude-sonnet-4-6 CacheWritePerMtok = %v, want 3.75", sonnet46.CacheWritePerMtok)
	}
	if sonnet46.CacheWrite1hPerMtok == nil || *sonnet46.CacheWrite1hPerMtok != 6.00 {
		t.Errorf("claude-sonnet-4-6 CacheWrite1hPerMtok = %v, want 6.00", sonnet46.CacheWrite1hPerMtok)
	}

	// claude-haiku-4.5: $1/$0.10/$1.25/$2.00/$5.00.
	haiku := byID["claude-haiku-4.5"]
	if haiku.CacheReadPerMtok == nil || *haiku.CacheReadPerMtok != 0.10 {
		t.Errorf("claude-haiku-4.5 CacheReadPerMtok = %v, want 0.10", haiku.CacheReadPerMtok)
	}
	if haiku.CacheWritePerMtok == nil || *haiku.CacheWritePerMtok != 1.25 {
		t.Errorf("claude-haiku-4.5 CacheWritePerMtok = %v, want 1.25", haiku.CacheWritePerMtok)
	}
	if haiku.CacheWrite1hPerMtok == nil || *haiku.CacheWrite1hPerMtok != 2.00 {
		t.Errorf("claude-haiku-4.5 CacheWrite1hPerMtok = %v, want 2.00", haiku.CacheWrite1hPerMtok)
	}

	// deepseek: cache hit ~98% off.
	flash := byID["deepseek-v4-flash"]
	if flash.CacheReadPerMtok == nil || *flash.CacheReadPerMtok != 0.0028 {
		t.Errorf("deepseek-v4-flash CacheReadPerMtok = %v, want 0.0028", flash.CacheReadPerMtok)
	}
}
