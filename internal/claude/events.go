package claude

import (
	"bufio"
	"encoding/json"
	"io"
	"strings"
	"time"

	"memwallet/internal/friction"
)

// ParseToolEvents extrae eventos de herramientas (tool_use / tool_result) de un
// transcript JSONL de Claude Code en modo fail-soft con límite DefaultMaxLines.
func ParseToolEvents(r io.Reader) ([]friction.ToolEvent, error) {
	return ParseToolEventsWithLimit(r, DefaultMaxLines)
}

// ParseToolEventsWithLimit permite acotar el máximo de líneas para pruebas o streams largos.
func ParseToolEventsWithLimit(r io.Reader, maxLines int) ([]friction.ToolEvent, error) {
	if maxLines <= 0 {
		maxLines = DefaultMaxLines
	}

	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64*1024), maxScanLineBytes)

	var events []friction.ToolEvent
	indexByUseID := make(map[string]int)
	lines := 0

	for scanner.Scan() {
		lines++
		if lines > maxLines {
			return nil, ErrTranscriptTooLarge
		}
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}

		var raw struct {
			Timestamp string `json:"timestamp"`
			Message   struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
			Content json.RawMessage `json:"content"`
		}
		if err := json.Unmarshal([]byte(line), &raw); err != nil {
			// Fail-soft: líneas corruptas en JSONL no abortan el análisis.
			continue
		}

		ts := parseOptionalTimestamp(raw.Timestamp)
		contentRaw := raw.Message.Content
		if len(contentRaw) == 0 {
			contentRaw = raw.Content
		}
		if len(contentRaw) == 0 || contentRaw[0] != '[' {
			continue
		}

		var blocks []struct {
			Type      string          `json:"type"`
			ID        string          `json:"id"`
			Name      string          `json:"name"`
			Input     json.RawMessage `json:"input"`
			ToolUseID string          `json:"tool_use_id"`
			IsError   bool            `json:"is_error"`
			Content   json.RawMessage `json:"content"`
		}
		if err := json.Unmarshal(contentRaw, &blocks); err != nil {
			continue
		}

		for _, b := range blocks {
			switch b.Type {
			case "tool_use":
				ev := friction.ToolEvent{
					ToolName:  strings.TrimSpace(b.Name),
					Target:    extractTargetFromInput(b.Input),
					Timestamp: ts,
				}
				if ev.ToolName == "" {
					continue
				}
				idx := len(events)
				events = append(events, ev)
				if b.ID != "" {
					indexByUseID[b.ID] = idx
				}
			case "tool_result":
				errText := ""
				if b.IsError {
					errText = extractTextContent(b.Content)
				}
				if idx, ok := indexByUseID[b.ToolUseID]; ok {
					events[idx].IsError = b.IsError
					if errText != "" {
						events[idx].ErrorText = errText
					}
					if events[idx].Timestamp.IsZero() && !ts.IsZero() {
						events[idx].Timestamp = ts
					}
				} else if b.IsError {
					events = append(events, friction.ToolEvent{
						ToolName:  "tool_result",
						IsError:   true,
						ErrorText: errText,
						Timestamp: ts,
					})
				}
			}
		}
	}

	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return events, nil
}

func parseOptionalTimestamp(s string) time.Time {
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

func extractTargetFromInput(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return ""
	}
	for _, key := range []string{"file_path", "path", "target", "command", "pattern", "query"} {
		if v, ok := m[key]; ok {
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				s = strings.TrimSpace(s)
				if len(s) > 120 {
					s = s[:120]
				}
				return s
			}
		}
	}
	return ""
}

func extractTextContent(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return strings.TrimSpace(s)
	}
	var parts []struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &parts); err == nil {
		var out []string
		for _, p := range parts {
			if t := strings.TrimSpace(p.Text); t != "" {
				out = append(out, t)
			}
		}
		return strings.Join(out, " ")
	}
	return ""
}
