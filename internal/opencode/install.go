package opencode

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
)

// install.go — `memwallet connect opencode` (T-21, RF-9): copia el shim
// embebido al directorio de plugins global de opencode. La ruta real fue
// verificada en apply contra las docs oficiales y el código fuente de
// opencode (ADR-0007): `~/.config/opencode/plugins/` (xdg-basedir usa
// $HOME/.config en todas las plataformas; XDG_CONFIG_HOME tiene prioridad
// en Unix; esta máquina lo confirma: los skills viven en
// C:\Users\Usuario\.config\opencode\). MEMWALLET_OPENCODE_PLUGINS permite
// override (tests, instalaciones custom).

// installedPluginName es el nombre con el que se instala el shim. La doc
// oficial de opencode dice "Place JavaScript or TypeScript files in the
// plugin directory" con ejemplos .js (Bun los trata como ESM) — por eso la
// extensión es .js aunque el archivo embebido se llame shim.mjs (ADR-0007).
const installedPluginName = "memwallet-shim.js"

// InstallResult describe dónde quedó instalado el shim (para el mensaje
// del CLI).
type InstallResult struct {
	PluginPath string // ruta absoluta del archivo instalado
	PluginsDir string // directorio de plugins de opencode
	CreatedDir bool   // true si el directorio de plugins no existía
}

// PluginsDir resuelve el directorio de plugins global de opencode
// (~/.config/opencode/plugins), con override por MEMWALLET_OPENCODE_PLUGINS.
func PluginsDir() (string, error) {
	return pluginsDirFor(runtime.GOOS, os.Getenv, os.UserHomeDir)
}

// pluginsDirFor es la versión inyectable de PluginsDir (patrón de
// internal/paths.dataDirFor, ADR-0012): permite testear Windows y Unix en
// cualquier plataforma con envs y home controlados.
func pluginsDirFor(goos string, getenv func(string) string, userHomeDir func() (string, error)) (string, error) {
	if override := getenv(EnvPluginsDir); override != "" {
		return override, nil
	}
	home, err := userHomeDir()
	if err != nil {
		return "", fmt.Errorf("opencode: home del usuario: %w", err)
	}
	base := filepath.Join(home, ".config")
	if goos != "windows" {
		if xdg := getenv("XDG_CONFIG_HOME"); xdg != "" {
			base = xdg
		}
	}
	return filepath.Join(base, "opencode", "plugins"), nil
}

// InstallOpenCodePlugin instala el shim en el directorio de plugins global
// de opencode: crea el directorio si falta y escribe el plugin embebido
// (idempotente: sobrescribe la versión anterior). Devuelve la ubicación
// para que el CLI imprima el mensaje de activación.
func InstallOpenCodePlugin() (InstallResult, error) {
	dir, err := PluginsDir()
	if err != nil {
		return InstallResult{}, err
	}
	_, statErr := os.Stat(dir)
	created := os.IsNotExist(statErr)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return InstallResult{}, fmt.Errorf("opencode: crear %s: %w", dir, err)
	}
	path := filepath.Join(dir, installedPluginName)
	if err := os.WriteFile(path, []byte(ShimSource()), 0o644); err != nil {
		return InstallResult{}, fmt.Errorf("opencode: escribir %s: %w", path, err)
	}
	return InstallResult{PluginPath: path, PluginsDir: dir, CreatedDir: created}, nil
}
