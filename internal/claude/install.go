// install.go — instalador de hooks de CC en ~/.claude/settings.json
// (REQ-14.5): merge JSON preservando los hooks existentes (rtfm,
// session-stop, etc.) y agregando SessionEnd + allowedHttpHookUrls +
// timeout por hook de 60s (default de CC: 1.5s). Simetría con
// internal/opencode/install.go; el path de settings se resuelve en
// internal/paths (ADR-0012). BaseURL lo inyecta cmd/ con daemon.DefaultURL()
// (claude NO importa daemon).
package claude

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"memwallet/internal/paths"
)

// hookEvent es el nombre del evento de CC que instalamos (único, REQ-14.4).
const hookEvent = "SessionEnd"

// hookTimeoutSegundos es el timeout por hook (default de CC 1.5s es
// demasiado chico para parsear un transcript; REQ-14.4 exige 60s).
const hookTimeoutSegundos = 60

// InstallOptions parametriza la instalación. BaseURL es la base del daemon
// (p.ej. http://127.0.0.1:4141); SettingsPath "" → paths.ClaudeSettingsPath()
// (override MEMWALLET_CLAUDE_SETTINGS para tests).
type InstallOptions struct {
	BaseURL      string
	SettingsPath string
}

// InstallResult describe el resultado de InstallHooks.
type InstallResult struct {
	Path     string // ruta del settings.json escrito
	HookURL  string // URL del hook instalado
	Added    bool   // true si se agregó el entry SessionEnd (no existía)
	BackedUp bool   // true si se creó settings.json.bak
}

// UninstallResult describe el resultado de UninstallHooks.
type UninstallResult struct {
	Path     string // ruta del settings.json
	Restored bool   // true si se restauró el backup previo
	Removed  bool   // true si se removió el hook de memwallet (best-effort)
}

// hookURLFor construye la URL del hook SessionEnd desde la base del daemon.
func hookURLFor(baseURL string) string {
	return strings.TrimRight(baseURL, "/") + "/v1/hooks/claude/session-end"
}

// settingsPathFor resuelve el path: opción explícita o el default de paths.
func settingsPathFor(opts InstallOptions) (string, error) {
	if opts.SettingsPath != "" {
		return opts.SettingsPath, nil
	}
	return paths.ClaudeSettingsPath()
}

// sessionEndEntry es la forma del entry que agregamos al mapa de hooks:
// {"matcher": "", "hooks": [{"type":"http","url":...,"timeout":60}]}.
func sessionEndEntry(hookURL string) map[string]any {
	return map[string]any{
		"matcher": "",
		"hooks": []any{
			map[string]any{
				"type":    "http",
				"url":     hookURL,
				"timeout": hookTimeoutSegundos,
			},
		},
	}
}

// containsHookURL recorre hooks.<event>.[].hooks buscando un hook http con
// nuestra URL (dedupe idempotente, REQ-14.5).
func containsHookURL(settings map[string]any, hookURL string) bool {
	hooks, _ := settings["hooks"].(map[string]any)
	for _, rawEntries := range hooks {
		entries, ok := rawEntries.([]any)
		if !ok {
			continue
		}
		for _, rawEntry := range entries {
			entry, ok := rawEntry.(map[string]any)
			if !ok {
				continue
			}
			rawHooks, _ := entry["hooks"].([]any)
			for _, rawHook := range rawHooks {
				hook, ok := rawHook.(map[string]any)
				if !ok {
					continue
				}
				if hook["url"] == hookURL {
					return true
				}
			}
		}
	}
	return false
}

// hasAllowURL chequea si el allowlist ya contiene la base.
func hasAllowURL(settings map[string]any, baseURL string) bool {
	for _, u := range allowlist(settings) {
		if u == baseURL {
			return true
		}
	}
	return false
}

