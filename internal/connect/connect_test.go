package connect

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConnectJSON_PreserveBackupIdempotentAndDryRun(t *testing.T) {
	home := t.TempDir()
	cfgPath := ConfigPath(TargetAntigravity, "windows", func(string) string { return "" }, home)
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	initial := `{"mcpServers":{"engram":{"command":"engram","args":["mcp"]},"context7":{"command":"npx"}}}`
	if err := os.WriteFile(cfgPath, []byte(initial), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	// Dry-run no modifica nada.
	dry, err := Connect(TargetAntigravity, Options{HomeDir: home, DryRun: true, Command: "memwallet"})
	if err != nil || !dry.Changed || !strings.Contains(dry.Preview, `"memwallet"`) {
		t.Fatalf("dry-run inesperado: (%+v, %v)", dry, err)
	}
	if _, err := os.Stat(cfgPath + ".bak"); !os.IsNotExist(err) {
		t.Fatal("dry-run no debía crear .bak")
	}

	// Primera corrida crea .bak y preserva engram/context7.
	res1, err := Connect(TargetAntigravity, Options{HomeDir: home, Command: "memwallet"})
	if err != nil || !res1.Changed || !res1.BackedUp {
		t.Fatalf("res1 inesperado: (%+v, %v)", res1, err)
	}
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	var parsed struct {
		MCPServers map[string]any `json:"mcpServers"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	for _, want := range []string{"engram", "context7", "memwallet"} {
		if _, ok := parsed.MCPServers[want]; !ok {
			t.Errorf("falta server %q tras merge: %+v", want, parsed.MCPServers)
		}
	}

	// Segunda corrida es 100% idempotente.
	res2, err := Connect(TargetAntigravity, Options{HomeDir: home, Command: "memwallet"})
	if err != nil || res2.Changed {
		t.Fatalf("segunda corrida debía ser idempotente: (%+v, %v)", res2, err)
	}
}

func TestConnectOpenCodeAndCodexTOML(t *testing.T) {
	home := t.TempDir()

	// OpenCode usa clave mcp con command array.
	ocRes, err := Connect(TargetOpenCode, Options{HomeDir: home, GOOS: "linux", Getenv: func(string) string { return "" }, Command: "memwallet"})
	if err != nil || !ocRes.Changed {
		t.Fatalf("OpenCode connect: (%+v, %v)", ocRes, err)
	}
	ocRaw, _ := os.ReadFile(ocRes.ConfigPath)
	if !strings.Contains(string(ocRaw), `"mcp"`) || !strings.Contains(string(ocRaw), `"local"`) {
		t.Fatalf("formato OpenCode inesperado: %s", ocRaw)
	}

	// Codex TOML preserva claves previas y otros mcp_servers sin duplicar.
	codexPath := ConfigPath(TargetCodex, "windows", func(string) string { return "" }, home)
	if err := os.MkdirAll(filepath.Dir(codexPath), 0o755); err != nil {
		t.Fatalf("MkdirAll codex: %v", err)
	}
	initialTOML := "model = \"gpt-5\"\n\n[mcp_servers.other]\ncommand = \"other-mcp\"\nargs = [\"serve\"]\n"
	if err := os.WriteFile(codexPath, []byte(initialTOML), 0o644); err != nil {
		t.Fatalf("WriteFile codex: %v", err)
	}

	c1, err := Connect(TargetCodex, Options{HomeDir: home, Getenv: func(string) string { return "" }, Command: `C:\bin\memwallet.exe`})
	if err != nil || !c1.Changed || !c1.BackedUp {
		t.Fatalf("Codex connect 1: (%+v, %v)", c1, err)
	}
	gotTOML, _ := os.ReadFile(codexPath)
	if !strings.Contains(string(gotTOML), `model = "gpt-5"`) ||
		!strings.Contains(string(gotTOML), `[mcp_servers.other]`) ||
		!strings.Contains(string(gotTOML), `[mcp_servers.memwallet]`) {
		t.Fatalf("TOML merge perdió contenido:\n%s", gotTOML)
	}

	c2, err := Connect(TargetCodex, Options{HomeDir: home, Getenv: func(string) string { return "" }, Command: `C:\bin\memwallet.exe`})
	if err != nil || c2.Changed {
		t.Fatalf("Codex connect 2 debía ser idempotente: (%+v, %v)", c2, err)
	}

	statuses := DetectAll("linux", func(string) string { return "" }, home)
	connected := 0
	for _, st := range statuses {
		if st.Connected {
			connected++
		}
	}
	if connected != 2 {
		t.Fatalf("esperaba 2 clientes conectados (opencode + codex), got %d (%+v)", connected, statuses)
	}

	snippet := RenderGenericSnippet("memwallet")
	if !strings.Contains(snippet, "mcpServers") || !strings.Contains(snippet, "[mcp_servers.memwallet]") {
		t.Fatalf("snippet genérico incompleto:\n%s", snippet)
	}
}

func TestConfigPathAntigravityModernVsLegacy(t *testing.T) {
	home := t.TempDir()
	getenv := func(string) string { return "" }

	// Sin ninguno → ruta moderna ~/.gemini/config/mcp_config.json.
	modern := filepath.Join(home, ".gemini", "config", "mcp_config.json")
	if got := ConfigPath(TargetAntigravity, "windows", getenv, home); got != modern {
		t.Fatalf("sin dirs: got %q, want %q", got, modern)
	}

	// Solo archivo legado → fallback a ~/.gemini/antigravity/mcp_config.json.
	legacy := filepath.Join(home, ".gemini", "antigravity", "mcp_config.json")
	if err := os.MkdirAll(filepath.Dir(legacy), 0o755); err != nil {
		t.Fatalf("MkdirAll legacy: %v", err)
	}
	if err := os.WriteFile(legacy, []byte(`{"mcpServers":{}}`), 0o644); err != nil {
		t.Fatalf("WriteFile legacy: %v", err)
	}
	if got := ConfigPath(TargetAntigravity, "windows", getenv, home); got != legacy {
		t.Fatalf("solo legado: got %q, want %q", got, legacy)
	}

	// Cuando existe ~/.gemini/config/ → prevalece la ruta moderna.
	if err := os.MkdirAll(filepath.Dir(modern), 0o755); err != nil {
		t.Fatalf("MkdirAll modern: %v", err)
	}
	if got := ConfigPath(TargetAntigravity, "windows", getenv, home); got != modern {
		t.Fatalf("modern dir presente: got %q, want %q", got, modern)
	}
}
