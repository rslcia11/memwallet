// Package wallet implementa el pricing config-driven de memwallet
// (RF-3, RNF-1): carga y valida un YAML de tarifas versionado
// (ADR-0005), calcula el costo de cada request (RF-2) y normaliza el
// uso crudo por provider (gotcha Anthropic, addendum Q2).
//
// Seam #1 (RNF-2): cualquier pricing (config local, remoto, proxy v2)
// implementa Pricer — ADR-0008: extension point.
package wallet

import (
	"bytes"
	_ "embed" // go:embed del pricing.default.yaml
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"time"

	"gopkg.in/yaml.v3"
)

// million es la base de las tarifas: USD por 1M de tokens
// (per_million_tokens: true, ADR-0005).
const million = 1_000_000

// ErrNoRate es el fail-soft R4: el modelo no tiene tarifa vigente
// (desconocido, expirado o aún no efectivo). El daemon registra el
// request con cost_usd = NULL y un warning — nunca rompe la sesión.
var ErrNoRate = errors.New("wallet: modelo sin tarifa vigente")

// Pricing es el documento raíz del YAML (design §5 + addendum Q2).
//
// Schema:
//
//	version: 1                    # obligatoria
//	currency: USD                 # canónico; override por modelo
//	per_million_tokens: true      # todas las tarifas son USD/MTok
//	models: [...]                 # 1+ entradas, IDs únicos por ventana
type Pricing struct {
	Version          int     `yaml:"version"`
	Currency         string  `yaml:"currency"`
	PerMillionTokens *bool   `yaml:"per_million_tokens"` // nil → true
	Models           []Model `yaml:"models"`

	// modelsByID es el índice interno construido en ParsePricing
	// (id → entradas, preservando el orden del YAML).
	modelsByID map[string][]Model
}

// Model es la tarifa de un modelo (USD por MTok).
//
//   - cache_write_per_mtok: nullable — null = gratuito/automático;
//     0 ES ILEGAL (error de validación).
//   - cache_write_1h_per_mtok: opcional (variante write-1h de Anthropic).
//   - date_effective/date_expires: ventana de vigencia para intro
//     pricing; fechas YYYY-MM-DD (unquoted) o RFC3339. date_expires es
//     exclusiva (la tarifa vale para now < date_expires).
//   - estimate: true = tarifa estimada (todas las del default son
//     oficiales, estimate: false).
//   - currency: override opcional de la moneda canónica (v0.1: USD).
//   - source_url: fuente oficial de la tarifa (trazabilidad).
type Model struct {
	ID                  string     `yaml:"id"`
	Provider            string     `yaml:"provider"`
	InputPerMtok        float64    `yaml:"input_per_mtok"`
	OutputPerMtok       float64    `yaml:"output_per_mtok"`
	CacheReadPerMtok    *float64   `yaml:"cache_read_per_mtok,omitempty"`
	CacheWritePerMtok   *float64   `yaml:"cache_write_per_mtok,omitempty"`
	CacheWrite1hPerMtok *float64   `yaml:"cache_write_1h_per_mtok,omitempty"`
	DateEffective       *time.Time `yaml:"date_effective,omitempty"`
	DateExpires         *time.Time `yaml:"date_expires,omitempty"`
	Estimate            bool       `yaml:"estimate"`
	Currency            *string    `yaml:"currency,omitempty"`
	SourceURL           string     `yaml:"source_url"`
}

// PerMTok devuelve si las tarifas son por millón de tokens (default true).
func (p Pricing) PerMTok() bool {
	if p.PerMillionTokens == nil {
		return true
	}
	return *p.PerMillionTokens
}

// ModelsFor devuelve las entradas de un id (pueden ser varias si las
// ventanas de vigencia no se solapan — intro pricing → tarifa regular).
func (p Pricing) ModelsFor(id string) []Model {
	return p.modelsByID[id]
}

// CacheReadRate devuelve la tarifa de cache read con fallback a la de
// input si no está configurada (T-6: "cache_read ausente → fallback input").
func (m Model) CacheReadRate() float64 {
	if m.CacheReadPerMtok != nil {
		return *m.CacheReadPerMtok
	}
	return m.InputPerMtok
}

// CacheWriteRate devuelve la tarifa de escritura a caché (cache creation,
// Anthropic). null → 0: gratuito/automático (semántica del schema:
// "null = gratuito/automático; 0 ES ILEGAL"). A diferencia de CacheReadRate
// NO hay fallback a input: null significa gratis, no "precio de input".
// v0.1 usa la variante write-5m (el parser de transcript de CC reporta
// cache_creation como un solo int sin breakdown 5m/1h).
func (m Model) CacheWriteRate() float64 {
	if m.CacheWritePerMtok != nil {
		return *m.CacheWritePerMtok
	}
	return 0
}

// ResolvedCurrency devuelve la moneda efectiva del modelo: el override
// del modelo si existe, si no la canónica del documento (ADR-0005).
func (m Model) ResolvedCurrency(p Pricing) string {
	if m.Currency != nil {
		return *m.Currency
	}
	return p.Currency
}

// ActiveAt devuelve si la entrada está vigente en t según su ventana
// (nil = sin restricción). date_expires es exclusiva.
func (m Model) ActiveAt(t time.Time) bool {
	if m.DateEffective != nil && t.Before(*m.DateEffective) {
		return false
	}
	if m.DateExpires != nil && !t.Before(*m.DateExpires) {
		return false
	}
	return true
}

