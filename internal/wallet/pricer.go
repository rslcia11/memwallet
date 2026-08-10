package wallet

import (
	"fmt"
	"time"
)

// Usage es el uso NORMALIZADO de un request (design §4): Cached es el
// subconjunto de Input ya en caché (se cobra a tarifa de cache read).
// La normalización desde el uso crudo del provider vive en los adapters
// (normalize.go, gotcha Q2).
type Usage struct {
	Input  int
	Output int
	Cached int
}

// Cost es el resultado del cálculo (design §4). USD es el costo en la
// moneda resuelta del modelo (v0.1: siempre USD); CacheHit = Cached > 0.
type Cost struct {
	USD      float64
	CacheHit bool
}

// Pricer es el seam #1 (RNF-2): cualquier pricing (config local, remoto,
// proxy v2) implementa esta interfaz. ADR-0008: extension point.
type Pricer interface {
	// Price calcula el costo de un request para modelID. Devuelve
	// ErrNoRate si el modelo no tiene tarifa vigente (fail-soft R4: el
	// daemon registra cost_usd = NULL, nunca rompe la sesión).
	Price(modelID string, u Usage) (Cost, error)
}

// DefaultPricer implementa Pricer sobre un Pricing cargado y validado
// (ADR-0005). La fecha de referencia es inyectable (tests de ventanas).
type DefaultPricer struct {
	pricing Pricing
	now     func() time.Time
}

// NewPricer construye un DefaultPricer con el reloj real.
func NewPricer(p Pricing) *DefaultPricer {
	return NewPricerAt(p, time.Now)
}

// NewPricerAt construye un DefaultPricer con reloj inyectado (tests de
// date_effective/date_expires).
func NewPricerAt(p Pricing, now func() time.Time) *DefaultPricer {
	return &DefaultPricer{pricing: p, now: now}
}

var _ Pricer = (*DefaultPricer)(nil)

// Price implementa el cálculo de ES-10:
//
//	cost = (input-cached)/1e6 * input_per_mtok
//	     + cached/1e6 * cache_read_per_mtok
//	     + output/1e6 * output_per_mtok
//	cache_hit = cached > 0
//
// Edge documentado: cached > input → se cobra como cache completo (el
// input entero a tarifa de cache read; el excedente se ignora — datos
// inconsistentes del provider, sin crash y sin sobrecobro).
func (p *DefaultPricer) Price(modelID string, u Usage) (Cost, error) {
	if u.Input < 0 || u.Output < 0 || u.Cached < 0 {
		return Cost{}, fmt.Errorf("wallet: usage negativo para %q: %+v", modelID, u)
	}
	m, ok := p.activeModel(modelID)
	if !ok {
		return Cost{}, ErrNoRate
	}
	return p.price(m, u), nil
}

// PriceProvider es la conexión Normalizer → Pricer (T-9): normaliza el
// uso crudo según el provider del modelo y calcula el costo. El daemon
// lo usa como punto único para providers raw.
func (p *DefaultPricer) PriceProvider(modelID string, pu ProviderUsage) (Cost, error) {
	m, ok := p.activeModel(modelID)
	if !ok {
		return Cost{}, ErrNoRate
	}
	n, ok := NormalizerFor(m.Provider)
	if !ok {
		return Cost{}, fmt.Errorf("wallet: modelo %q (provider %q) sin normalizador registrado", modelID, m.Provider)
	}
	u, err := n.Normalize(pu)
	if err != nil {
		return Cost{}, err
	}
	return p.price(m, u), nil
}

// activeModel selecciona la entrada vigente del modelo en la fecha del
// reloj inyectado (date_effective/date_expires; nil = siempre vigente).
// false = id desconocido o ninguna tarifa vigente → ErrNoRate.
func (p *DefaultPricer) activeModel(modelID string) (Model, bool) {
	now := p.now()
	for _, m := range p.pricing.ModelsFor(modelID) {
		if m.ActiveAt(now) {
			return m, true
		}
	}
	return Model{}, false
}

func (p *DefaultPricer) price(m Model, u Usage) Cost {
	cached := u.Cached
	if cached > u.Input {
		cached = u.Input // edge: cache completo
	}
	uncached := u.Input - cached
	usd := float64(uncached)/million*m.InputPerMtok +
		float64(cached)/million*m.CacheReadRate() +
		float64(u.Output)/million*m.OutputPerMtok
	return Cost{USD: usd, CacheHit: u.Cached > 0}
}
