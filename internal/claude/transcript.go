// Package claude implementa el dominio "Claude Code" de memwallet
// (RF-14): parser de transcripts JSONL (REQ-14.1), sync a repos vía
// interfaces chicas (D3) e instalador de hooks en settings.json
// (REQ-14.5). Es el homólogo de internal/opencode (shim + installer).
package claude

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// transcript.go — parser de transcripts de Claude Code (REQ-14.1). Puro
// stdlib, sin estado: main + subagentes (`<session>/subagents/agent-*.jsonl`)
// se parsean y se acumulan en una sola Transcript. Cada línea es un evento
// JSONL; solo las `type=="assistant"` con `message.usage` generan turno.

// DefaultMaxLines es el límite de líneas por archivo de transcript (D4):
// superarlo aborta con ErrTranscriptTooLarge. El hook responde 204 igual
// (best-effort R4: la sesión de CC nunca se rompe).
const DefaultMaxLines = 200_000

// maxScanLineBytes es el buffer máximo por línea: un transcript JSONL puede
// tener líneas de varios MB (contenido completo del mensaje). bufio.Scanner
// corta en 64KB por defecto → se sube el límite.
const maxScanLineBytes = 64 << 20 // 64 MB

// ErrTranscriptTooLarge se devuelve cuando un transcript supera el límite
// de líneas (REQ-14.1). Tipificado: el hook loguea y responde 204 (no-crash).
var ErrTranscriptTooLarge = errors.New("claude: transcript supera el límite de líneas")

// Turn es un turno assistant contabilizable: usage CRUDO del transcript
// (la normalización anthropic la hace el syncer, wallet.NormalizerFor).
// Timestamp es el timestamp REAL del evento (G1, T-4): parse RFC3339Nano
// de la línea; zero si no viene o es inválido (aditivo, retrocompatible).
type Turn struct {
	RequestID                string
	Model                    string
	Timestamp                time.Time
	InputTokens              int
	OutputTokens             int
	CacheReadInputTokens     int
	CacheCreationInputTokens int
}

// Transcript es el resultado del parseo (main + subagentes): turnos en
// orden de aparición, frecuencia de modelos y líneas descartadas. Cwd es
// la raíz del proyecto según la línea `subtype:"init"` (D9, T-4); no
// aplica el filtro memory/ (esa responsabilidad es del probe, D2).
type Transcript struct {
	SessionID string
	Cwd       string
	Turns     []Turn
	ModelFreq map[string]int
	Skipped   int // corruptas + duplicadas + <synthetic>
}

// parseState acumula el parseo compartido entre main y subagentes: el
// dedupe por requestId/message.id es GLOBAL (requestIds disjuntos).
type parseState struct {
	tr   *Transcript
	seen map[string]bool
}

// ParseTranscript parsea el transcript principal + subagentes con el
// límite por defecto (DefaultMaxLines).
func ParseTranscript(path string) (Transcript, error) {
	return ParseTranscriptWithLimit(path, DefaultMaxLines)
}

// ParseTranscriptWithLimit parsea con un límite de líneas inyectado (los
// tests lo bajan). Aborta con ErrTranscriptTooLarge si algún archivo
// supera el límite. Devuelve el Transcript parcial junto al error (para
// que el hook pueda loguear cuánto alcanzó a leer).
func ParseTranscriptWithLimit(path string, maxLines int) (Transcript, error) {
	tr := Transcript{
		SessionID: strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)),
		ModelFreq: map[string]int{},
	}
	if maxLines <= 0 {
		return tr, fmt.Errorf("claude: maxLines %d inválido (debe ser > 0)", maxLines)
	}
	st := &parseState{tr: &tr, seen: map[string]bool{}}

	if err := parseFile(path, maxLines, st); err != nil {
		return tr, err
	}
	// Subagentes (REQ-14.1): <dir>/subagents/agent-*.jsonl. El glob no
	// falla si el directorio no existe (sin matches → sin subagentes).
	subagents, _ := filepath.Glob(filepath.Join(filepath.Dir(path), "subagents", "agent-*.jsonl"))
	for _, sp := range subagents {
		if err := parseFile(sp, maxLines, st); err != nil {
			return tr, err
		}
	}
	return tr, nil
}

