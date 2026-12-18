package friction

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Kind identifica el tipo de señal estructural detectada en la traza de herramientas.
type Kind string

const (
	// KindRepeatedError indica el mismo error normalizado repetido N veces.
	KindRepeatedError Kind = "repeated_error"
	// KindEditRollback indica ediciones repetidas o fallidas sobre el mismo archivo objetivo.
	KindEditRollback Kind = "edit_rollback"
	// KindSearchThrashing indica secuencias largas de búsqueda/lectura sin avanzar.
	KindSearchThrashing Kind = "search_thrashing"
	// KindConsecutiveFailures indica fallos consecutivos de herramientas sin éxito intermedio.
	KindConsecutiveFailures Kind = "consecutive_failures"
)

// ToolEvent representa una invocación de herramienta y su resultado en una sesión.
type ToolEvent struct {
	ToolName  string    `json:"tool_name"`
	Target    string    `json:"target,omitempty"`
	IsError   bool      `json:"is_error,omitempty"`
	ErrorText string    `json:"error_text,omitempty"`
	Timestamp time.Time `json:"timestamp,omitempty"`
}

// Signal describe una señal específica de fricción detectada por el analizador.
type Signal struct {
	Kind      Kind   `json:"kind"`
	Count     int    `json:"count"`
	Target    string `json:"target,omitempty"`
	Signature string `json:"signature,omitempty"`
	Detail    string `json:"detail"`
}

// Episode agrupa el resultado estructurado del análisis de fricción de una traza.
type Episode struct {
	Detected      bool     `json:"detected"`
	Kind          string   `json:"kind"`
	Severity      string   `json:"severity"`
	Summary       string   `json:"summary"`
	FrictionScore float64  `json:"friction_score"`
	Resolved      bool     `json:"resolved"`
	SignalCount   int      `json:"signal_count"`
	Signals       []Signal `json:"signals"`
}

// Config define los umbrales configurables del detector de fricción.
type Config struct {
	RepeatedErrorThreshold      int
	EditRollbackThreshold       int
	SearchThrashThreshold       int
	ConsecutiveFailureThreshold int
}

// DefaultConfig devuelve los umbrales conservadores por defecto del detector.
func DefaultConfig() Config {
	return Config{
		RepeatedErrorThreshold:      3,
		EditRollbackThreshold:       3,
		SearchThrashThreshold:       4,
		ConsecutiveFailureThreshold: 3,
	}
}

// Detector analiza secuencias de ToolEvent para detectar fricción estructural.
type Detector struct {
	cfg Config
}

// New construye un Detector aplicando valores por defecto a umbrales <= 0.
func New(cfg Config) *Detector {
	def := DefaultConfig()
	if cfg.RepeatedErrorThreshold <= 0 {
		cfg.RepeatedErrorThreshold = def.RepeatedErrorThreshold
	}
	if cfg.EditRollbackThreshold <= 0 {
		cfg.EditRollbackThreshold = def.EditRollbackThreshold
	}
	if cfg.SearchThrashThreshold <= 0 {
		cfg.SearchThrashThreshold = def.SearchThrashThreshold
	}
	if cfg.ConsecutiveFailureThreshold <= 0 {
		cfg.ConsecutiveFailureThreshold = def.ConsecutiveFailureThreshold
	}
	return &Detector{cfg: cfg}
}

var (
	reWinPath  = regexp.MustCompile(`[A-Za-z]:\\[^\s:'"]+`)
	reUnixPath = regexp.MustCompile(`/(?:[A-Za-z0-9._-]+/)+[A-Za-z0-9._-]+`)
	reLineCol  = regexp.MustCompile(`:\d+(?::\d+)?`)
	reHex      = regexp.MustCompile(`0x[0-9a-fA-F]+`)
	reSpaces   = regexp.MustCompile(`\s+`)
)

// NormalizeErrorSignature canoniza un mensaje de error eliminando rutas, números
// de línea y punteros hexadecimales para agrupar errores equivalentes.
func NormalizeErrorSignature(raw string) string {
	s := strings.TrimSpace(strings.ToLower(raw))
	if s == "" {
		return ""
	}
	// Tomar primera línea significativa para evitar ruido de stack traces largos.
	if idx := strings.IndexAny(s, "\r\n"); idx >= 0 {
		s = s[:idx]
	}
	s = reWinPath.ReplaceAllString(s, "<path>")
	s = reUnixPath.ReplaceAllString(s, "<path>")
	s = reHex.ReplaceAllString(s, "<hex>")
	s = reLineCol.ReplaceAllString(s, ":<n>")
	s = reSpaces.ReplaceAllString(strings.TrimSpace(s), " ")
	if len(s) > 160 {
		s = s[:160]
	}
	return s
}

func isEditTool(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "edit", "write", "multiedit", "edit_file", "write_file", "notebookedit":
		return true
	default:
		return false
	}
}

func isSearchOrReadTool(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "grep", "glob", "read", "search", "grep_search", "find_by_name", "read_file", "list_dir":
		return true
	default:
		return false
	}
}

