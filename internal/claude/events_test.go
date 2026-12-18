package claude

import (
	"errors"
	"strings"
	"testing"
)

func TestParseToolEvents(t *testing.T) {
	jsonl := strings.Join([]string{
		`not valid json should fail soft`,
		`{"timestamp":"2026-12-18T10:00:00Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"u1","name":"Edit","input":{"file_path":"internal/store/a.go"}},{"type":"tool_use","id":"u2","name":"Bash","input":{"command":"go test ./..."}}]}}`,
		`{"timestamp":"2026-12-18T10:00:05Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"u1","is_error":false,"content":"ok"},{"type":"tool_result","tool_use_id":"u2","is_error":true,"content":[{"type":"text","text":"FAIL memwallet/internal/store"}]}]}}`,
	}, "\n")

	events, err := ParseToolEvents(strings.NewReader(jsonl))
	if err != nil {
		t.Fatalf("ParseToolEvents: %v", err)
	}
	if len(events) != 2 {
		t.Fatalf("len(events) = %d, want 2 (%+v)", len(events), events)
	}
	if events[0].ToolName != "Edit" || events[0].Target != "internal/store/a.go" || events[0].IsError {
		t.Errorf("events[0] inesperado: %+v", events[0])
	}
	if events[1].ToolName != "Bash" || !events[1].IsError || !strings.Contains(events[1].ErrorText, "FAIL") {
		t.Errorf("events[1] inesperado: %+v", events[1])
	}
}

func TestParseToolEventsWithLimit(t *testing.T) {
	_, err := ParseToolEventsWithLimit(strings.NewReader("{}\n{}\n{}\n"), 2)
	if !errors.Is(err, ErrTranscriptTooLarge) {
		t.Fatalf("err = %v, want ErrTranscriptTooLarge", err)
	}
}