// allowlist devuelve allowedHttpHookUrls como []string (nil si no existe).
func allowlist(settings map[string]any) []string {
	raw, _ := settings["allowedHttpHookUrls"].([]any)
	out := make([]string, 0, len(raw))
	for _, v := range raw {
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// InstallHooks agrega el hook SessionEnd al settings.json de CC (REQ-14.5):
// lee el settings (ausente → {}; JSON inválido → error, NUNCA clobber),
// crea un backup .bak del estado pre-instalación SOLO si el settings aún no
// contiene nuestro URL (la instalación idempotente no pisa el backup
// original), hace merge preservando TODOS los demás hooks y escribe JSON
// indentado.
func InstallHooks(opts InstallOptions) (InstallResult, error) {
	path, err := settingsPathFor(opts)
	if err != nil {
		return InstallResult{}, err
	}
	if strings.TrimSpace(opts.BaseURL) == "" {
		return InstallResult{}, fmt.Errorf("claude: BaseURL requerido (daemon.DefaultURL())")
	}
	url := hookURLFor(opts.BaseURL)

	settings := map[string]any{}
	origBytes, readErr := os.ReadFile(path)
	exists := readErr == nil
	if readErr != nil && !os.IsNotExist(readErr) {
		return InstallResult{}, fmt.Errorf("claude: leer %s: %w", path, readErr)
	}
	if exists {
		if err := json.Unmarshal(origBytes, &settings); err != nil {
			return InstallResult{}, fmt.Errorf("claude: %s tiene JSON inválido (no se escribe nada): %w", path, err)
		}
	}

	// Backup del estado pre-instalación (solo si no contiene nuestro hook:
	// reinstalar no pisa el backup original).
	backedUp := false
	if exists && !containsHookURL(settings, url) {
		if err := os.WriteFile(path+".bak", origBytes, 0o644); err != nil {
			return InstallResult{}, fmt.Errorf("claude: backup %s: %w", path+".bak", err)
		}
		backedUp = true
	}

	// Merge (preserva todos los demás events/entries).
	added := false
	hooks, _ := settings["hooks"].(map[string]any)
	if hooks == nil {
		hooks = map[string]any{}
		settings["hooks"] = hooks
	}
	if !containsHookURL(settings, url) {
		entries, _ := hooks[hookEvent].([]any)
		entries = append(entries, sessionEndEntry(url))
		hooks[hookEvent] = entries
		added = true
	}
	if !hasAllowURL(settings, opts.BaseURL) {
		settings["allowedHttpHookUrls"] = append(allowlist(settings), opts.BaseURL)
	}

	out, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return InstallResult{}, fmt.Errorf("claude: serializar settings: %w", err)
	}
	if err := os.WriteFile(path, out, 0o644); err != nil {
		return InstallResult{}, fmt.Errorf("claude: escribir %s: %w", path, err)
	}
	return InstallResult{Path: path, HookURL: url, Added: added, BackedUp: backedUp}, nil
}

// UninstallHooks revierte la instalación (REQ-14.5): si existe el .bak lo
// restaura y lo borra (rollback limpio); sin .bak remueve SOLO nuestro
// entry de SessionEnd y nuestro URL del allowlist (best-effort, preservando
// los demás hooks).
func UninstallHooks(opts InstallOptions) (UninstallResult, error) {
	path, err := settingsPathFor(opts)
	if err != nil {
		return UninstallResult{}, err
	}
	url := hookURLFor(opts.BaseURL)

	// Rollback con backup: restaura el estado pre-instalación.
	if backup, err := os.ReadFile(path + ".bak"); err == nil {
		if err := os.WriteFile(path, backup, 0o644); err != nil {
			return UninstallResult{}, fmt.Errorf("claude: restaurar %s: %w", path, err)
		}
		if err := os.Remove(path + ".bak"); err != nil {
			return UninstallResult{}, fmt.Errorf("claude: borrar backup %s: %w", path+".bak", err)
		}
		return UninstallResult{Path: path, Restored: true}, nil
	}

	// Best-effort sin backup: remueve solo nuestro hook y allowlist.
	origBytes, readErr := os.ReadFile(path)
	if os.IsNotExist(readErr) {
		return UninstallResult{Path: path}, nil // nada que quitar
	}
	if readErr != nil {
		return UninstallResult{}, fmt.Errorf("claude: leer %s: %w", path, readErr)
	}
	settings := map[string]any{}
	if err := json.Unmarshal(origBytes, &settings); err != nil {
		return UninstallResult{}, fmt.Errorf("claude: %s tiene JSON inválido (no se escribe nada): %w", path, err)
	}

	removed := false
	if hooks, ok := settings["hooks"].(map[string]any); ok {
		rawEntries, has := hooks[hookEvent].([]any)
		if has {
			kept := make([]any, 0, len(rawEntries))
			for _, rawEntry := range rawEntries {
				if entryHasURL(rawEntry, url) {
					removed = true
					continue
				}
				kept = append(kept, rawEntry)
			}
			if len(kept) == 0 {
				delete(hooks, hookEvent)
			} else {
				hooks[hookEvent] = kept
			}
		}
	}
	if hasAllowURL(settings, opts.BaseURL) {
		var kept []any
		for _, v := range settings["allowedHttpHookUrls"].([]any) {
			if v != opts.BaseURL {
				kept = append(kept, v)
			}
		}
		if len(kept) == 0 {
			delete(settings, "allowedHttpHookUrls")
		} else {
			settings["allowedHttpHookUrls"] = kept
		}
		removed = true
	}

	if !removed {
		return UninstallResult{Path: path}, nil // no-op
	}
	out, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return UninstallResult{}, fmt.Errorf("claude: serializar settings: %w", err)
	}
	if err := os.WriteFile(path, out, 0o644); err != nil {
		return UninstallResult{}, fmt.Errorf("claude: escribir %s: %w", path, err)
	}
	return UninstallResult{Path: path, Removed: true}, nil
}

// entryHasURL chequea si un entry (mapa con "hooks") contiene nuestro URL.
func entryHasURL(raw any, url string) bool {
	entry, ok := raw.(map[string]any)
	if !ok {
		return false
	}
	hooks, ok := entry["hooks"].([]any)
	if !ok {
		return false
	}
	for _, rawHook := range hooks {
		if hook, ok := rawHook.(map[string]any); ok && hook["url"] == url {
			return true
		}
	}
	return false
}
