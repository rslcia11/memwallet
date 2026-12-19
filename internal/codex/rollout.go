// Package codex parsea y sincroniza sesiones rollout-*.jsonl de OpenAI Codex CLI
// evitando doble conteo mediante last_token_usage o deltas de total_token_usage.
package codex

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"
)

const (
	// DefaultMaxLines acota el máximo de líneas por rollout para proteger memoria.
	DefaultMaxLines  = 200_000
	maxScanLineBytes = 64 << 20
)

// ErrRolloutTooLarge se devuelve cuando un rollout excede el límite de líneas permitido.
var ErrRolloutTooLarge = errors.New("codex: rollout supera el límite de líneas")

// Turn representa un delta de consumo de tokens atribuible a un turno del modelo.
type Turn struct {
	Model             string
	InputTokens       int64
	CachedInputTokens int64
	OutputTokens      int64
	Timestamp         time.Time
}

// Rollout reúne la metadata y los turnos extraídos de un archivo rollout-*.jsonl.
type Rollout struct {
	SessionID string
	Cwd       string
	Model     string
	Turns     []Turn
	Skipped   int
}

type usageCounts struct {
	InputTokens       int64 `json:"input_tokens"`
	CachedInputTokens int64 `json:"cached_input_tokens"`
	OutputTokens      int64 `json:"output_tokens"`
}

// ParseRollout lee un stream JSONL de Codex CLI en modo fail-soft con límite DefaultMaxLines.
func ParseRollout(r io.Reader) (Rollout, error) {
	return ParseRolloutWithLimit(r, DefaultMaxLines)
}

// ParseRolloutWithLimit permite fijar un límite de líneas personalizado.
func ParseRolloutWithLimit(r io.Reader, maxLines int) (Rollout, error) {
	if maxLines <= 0 {
		maxLines = DefaultMaxLines
	}
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64*1024), maxScanLineBytes)

	var (
		out      Rollout
		curModel string
		prevTot  usageCounts
		hasPrev  bool
		lines    int
	)

	for scanner.Scan() {
		lines++
		if lines > maxLines {
			return Rollout{}, ErrRolloutTooLarge
		}
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var env struct {
			Timestamp string          `json:"timestamp"`
			Type      string          `json:"type"`
			Payload   json.RawMessage `json:"payload"`
		}
		if err := json.Unmarshal([]byte(line), &env); err != nil {
			out.Skipped++
			continue
		}
		ts := parseTimestamp(env.Timestamp)

		switch env.Type {
		case "session_meta":
			var meta struct {
				ID    string `json:"id"`
				Cwd   string `json:"cwd"`
				Model string `json:"model"`
			}
			if json.Unmarshal(env.Payload, &meta) == nil {
				if meta.ID != "" {
					out.SessionID = strings.TrimSpace(meta.ID)
				}
				if meta.Cwd != "" {
					out.Cwd = strings.TrimSpace(meta.Cwd)
				}
				if meta.Model != "" {
					curModel = strings.TrimSpace(meta.Model)
					if out.Model == "" {
						out.Model = curModel
					}
				}
			}
		case "turn_context":
			var tc struct {
				Cwd   string `json:"cwd"`
				Model string `json:"model"`
			}
			if json.Unmarshal(env.Payload, &tc) == nil {
				if tc.Cwd != "" && out.Cwd == "" {
					out.Cwd = strings.TrimSpace(tc.Cwd)
				}
				if tc.Model != "" {
					curModel = strings.TrimSpace(tc.Model)
					if out.Model == "" {
						out.Model = curModel
					}
				}
			}
		case "event_msg":
			var ev struct {
				Type string `json:"type"`
				Info *struct {
					LastTokenUsage  *usageCounts `json:"last_token_usage"`
					TotalTokenUsage *usageCounts `json:"total_token_usage"`
				} `json:"info"`
			}
			if err := json.Unmarshal(env.Payload, &ev); err != nil || ev.Type != "token_count" || ev.Info == nil {
				continue
			}

			var delta usageCounts
			switch {
			case ev.Info.LastTokenUsage != nil:
				delta = *ev.Info.LastTokenUsage
				if ev.Info.TotalTokenUsage != nil {
					prevTot = *ev.Info.TotalTokenUsage
					hasPrev = true
				}
			case ev.Info.TotalTokenUsage != nil:
				cur := *ev.Info.TotalTokenUsage
				if hasPrev {
					delta = usageCounts{
						InputTokens:       clampNonNeg(cur.InputTokens - prevTot.InputTokens),
						CachedInputTokens: clampNonNeg(cur.CachedInputTokens - prevTot.CachedInputTokens),
						OutputTokens:      clampNonNeg(cur.OutputTokens - prevTot.OutputTokens),
					}
				} else {
					delta = cur
				}
				prevTot = cur
				hasPrev = true
			default:
				continue
			}

			if delta.InputTokens == 0 && delta.OutputTokens == 0 && delta.CachedInputTokens == 0 {
				continue
			}
			if delta.CachedInputTokens > delta.InputTokens {
				delta.CachedInputTokens = delta.InputTokens
			}
			model := curModel
			if model == "" {
				model = out.Model
			}
			out.Turns = append(out.Turns, Turn{
				Model:             model,
				InputTokens:       delta.InputTokens,
				CachedInputTokens: delta.CachedInputTokens,
				OutputTokens:      delta.OutputTokens,
				Timestamp:         ts,
			})
		}
	}
	if err := scanner.Err(); err != nil {
		return Rollout{}, err
	}
	return out, nil
}

func clampNonNeg(v int64) int64 {
	if v < 0 {
		return 0
	}
	return v
}

func parseTimestamp(s string) time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t.UTC()
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UTC()
	}
	return time.Time{}
}
