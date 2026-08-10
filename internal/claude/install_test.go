package claude

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// install_test.go — instalador de hooks en ~/.claude/settings.json
// (REQ-14.5): merge JSON preservando hooks existentes, backup antes de
// escribir, uninstall con rollback. Los tests usan SettingsPath explícito
// a un dir temporal (NUNCA tocan el settings real del usuario).

const testBaseURL = "http://127.0.0.1:4141"

const origSettings = `{
  "hooks": {
    "rtfm": [
      { "matcher": "", "hooks": [{ "type": "http", "url": "https://rtfm.dev/hook", "timeout": 30 }] }
    ],
    "session-stop": [
      { "matcher": "", "hooks": [{ "type": "http", "url": "https://otro.dev/stop", "timeout": 30 }] }
    ]
  }
}`

// readSettings lee y parsea el settings como map para inspeccionar el merge.
func readSettings(t *testing.T, path string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile(%s) error = %v", path, err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("settings resultante no es JSON: %v\n%s", err, data)
	}
	return m
}

// installedSessionEndHook devuelve el primer hook http del entry SessionEnd,
// o falla el test si no existe.
func installedSessionEndHook(t *testing.T, m map[string]any) map[string]any {
	t.Helper()
	hooks, ok := m["hooks"].(map[string]any)
	if !ok {
		t.Fatal("settings sin hooks")
	}
	se, ok := hooks["SessionEnd"].([]any)
	if !ok {
		t.Fatal("settings sin hooks.SessionEnd")
	}
	entry, ok := se[0].(map[string]any)
	if !ok {
		t.Fatal("SessionEnd[0] no es un objeto")
	}
	entries, ok := entry["hooks"].([]any)
	if !ok || len(entries) == 0 {
		t.Fatal("SessionEnd[0].hooks vacío")
	}
	hook, ok := entries[0].(map[string]any)
	if !ok {
		t.Fatal("SessionEnd hook no es un objeto")
	}
	return hook
}

func TestInstallHooksRequisitos(t *testing.T) {
	t.Run("merge preserva hooks existentes y agrega SessionEnd", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "settings.json")
		if err := os.WriteFile(path, []byte(origSettings), 0o644); err != nil {
			t.Fatalf("WriteFile error = %v", err)
		}

		res, err := InstallHooks(InstallOptions{BaseURL: testBaseURL, SettingsPath: path})
		if err != nil {
			t.Fatalf("InstallHooks() error = %v", err)
		}
		if !res.Added || !res.BackedUp {
			t.Errorf("result = %+v, want Added+BackedUp", res)
		}
		if res.Path != path || res.HookURL != testBaseURL+"/v1/hooks/claude/session-end" {
			t.Errorf("path/hookURL = %s/%s", res.Path, res.HookURL)
		}

		m := readSettings(t, path)
		// Hooks preexistentes preservados (REQ-14.5).
		hooks := m["hooks"].(map[string]any)
		if _, ok := hooks["rtfm"]; !ok {
			t.Error("hooks.rtfm se perdió en el merge")
		}
		if _, ok := hooks["session-stop"]; !ok {
			t.Error("hooks.session-stop se perdió en el merge")
		}
		// SessionEnd con nuestro URL + timeout 60.
		hook := installedSessionEndHook(t, m)
		if hook["type"] != "http" {
			t.Errorf("hook.type = %v, want http", hook["type"])
		}
		if hook["url"] != testBaseURL+"/v1/hooks/claude/session-end" {
			t.Errorf("hook.url = %v", hook["url"])
		}
		if hook["timeout"] != float64(60) {
			t.Errorf("hook.timeout = %v, want 60", hook["timeout"])
		}
		// Allowlist.
		allow, ok := m["allowedHttpHookUrls"].([]any)
		if !ok || len(allow) != 1 || allow[0] != testBaseURL {
			t.Errorf("allowedHttpHookUrls = %v, want [%s]", allow, testBaseURL)
		}
	})

	t.Run("instalación sobre settings ausente → crea y no respalda vacío", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "settings.json")

		res, err := InstallHooks(InstallOptions{BaseURL: testBaseURL, SettingsPath: path})
		if err != nil {
			t.Fatalf("InstallHooks() error = %v", err)
		}
		if !res.Added || res.BackedUp {
			t.Errorf("result = %+v, want Added, sin BackedUp (no había nada previo)", res)
		}
		if _, err := os.Stat(path + ".bak"); !os.IsNotExist(err) {
			t.Errorf(".bak no debería existir (instalación desde cero), stat err = %v", err)
		}
		m := readSettings(t, path)
		if hook := installedSessionEndHook(t, m); hook["timeout"] != float64(60) {
			t.Errorf("hook.timeout = %v, want 60", hook["timeout"])
		}
	})

	t.Run("idempotente: segunda instalación no duplica ni pisa el backup", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "settings.json")
		if err := os.WriteFile(path, []byte(origSettings), 0o644); err != nil {
			t.Fatalf("WriteFile error = %v", err)
		}

		res1, err := InstallHooks(InstallOptions{BaseURL: testBaseURL, SettingsPath: path})
		if err != nil {
			t.Fatalf("InstallHooks() #1 error = %v", err)
		}
		if !res1.BackedUp {
			t.Fatal("primera instalación debería respaldar")
		}
		backup, err := os.ReadFile(path + ".bak")
		if err != nil {
			t.Fatalf("ReadFile(.bak) error = %v", err)
		}
		if string(backup) != origSettings {
			t.Errorf(".bak = %s, want original", backup)
		}

		res2, err := InstallHooks(InstallOptions{BaseURL: testBaseURL, SettingsPath: path})
		if err != nil {
			t.Fatalf("InstallHooks() #2 error = %v", err)
		}
		if res2.Added || res2.BackedUp {
			t.Errorf("result #2 = %+v, want sin Added ni BackedUp (idempotente)", res2)
		}
		// El backup NO se pisa con el estado instalado.
		backup2, err := os.ReadFile(path + ".bak")
		if err != nil {
			t.Fatalf("ReadFile(.bak) #2 error = %v", err)
		}
		if string(backup2) != origSettings {
			t.Error("el .bak fue pisado por la instalación idempotente")
		}

		m := readSettings(t, path)
		hooks := m["hooks"].(map[string]any)
		if len(hooks["SessionEnd"].([]any)) != 1 {
			t.Errorf("SessionEnd tiene %v entries, want 1 (dedupe)", hooks["SessionEnd"])
		}
		if len(m["allowedHttpHookUrls"].([]any)) != 1 {
			t.Errorf("allowedHttpHookUrls = %v, want 1", m["allowedHttpHookUrls"])
		}
	})

	t.Run("settings JSON inválido → error sin clobber", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "settings.json")
		broken := "no es json {{{"
		if err := os.WriteFile(path, []byte(broken), 0o644); err != nil {
			t.Fatalf("WriteFile error = %v", err)
		}

		if _, err := InstallHooks(InstallOptions{BaseURL: testBaseURL, SettingsPath: path}); err == nil {
			t.Fatal("InstallHooks(JSON inválido) = nil error, want error")
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("ReadFile error = %v", err)
		}
		if string(data) != broken {
			t.Errorf("settings fue clobberado: %q, want %q", data, broken)
		}
		if _, err := os.Stat(path + ".bak"); !os.IsNotExist(err) {
			t.Error(".bak no debería crearse con JSON inválido")
		}
	})
}

