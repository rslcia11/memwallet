// Package connect instala de forma no destructiva e idempotente el servidor MCP
// de memwallet en clientes AI compatibles (Antigravity, Codex CLI, Cursor,
// Windsurf, Claude Code y OpenCode), preservando servidores existentes.
package connect

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
)

// Target identifica un cliente AI soportado por el conector universal.
type Target string

const (
	// TargetAntigravity registra memwallet en ~/.gemini/config/mcp_config.json
	// (con fallback al legado ~/.gemini/antigravity/mcp_config.json).
	TargetAntigravity Target = "antigravity"
	// TargetCodex registra memwallet en ~/.codex/config.toml.
	TargetCodex Target = "codex"
	// TargetCursor registra memwallet en ~/.cursor/mcp.json.
	TargetCursor Target = "cursor"
	// TargetWindsurf registra memwallet en ~/.codeium/windsurf/mcp_config.json.
	TargetWindsurf Target = "windsurf"
	// TargetClaude registra memwallet en ~/.claude.json.
	TargetClaude Target = "claude"
	// TargetOpenCode registra memwallet en ~/.config/opencode/opencode.json.
	TargetOpenCode Target = "opencode"
)

// AllTargets devuelve los 6 targets soportados en orden estable.
func AllTargets() []Target {
	return []Target{
		TargetAntigravity,
		TargetCodex,
		TargetCursor,
		TargetWindsurf,
		TargetClaude,
		TargetOpenCode,
	}
}

// ParseTarget normaliza y valida un nombre de cliente.
func ParseTarget(raw string) (Target, error) {
	t := Target(strings.ToLower(strings.TrimSpace(raw)))
	switch t {
	case TargetAntigravity, TargetCodex, TargetCursor, TargetWindsurf, TargetClaude, TargetOpenCode:
		return t, nil
	default:
		return "", fmt.Errorf("connect: cliente desconocido %q (válidos: antigravity|codex|cursor|windsurf|claude|opencode|all|print)", raw)
	}
}

// Options parametriza la instalación o preview de la entrada MCP.
type Options struct {
	Command            string
	Args               []string
	DryRun             bool
	HomeDir            string
	ConfigPathOverride string
	GOOS               string
	Getenv             func(string) string
}

// Result resume la operación realizada sobre la configuración de un cliente.
type Result struct {
	Target     Target `json:"target"`
	ConfigPath string `json:"config_path"`
	Changed    bool   `json:"changed"`
	BackedUp   bool   `json:"backed_up"`
	DryRun     bool   `json:"dry_run"`
	Preview    string `json:"preview,omitempty"`
}

// ClientStatus reporta si existe configuración del cliente y si memwallet ya figura registrado.
type ClientStatus struct {
	Target       Target `json:"target"`
	ConfigPath   string `json:"config_path"`
	ConfigExists bool   `json:"config_exists"`
	Connected    bool   `json:"connected"`
}

const serverKey = "memwallet"

func normalizeOptions(opts Options) (Options, error) {
	if strings.TrimSpace(opts.Command) == "" {
		opts.Command = "memwallet"
	}
	if len(opts.Args) == 0 {
		opts.Args = []string{"mcp-serve"}
	}
	if opts.GOOS == "" {
		opts.GOOS = runtime.GOOS
	}
	if opts.Getenv == nil {
		opts.Getenv = os.Getenv
	}
	if strings.TrimSpace(opts.HomeDir) == "" && strings.TrimSpace(opts.ConfigPathOverride) == "" {
		home := ""
		if opts.GOOS == "windows" {
			home = opts.Getenv("USERPROFILE")
		} else {
			home = opts.Getenv("HOME")
		}
		if home == "" {
			uh, err := os.UserHomeDir()
			if err != nil {
				return Options{}, fmt.Errorf("connect: resolver home: %w", err)
			}
			home = uh
		}
		opts.HomeDir = home
	}
	return opts, nil
}

// ConfigPath devuelve la ruta oficial de configuración MCP para un cliente dado.
func ConfigPath(target Target, goos string, getenv func(string) string, homeDir string) string {
	switch target {
	case TargetAntigravity:
		modernDir := filepath.Join(homeDir, ".gemini", "config")
		modern := filepath.Join(modernDir, "mcp_config.json")
		if _, err := os.Stat(modern); err == nil {
			return modern
		}
		if _, err := os.Stat(modernDir); err == nil {
			return modern
		}
		legacy := filepath.Join(homeDir, ".gemini", "antigravity", "mcp_config.json")
		if _, err := os.Stat(legacy); err == nil {
			return legacy
		}
		return modern
	case TargetCodex:
		if codexHome := strings.TrimSpace(getenv("CODEX_HOME")); codexHome != "" {
			return filepath.Join(codexHome, "config.toml")
		}
		return filepath.Join(homeDir, ".codex", "config.toml")
	case TargetCursor:
		return filepath.Join(homeDir, ".cursor", "mcp.json")
	case TargetWindsurf:
		return filepath.Join(homeDir, ".codeium", "windsurf", "mcp_config.json")
	case TargetClaude:
		return filepath.Join(homeDir, ".claude.json")
	case TargetOpenCode:
		base := filepath.Join(homeDir, ".config")
		if goos != "windows" {
			if xdg := strings.TrimSpace(getenv("XDG_CONFIG_HOME")); xdg != "" {
				base = xdg
			}
		}
		return filepath.Join(base, "opencode", "opencode.json")
	default:
		return ""
	}
}