// Analyze inspecciona los eventos de herramientas y produce un Episode de fricción.
func (d *Detector) Analyze(events []ToolEvent) Episode {
	if len(events) == 0 {
		return Episode{Kind: "friction", Severity: "low"}
	}

	var signals []Signal

	lastErrorIdx := -1
	sawEditAfterError := false
	hasResolvedErrorCycle := false
	for i, ev := range events {
		if ev.IsError {
			lastErrorIdx = i
			sawEditAfterError = false
			continue
		}
		if lastErrorIdx >= 0 {
			if isEditTool(ev.ToolName) {
				sawEditAfterError = true
			} else if sawEditAfterError {
				hasResolvedErrorCycle = true
			}
		}
	}

	// 1. Errores repetidos por firma normalizada.
	errCounts := map[string]int{}
	errOrder := make([]string, 0)
	for _, ev := range events {
		if !ev.IsError {
			continue
		}
		sig := NormalizeErrorSignature(ev.ErrorText)
		if sig == "" {
			sig = NormalizeErrorSignature(ev.ToolName + " error")
		}
		if errCounts[sig] == 0 {
			errOrder = append(errOrder, sig)
		}
		errCounts[sig]++
	}
	errThreshold := d.cfg.RepeatedErrorThreshold
	if hasResolvedErrorCycle && errThreshold > 2 {
		errThreshold = 2
	}
	for _, sig := range errOrder {
		if c := errCounts[sig]; c >= errThreshold {
			signals = append(signals, Signal{
				Kind:      KindRepeatedError,
				Count:     c,
				Signature: sig,
				Detail:    fmt.Sprintf("error repetido %dx: %s", c, sig),
			})
		}
	}

	// 2. Rollbacks o re-ediciones excesivas sobre el mismo target.
	editCounts := map[string]int{}
	editTargets := make([]string, 0)
	for _, ev := range events {
		if !isEditTool(ev.ToolName) {
			continue
		}
		tgt := strings.TrimSpace(ev.Target)
		if tgt == "" {
			continue
		}
		if editCounts[tgt] == 0 {
			editTargets = append(editTargets, tgt)
		}
		editCounts[tgt]++
	}
	for _, tgt := range editTargets {
		if c := editCounts[tgt]; c >= d.cfg.EditRollbackThreshold {
			signals = append(signals, Signal{
				Kind:   KindEditRollback,
				Count:  c,
				Target: tgt,
				Detail: fmt.Sprintf("re-edición/rollback %dx en %s", c, tgt),
			})
		}
	}

	// 3. Search thrashing (búsquedas/lecturas consecutivas sin avanzar).
	maxSearchRun := 0
	curSearchRun := 0
	for _, ev := range events {
		if isSearchOrReadTool(ev.ToolName) && !ev.IsError {
			curSearchRun++
			if curSearchRun > maxSearchRun {
				maxSearchRun = curSearchRun
			}
		} else {
			curSearchRun = 0
		}
	}
	if maxSearchRun >= d.cfg.SearchThrashThreshold {
		signals = append(signals, Signal{
			Kind:   KindSearchThrashing,
			Count:  maxSearchRun,
			Detail: fmt.Sprintf("%d búsquedas/lecturas consecutivas sin edición", maxSearchRun),
		})
	}

	// 4. Racha de fallos consecutivos de herramientas.
	maxFailRun := 0
	curFailRun := 0
	for _, ev := range events {
		if ev.IsError {
			curFailRun++
			if curFailRun > maxFailRun {
				maxFailRun = curFailRun
			}
		} else {
			curFailRun = 0
		}
	}
	if maxFailRun >= d.cfg.ConsecutiveFailureThreshold {
		signals = append(signals, Signal{
			Kind:   KindConsecutiveFailures,
			Count:  maxFailRun,
			Detail: fmt.Sprintf("%d fallos consecutivos de herramientas", maxFailRun),
		})
	}

	if len(signals) == 0 {
		return Episode{
			Detected: false,
			Kind:     "friction",
			Severity: "low",
			Signals:  nil,
		}
	}

	totalCount := 0
	distinctKinds := map[Kind]bool{}
	maxSingle := 0
	score := 0.0
	details := make([]string, 0, len(signals))
	for _, s := range signals {
		totalCount += s.Count
		distinctKinds[s.Kind] = true
		if s.Count > maxSingle {
			maxSingle = s.Count
		}
		switch s.Kind {
		case KindRepeatedError:
			score += float64(s.Count)
		case KindEditRollback, KindConsecutiveFailures:
			score += 0.75 * float64(s.Count)
		case KindSearchThrashing:
			score += 0.5 * float64(s.Count)
		default:
			score += 0.5 * float64(s.Count)
		}
		details = append(details, s.Detail)
	}
	sort.SliceStable(signals, func(i, j int) bool {
		return signals[i].Kind < signals[j].Kind
	})

	severity := "medium"
	if len(distinctKinds) >= 2 || maxSingle >= 5 || totalCount >= 7 {
		severity = "high"
	}
	resolved := lastErrorIdx >= 0 && len(events)-1 > lastErrorIdx

	return Episode{
		Detected:      true,
		Kind:          "friction",
		Severity:      severity,
		Summary:       strings.Join(details, "; "),
		FrictionScore: score,
		Resolved:      resolved,
		SignalCount:   len(signals),
		Signals:       signals,
	}
}