// parseFile scannea UN archivo JSONL línea por línea, respetando el límite
// y degradando sin crash las líneas malformadas (REQ-14.1). Un error de
// scan (p.ej. línea sobre el buffer) corta el archivo y se cuenta como
// descartada: se conserva lo ya parseado.
func parseFile(path string, maxLines int, st *parseState) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("claude: abrir transcript %s: %w", path, err)
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), maxScanLineBytes)

	n := 0
	for sc.Scan() {
		n++
		if n > maxLines {
			return ErrTranscriptTooLarge
		}
		st.parseLine(sc.Bytes())
	}
	if err := sc.Err(); err != nil {
		st.tr.Skipped++ // scan abortado: línea gigante o IO raro
	}
	return nil
}

// transcriptLine es la estructura mínima de un evento JSONL de CC.
// Timestamp/Cwd son aditivos (T-4): el primero alimenta Turn.Timestamp,
// el segundo la raíz del proyecto desde la línea init (D9).
type transcriptLine struct {
	Type      string            `json:"type"`
	Subtype   string            `json:"subtype"`
	RequestID string            `json:"requestId"`
	Timestamp string            `json:"timestamp"`
	Cwd       string            `json:"cwd"`
	Message   transcriptMessage `json:"message"`
}

type transcriptMessage struct {
	ID    string           `json:"id"`
	Model string           `json:"model"`
	Usage *transcriptUsage `json:"usage"`
}

type transcriptUsage struct {
	InputTokens              int `json:"input_tokens"`
	OutputTokens             int `json:"output_tokens"`
	CacheReadInputTokens     int `json:"cache_read_input_tokens"`
	CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
}

// parseTurnTimestamp parsea el timestamp RFC3339Nano del evento; inválido
// o ausente → zero (G1, aditivo: los fixtures viejos no lo tienen).
func parseTurnTimestamp(s string) time.Time {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}
	}
	return t
}

// parseLine procesa UNA línea: filtra, deduplica y acumula (REQ-14.1).
// Las líneas que no generan turno (no-assistant, sin usage) se ignoran;
// corruptas/duplicadas/<synthetic> cuentan en Skipped.
func (st *parseState) parseLine(b []byte) {
	var line transcriptLine
	if err := json.Unmarshal(b, &line); err != nil {
		st.tr.Skipped++ // corrupta → skip (REQ-14.1)
		return
	}
	// El cwd del proyecto se toma de la línea de init (D9): el primer
	// `subtype:"init"` con cwd no vacío gana.
	if line.Type == "system" && line.Subtype == "init" && st.tr.Cwd == "" && line.Cwd != "" {
		st.tr.Cwd = line.Cwd
	}
	if line.Type != "assistant" || line.Message.Usage == nil {
		return // sin usage no genera turno
	}
	if line.Message.Model == "<synthetic>" {
		st.tr.Skipped++
		return
	}

	// Dedupe por requestId (fallback message.id); key vacía = sin dedupe
	// (cada línea cuenta, caso degenerado de transcripts reales).
	key := line.RequestID
	if key == "" {
		key = line.Message.ID
	}
	if key != "" {
		if st.seen[key] {
			st.tr.Skipped++
			return
		}
		st.seen[key] = true
	}

	u := line.Message.Usage
	st.tr.Turns = append(st.tr.Turns, Turn{
		RequestID:                key,
		Model:                    line.Message.Model,
		Timestamp:                parseTurnTimestamp(line.Timestamp),
		InputTokens:              u.InputTokens,
		OutputTokens:             u.OutputTokens,
		CacheReadInputTokens:     u.CacheReadInputTokens,
		CacheCreationInputTokens: u.CacheCreationInputTokens,
	})
	st.tr.ModelFreq[line.Message.Model]++
}

// DominantModel devuelve el modelo más frecuente no-synthetic del
// transcript (D2): robusto a subagent overrides (turnos minoritarios).
// "" si no hay turnos (el syncer no crea sesión en ese caso).
func (tr Transcript) DominantModel() string {
	var best string
	max := 0
	for m, n := range tr.ModelFreq {
		if m == "<synthetic>" {
			continue
		}
		if n > max {
			best, max = m, n
		}
	}
	return best
}