// Connect registra memwallet de forma idempotente y no destructiva en el cliente elegido.
func Connect(target Target, opts Options) (Result, error) {
	if _, err := ParseTarget(string(target)); err != nil {
		return Result{}, err
	}
	norm, err := normalizeOptions(opts)
	if err != nil {
		return Result{}, err
	}
	cfgPath := norm.ConfigPathOverride
	if strings.TrimSpace(cfgPath) == "" {
		cfgPath = ConfigPath(target, norm.GOOS, norm.Getenv, norm.HomeDir)
	}

	if target == TargetCodex {
		return connectTOML(target, cfgPath, norm)
	}
	return connectJSON(target, cfgPath, norm)
}

func connectJSON(target Target, cfgPath string, opts Options) (Result, error) {
	res := Result{Target: target, ConfigPath: cfgPath, DryRun: opts.DryRun}

	var existing []byte
	fileExists := false
	if raw, err := os.ReadFile(cfgPath); err == nil {
		existing = raw
		fileExists = true
	} else if !os.IsNotExist(err) {
		return res, fmt.Errorf("connect: leer %s: %w", cfgPath, err)
	}

	root := map[string]any{}
	if len(strings.TrimSpace(string(existing))) > 0 {
		if err := json.Unmarshal(existing, &root); err != nil {
			return res, fmt.Errorf("connect: JSON inválido en %s: %w", cfgPath, err)
		}
	}

	sectionKey := "mcpServers"
	var desired any
	if target == TargetOpenCode {
		sectionKey = "mcp"
		cmdSlice := make([]string, 0, 1+len(opts.Args))
		cmdSlice = append(cmdSlice, opts.Command)
		cmdSlice = append(cmdSlice, opts.Args...)
		desired = map[string]any{
			"type":    "local",
			"command": cmdSlice,
			"enabled": true,
		}
	} else {
		desired = map[string]any{
			"command": opts.Command,
			"args":    opts.Args,
		}
	}

	section, _ := root[sectionKey].(map[string]any)
	if section == nil {
		section = map[string]any{}
	}

	// Comparación normalizada vía JSON para evitar falsos negativos slice []string vs []any.
	if prev, ok := section[serverKey]; ok && jsonEqual(prev, desired) {
		res.Changed = false
		return res, nil
	}

	section[serverKey] = desired
	root[sectionKey] = section

	out, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return res, fmt.Errorf("connect: serializar JSON: %w", err)
	}
	out = append(out, '\n')

	res.Changed = true
	if opts.DryRun {
		res.Preview = string(out)
		return res, nil
	}
	backedUp, err := writeFileAtomicWithBackup(cfgPath, existing, fileExists, out)
	if err != nil {
		return res, err
	}
	res.BackedUp = backedUp
	return res, nil
}

func connectTOML(target Target, cfgPath string, opts Options) (Result, error) {
	res := Result{Target: target, ConfigPath: cfgPath, DryRun: opts.DryRun}

	var existing []byte
	fileExists := false
	if raw, err := os.ReadFile(cfgPath); err == nil {
		existing = raw
		fileExists = true
	} else if !os.IsNotExist(err) {
		return res, fmt.Errorf("connect: leer %s: %w", cfgPath, err)
	}

	block := buildCodexTOMLBlock(opts.Command, opts.Args)
	updated, changed := upsertTOMLSection(string(existing), "[mcp_servers."+serverKey+"]", block)
	res.Changed = changed
	if !changed {
		return res, nil
	}
	if opts.DryRun {
		res.Preview = updated
		return res, nil
	}
	backedUp, err := writeFileAtomicWithBackup(cfgPath, existing, fileExists, []byte(updated))
	if err != nil {
		return res, err
	}
	res.BackedUp = backedUp
	return res, nil
}

