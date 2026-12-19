package doctor

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

type fakeFileInfo struct{ size int64 }

func (f fakeFileInfo) Name() string       { return "file" }
func (f fakeFileInfo) Size() int64        { return f.size }
func (f fakeFileInfo) Mode() os.FileMode  { return 0o644 }
func (f fakeFileInfo) ModTime() time.Time { return time.Time{} }
func (f fakeFileInfo) IsDir() bool        { return false }
func (f fakeFileInfo) Sys() any           { return nil }

func TestDoctorRun_HealthyAndNoSecretLeak(t *testing.T) {
	const secret = "super-secret-api-key-123456"
	rep := Run(context.Background(), Deps{
		HealthCheck: func(context.Context) (string, error) { return "1.0.0", nil },
		Getenv: func(k string) string {
			switch k {
			case "MEMWALLET_LLM_URL":
				return "http://127.0.0.1:11434/v1"
			case "MEMWALLET_LLM_MODEL":
				return "qwen2.5-coder"
			case "MEMWALLET_LLM_API_KEY":
				return secret
			default:
				return ""
			}
		},
		DBPath:      func() (string, error) { return `C:\u\.memwallet\memwallet.db`, nil },
		OpenCodeDir: func() (string, error) { return `C:\u\.config\opencode\plugins`, nil },
		ClaudePath:  func() (string, error) { return `C:\u\.claude\settings.json`, nil },
		Stat:        func(string) (os.FileInfo, error) { return fakeFileInfo{size: 4096}, nil },
		ReadFile: func(string) ([]byte, error) {
			return []byte(`{"hooks":{"SessionEnd":[{"hooks":[{"type":"http","url":"http://127.0.0.1:4141/v1/hooks/claude/session-end"}]}]}}`), nil
		},
	})
	if rep.Fail != 0 || rep.Warn != 0 || rep.OK != 6 {
		t.Fatalf("report inesperado: %+v", rep)
	}
	plain := Render(rep)
	if strings.Contains(plain, secret) {
		t.Fatalf("Render filtró API key: %s", plain)
	}
	rawJSON, err := json.Marshal(rep)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if strings.Contains(string(rawJSON), secret) {
		t.Fatalf("JSON filtró API key: %s", rawJSON)
	}
	if !strings.Contains(plain, "api_key_set=true") {
		t.Fatalf("esperaba api_key_set=true en output: %s", plain)
	}
}

func TestDoctorRun_MissingIntegrationsAndPartialLLM(t *testing.T) {
	rep := Run(context.Background(), Deps{
		HealthCheck: func(context.Context) (string, error) { return "", errors.New("connection refused") },
		Getenv: func(k string) string {
			switch k {
			case "MEMWALLET_LLM_URL":
				return "http://127.0.0.1:11434/v1"
			case "MEMWALLET_DISABLED":
				return "1"
			default:
				return ""
			}
		},
		DBPath:      func() (string, error) { return `C:\missing.db`, nil },
		OpenCodeDir: func() (string, error) { return `C:\missing\plugins`, nil },
		ClaudePath:  func() (string, error) { return `C:\missing\settings.json`, nil },
		Stat:        func(string) (os.FileInfo, error) { return nil, os.ErrNotExist },
		ReadFile:    func(string) ([]byte, error) { return nil, os.ErrNotExist },
	})
	if rep.Fail != 0 || rep.Warn != 6 {
		t.Fatalf("esperaba 0 fail y 6 warn: %+v", rep)
	}
	rendered := Render(rep)
	if !strings.Contains(rendered, "memwallet daemon") || !strings.Contains(rendered, "memwallet hooks install") {
		t.Fatalf("faltan hints accionables: %s", rendered)
	}
}

func TestDoctorRun_MCPClientsStatus(t *testing.T) {
	rep := Run(context.Background(), Deps{
		MCPStatus: func() ([]string, []string) {
			return []string{"antigravity", "codex"}, []string{"antigravity", "codex", "windsurf"}
		},
	})
	found := false
	for _, c := range rep.Checks {
		if c.Name == "mcp_clients" && c.Status == StatusOK && strings.Contains(c.Detail, "antigravity, codex") {
			found = true
		}
	}
	if !found {
		t.Fatalf("check mcp_clients inesperado: %+v", rep.Checks)
	}
}