// ParsePricing valida y construye un Pricing desde bytes YAML.
// Fail-fast (ADR-0005): config inválida → error → el daemon no arranca.
func ParsePricing(data []byte) (Pricing, error) {
	var p Pricing
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true) // errores en typos de campos (fail-fast)
	if err := dec.Decode(&p); err != nil {
		if errors.Is(err, io.EOF) {
			return Pricing{}, errors.New("wallet: pricing vacío (sin contenido YAML)")
		}
		return Pricing{}, fmt.Errorf("wallet: pricing YAML inválido: %w", err)
	}
	if err := p.validate(); err != nil {
		return Pricing{}, err
	}
	return p, nil
}

// LoadPricing carga y valida el pricing desde un archivo del usuario
// (~/.memwallet/pricing.yaml). El daemon lo usa si existe; si no, usa el
// default embebido (LoadDefaultPricing).
func LoadPricing(path string) (Pricing, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Pricing{}, fmt.Errorf("wallet: no se pudo leer pricing %q: %w", path, err)
	}
	return ParsePricing(data)
}

// defaultPricingYAML es el pricing embebido en el binario (go:embed,
// RF-3): el archivo es config versionada, pero el binario trae el default.
//
//go:embed pricing.default.yaml
var defaultPricingYAML []byte

// LoadDefaultPricing carga el pricing.default.yaml embebido (tarifas
// oficiales del addendum Q2, 2026-08-05).
func LoadDefaultPricing() (Pricing, error) {
	return ParsePricing(defaultPricingYAML)
}

// validCurrency valida el código ISO-4217 de 3 letras mayúsculas.
var validCurrency = regexp.MustCompile(`^[A-Z]{3}$`)

func (p *Pricing) validate() error {
	if p.Version != 1 {
		return fmt.Errorf("wallet: pricing.version = %d, se esperaba 1", p.Version)
	}
	if !p.PerMTok() {
		return errors.New("wallet: per_million_tokens = false no soportado (todas las tarifas son USD/MTok)")
	}
	if p.Currency == "" {
		p.Currency = "USD" // moneda canónica por defecto
	}
	if !validCurrency.MatchString(p.Currency) {
		return fmt.Errorf("wallet: currency %q inválida (esperaba código de 3 letras mayúsculas, p.ej. USD)", p.Currency)
	}
	if len(p.Models) == 0 {
		return errors.New("wallet: pricing sin modelos (models vacío)")
	}

	byID := make(map[string][]Model, len(p.Models))
	for i := range p.Models {
		m := &p.Models[i]
		if err := m.validate(); err != nil {
			return err
		}
		byID[m.ID] = append(byID[m.ID], *m)
	}

	// IDs únicos por ventana: un mismo id puede tener varias entradas
	// SOLO si sus ventanas de vigencia no se solapan (intro pricing →
	// tarifa regular). Dos entradas sin ventanas = duplicado → error.
	for id, entries := range byID {
		for i := 0; i < len(entries); i++ {
			for j := i + 1; j < len(entries); j++ {
				if windowsOverlap(entries[i], entries[j]) {
					return fmt.Errorf("wallet: modelo %q duplicado: entradas con vigencia solapada (IDs únicos por ventana)", id)
				}
			}
		}
	}
	p.modelsByID = byID
	return nil
}

func (m *Model) validate() error {
	if m.ID == "" {
		return errors.New("wallet: modelo sin id")
	}
	if m.Provider == "" {
		return fmt.Errorf("wallet: modelo %q sin provider", m.ID)
	}
	if m.InputPerMtok < 0 || m.OutputPerMtok < 0 {
		return fmt.Errorf("wallet: modelo %q: input/output_per_mtok no pueden ser negativos", m.ID)
	}
	if m.CacheReadPerMtok != nil && *m.CacheReadPerMtok < 0 {
		return fmt.Errorf("wallet: modelo %q: cache_read_per_mtok no puede ser negativo", m.ID)
	}
	// cache_write_per_mtok: null = gratis/automático; 0 ILEGAL.
	if m.CacheWritePerMtok != nil && *m.CacheWritePerMtok <= 0 {
		return fmt.Errorf("wallet: modelo %q: cache_write_per_mtok debe ser > 0 o null (null = gratis/automático, 0 ilegal)", m.ID)
	}
	if m.CacheWrite1hPerMtok != nil && *m.CacheWrite1hPerMtok <= 0 {
		return fmt.Errorf("wallet: modelo %q: cache_write_1h_per_mtok debe ser > 0 si está presente", m.ID)
	}
	if m.DateEffective != nil && m.DateExpires != nil && !m.DateExpires.After(*m.DateEffective) {
		return fmt.Errorf("wallet: modelo %q: date_expires debe ser posterior a date_effective", m.ID)
	}
	if m.Currency != nil && !validCurrency.MatchString(*m.Currency) {
		return fmt.Errorf("wallet: modelo %q: currency %q inválida (3 letras mayúsculas)", m.ID, *m.Currency)
	}
	return nil
}

// windowsOverlap indica si dos entradas del mismo id tienen ventanas de
// vigencia solapadas (ventanas half-open [start, end); nil = sin límite).
func windowsOverlap(a, b Model) bool {
	aEndsBeforeBStarts := a.DateExpires != nil && b.DateEffective != nil && !a.DateExpires.After(*b.DateEffective)
	bEndsBeforeAStarts := b.DateExpires != nil && a.DateEffective != nil && !b.DateExpires.After(*a.DateEffective)
	return !aEndsBeforeBStarts && !bEndsBeforeAStarts
}