func buildCodexTOMLBlock(command string, args []string) string {
	esc := func(s string) string {
		s = strings.ReplaceAll(s, `\`, `\\`)
		s = strings.ReplaceAll(s, `"`, `\"`)
		return `"` + s + `"`
	}
	quotedArgs := make([]string, len(args))
	for i, a := range args {
		quotedArgs[i] = esc(a)
	}
	return fmt.Sprintf("[mcp_servers.%s]\ncommand = %s\nargs = [%s]\n",
		serverKey, esc(command), strings.Join(quotedArgs, ", "))
}

func upsertTOMLSection(content, header, newBlock string) (string, bool) {
	norm := strings.ReplaceAll(content, "\r\n", "\n")
	if strings.TrimSpace(norm) == "" {
		return newBlock, true
	}

	lines := strings.Split(norm, "\n")
	start := -1
	end := len(lines)
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if start == -1 {
			if trimmed == header {
				start = i
			}
			continue
		}
		if strings.HasPrefix(trimmed, "[") {
			end = i
			break
		}
	}

	newBlockClean := strings.TrimRight(newBlock, "\n")
	if start >= 0 {
		existingBlock := strings.TrimSpace(strings.Join(lines[start:end], "\n"))
		if existingBlock == newBlockClean {
			return content, false
		}
		newLines := strings.Split(newBlockClean, "\n")
		if end < len(lines) {
			newLines = append(newLines, "")
		}
		rebuilt := make([]string, 0, len(lines)-(end-start)+len(newLines))
		rebuilt = append(rebuilt, lines[:start]...)
		rebuilt = append(rebuilt, newLines...)
		rebuilt = append(rebuilt, lines[end:]...)
		out := strings.Join(rebuilt, "\n")
		if !strings.HasSuffix(out, "\n") {
			out += "\n"
		}
		return out, true
	}

	trimmedContent := strings.TrimRight(norm, "\n")
	return trimmedContent + "\n\n" + newBlock, true
}

func writeFileAtomicWithBackup(path string, oldData []byte, existed bool, newData []byte) (bool, error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return false, fmt.Errorf("connect: crear %s: %w", dir, err)
	}
	backedUp := false
	if existed {
		bakPath := path + ".bak"
		if _, statErr := os.Stat(bakPath); os.IsNotExist(statErr) {
			if err := os.WriteFile(bakPath, oldData, 0o644); err != nil {
				return false, fmt.Errorf("connect: backup %s: %w", bakPath, err)
			}
			backedUp = true
		}
	}
	tmp, err := os.CreateTemp(dir, ".memwallet-connect-*.tmp")
	if err != nil {
		return backedUp, fmt.Errorf("connect: temp file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(newData); err != nil {
		_ = tmp.Close()
		return backedUp, fmt.Errorf("connect: write temp: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return backedUp, fmt.Errorf("connect: sync temp: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return backedUp, fmt.Errorf("connect: close temp: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return backedUp, fmt.Errorf("connect: rename %s: %w", path, err)
	}
	cleanup = false
	return backedUp, nil
}

func jsonEqual(a, b any) bool {
	ab, errA := json.Marshal(a)
	bb, errB := json.Marshal(b)
	if errA != nil || errB != nil {
		return reflect.DeepEqual(a, b)
	}
	var av, bv any
	if json.Unmarshal(ab, &av) != nil || json.Unmarshal(bb, &bv) != nil {
		return string(ab) == string(bb)
	}
	return reflect.DeepEqual(av, bv)
}

// RenderGenericSnippet imprime bloques listos para copiar en cualquier cliente MCP.
func RenderGenericSnippet(command string) string {
	if strings.TrimSpace(command) == "" {
		command = "memwallet"
	}
	jsonSnippet := map[string]any{
		"mcpServers": map[string]any{
			serverKey: map[string]any{
				"command": command,
				"args":    []string{"mcp-serve"},
			},
		},
	}
	jb, _ := json.MarshalIndent(jsonSnippet, "", "  ")
	return fmt.Sprintf("# JSON estándar (Antigravity, Cursor, Windsurf, Claude, Zed, Cline, etc.)\n%s\n\n# TOML (OpenAI Codex CLI — ~/.codex/config.toml)\n%s",
		string(jb), buildCodexTOMLBlock(command, []string{"mcp-serve"}))
}

// DetectAll inspecciona el estado de conexión de los 6 clientes MCP soportados.
func DetectAll(goos string, getenv func(string) string, homeDir string) []ClientStatus {
	if getenv == nil {
		getenv = os.Getenv
	}
	if goos == "" {
		goos = runtime.GOOS
	}
	if strings.TrimSpace(homeDir) == "" {
		if goos == "windows" {
			homeDir = getenv("USERPROFILE")
		} else {
			homeDir = getenv("HOME")
		}
		if homeDir == "" {
			if uh, err := os.UserHomeDir(); err == nil {
				homeDir = uh
			}
		}
	}

	statuses := make([]ClientStatus, 0, len(AllTargets()))
	for _, t := range AllTargets() {
		p := ConfigPath(t, goos, getenv, homeDir)
		raw, err := os.ReadFile(p)
		st := ClientStatus{
			Target:       t,
			ConfigPath:   p,
			ConfigExists: err == nil,
		}
		if err == nil {
			if t == TargetCodex {
				st.Connected = strings.Contains(string(raw), "[mcp_servers."+serverKey+"]")
			} else {
				var root map[string]any
				if json.Unmarshal(raw, &root) == nil {
					key := "mcpServers"
					if t == TargetOpenCode {
						key = "mcp"
					}
					if sec, ok := root[key].(map[string]any); ok {
						_, st.Connected = sec[serverKey]
					}
				}
			}
		}
		statuses = append(statuses, st)
	}
	return statuses
}