func TestUninstallHooksRequisitos(t *testing.T) {
	t.Run("uninstall restaura el backup y borra el .bak", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "settings.json")
		if err := os.WriteFile(path, []byte(origSettings), 0o644); err != nil {
			t.Fatalf("WriteFile error = %v", err)
		}
		if _, err := InstallHooks(InstallOptions{BaseURL: testBaseURL, SettingsPath: path}); err != nil {
			t.Fatalf("InstallHooks() error = %v", err)
		}

		res, err := UninstallHooks(InstallOptions{BaseURL: testBaseURL, SettingsPath: path})
		if err != nil {
			t.Fatalf("UninstallHooks() error = %v", err)
		}
		if !res.Restored {
			t.Errorf("result = %+v, want Restored", res)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("ReadFile error = %v", err)
		}
		if strings.TrimSpace(string(data)) != strings.TrimSpace(origSettings) {
			t.Errorf("settings restaurado:\n%s\nwant:\n%s", data, origSettings)
		}
		if _, err := os.Stat(path + ".bak"); !os.IsNotExist(err) {
			t.Error(".bak debería borrarse tras restaurar")
		}
	})

	t.Run("uninstall sin backup → best-effort, preserva el resto", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "settings.json")
		if err := os.WriteFile(path, []byte(origSettings), 0o644); err != nil {
			t.Fatalf("WriteFile error = %v", err)
		}
		if _, err := InstallHooks(InstallOptions{BaseURL: testBaseURL, SettingsPath: path}); err != nil {
			t.Fatalf("InstallHooks() error = %v", err)
		}
		// Simular pérdida del backup (instalación manual previa).
		if err := os.Remove(path + ".bak"); err != nil {
			t.Fatalf("Remove(.bak) error = %v", err)
		}

		res, err := UninstallHooks(InstallOptions{BaseURL: testBaseURL, SettingsPath: path})
		if err != nil {
			t.Fatalf("UninstallHooks() error = %v", err)
		}
		if res.Restored || !res.Removed {
			t.Errorf("result = %+v, want Removed sin Restored", res)
		}

		m := readSettings(t, path)
		hooks := m["hooks"].(map[string]any)
		if _, ok := hooks["SessionEnd"]; ok {
			t.Error("SessionEnd debería removerse sin backup")
		}
		if _, ok := hooks["rtfm"]; !ok {
			t.Error("hooks.rtfm se perdió en el best-effort")
		}
		if _, ok := hooks["session-stop"]; !ok {
			t.Error("hooks.session-stop se perdió en el best-effort")
		}
		if _, ok := m["allowedHttpHookUrls"]; ok {
			t.Error("allowedHttpHookUrls debería removerse")
		}
	})

	t.Run("uninstall sobre settings sin nuestro hook → no-op sin error", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "settings.json")
		if err := os.WriteFile(path, []byte(origSettings), 0o644); err != nil {
			t.Fatalf("WriteFile error = %v", err)
		}

		res, err := UninstallHooks(InstallOptions{BaseURL: testBaseURL, SettingsPath: path})
		if err != nil {
			t.Fatalf("UninstallHooks() error = %v", err)
		}
		if res.Restored || res.Removed {
			t.Errorf("result = %+v, want no-op", res)
		}
	})
}
