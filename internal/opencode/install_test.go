package opencode

import (
	"os"
	"path/filepath"
	"testing"
)

// TestPluginsDirOverride verifica el override por env (tests/custom).
func TestPluginsDirOverride(t *testing.T) {
	got, err := pluginsDirFor("windows",
		func(k string) string {
			if k == EnvPluginsDir {
				return "/custom/plugins"
			}
			return ""
		},
		func() (string, error) { return "/home/user", nil })
	if err != nil {
		t.Fatalf("pluginsDirFor error = %v", err)
	}
	if got != "/custom/plugins" {
		t.Fatalf("pluginsDirFor = %q, esperaba %q", got, "/custom/plugins")
	}
}

// TestPluginsDirFallbacks verifica la resolución por SO (tabla, patrón
// ADR-0012): Windows usa %USERPROFILE%/.config; Unix respeta
// XDG_CONFIG_HOME cuando está seteado.
func TestPluginsDirFallbacks(t *testing.T) {
	home := func() (string, error) { return "/home/user", nil }
	cases := []struct {
		name   string
		goos   string
		getenv func(string) string
		want   string
	}{
		{
			name:   "windows usa home/.config",
			goos:   "windows",
			getenv: func(string) string { return "" },
			want:   filepath.Join("/home/user", ".config", "opencode", "plugins"),
		},
		{
			name:   "unix sin XDG usa home/.config",
			goos:   "linux",
			getenv: func(string) string { return "" },
			want:   filepath.Join("/home/user", ".config", "opencode", "plugins"),
		},
		{
			name: "unix con XDG_CONFIG_HOME lo respeta",
			goos: "linux",
			getenv: func(k string) string {
				if k == "XDG_CONFIG_HOME" {
					return "/xdg"
				}
				return ""
			},
			want: filepath.Join("/xdg", "opencode", "plugins"),
		},
		{
			name: "override gana siempre",
			goos: "windows",
			getenv: func(k string) string {
				if k == EnvPluginsDir {
					return "/custom"
				}
				return ""
			},
			want: "/custom",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := pluginsDirFor(tc.goos, tc.getenv, home)
			if err != nil {
				t.Fatalf("pluginsDirFor error = %v", err)
			}
			if got != tc.want {
				t.Fatalf("pluginsDirFor = %q, esperaba %q", got, tc.want)
			}
		})
	}
}

// TestInstallOpenCodePlugin verifica la instalación completa (T-21): el
// shim embebido se copia al dir de plugins con el nombre documentado.
func TestInstallOpenCodePlugin(t *testing.T) {
	// Subdirectorio que NO existe: la instalación debe crearlo
	// (CreatedDir=true).
	dir := filepath.Join(t.TempDir(), "plugins")
	t.Setenv(EnvPluginsDir, dir)

	res, err := InstallOpenCodePlugin()
	if err != nil {
		t.Fatalf("InstallOpenCodePlugin() error = %v", err)
	}
	if !res.CreatedDir {
		t.Error("CreatedDir = false, esperaba true (el dir no existía)")
	}
	if filepath.Base(res.PluginPath) != installedPluginName {
		t.Errorf("archivo instalado = %q, esperaba %q", filepath.Base(res.PluginPath), installedPluginName)
	}
	b, err := os.ReadFile(res.PluginPath)
	if err != nil {
		t.Fatalf("leer plugin instalado: %v", err)
	}
	if string(b) != ShimSource() {
		t.Error("el contenido instalado NO es el shim embebido (fuente de verdad)")
	}

	// Idempotencia: reinstalar no falla y no duplica archivos.
	if _, err := InstallOpenCodePlugin(); err != nil {
		t.Fatalf("reinstalar error = %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("listar dir plugins: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("tras reinstalar hay %d archivos, esperaba 1 (idempotente)", len(entries))
	}
}
