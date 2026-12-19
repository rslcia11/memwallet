// Package paths resuelve las rutas de datos locales de memwallet
// (~/.memwallet) con Windows y WSL como ciudadanos de primera clase
// (RNF-12). ADR-0012: Windows usa %USERPROFILE%, Unix/WSL usa $HOME;
// MEMWALLET_HOME permite override explícito (tests, instalaciones custom).
package paths

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
)

// dataDirName es el nombre del directorio de datos bajo el home del usuario.
const dataDirName = ".memwallet"

// envHomeOverride es la variable de entorno que anula la resolución del home.
const envHomeOverride = "MEMWALLET_HOME"

// envClaudeSettingsOverride anula la ruta del settings.json de Claude Code
// (tests, instalaciones custom). ADR-0012, mismo patrón que MEMWALLET_HOME.
const envClaudeSettingsOverride = "MEMWALLET_CLAUDE_SETTINGS"

// envClaudeProjectsOverride anula la ruta de ~/.claude/projects (tests,
// fixtures del scanner). ADR-0012, mismo patrón que los anteriores.
const envClaudeProjectsOverride = "MEMWALLET_CLAUDE_PROJECTS"

// envOpencodeDBOverride anula la ruta de la SQLite de OpenCode (tests,
// fixtures del scanner). ADR-0012/ADR-0016, mismo patrón que los anteriores.
const envOpencodeDBOverride = "MEMWALLET_OPENCODE_DB"

// envCodexSessionsOverride anula la ruta de sesiones de Codex CLI (tests, fixtures).
const envCodexSessionsOverride = "MEMWALLET_CODEX_SESSIONS"

// DataDir devuelve la ruta absoluta del directorio de datos (~/.memwallet),
// resolviendo el home según la plataforma (ADR-0012):
//   - Windows: %USERPROFILE%
//   - Unix/WSL: $HOME
//   - MEMWALLET_HOME tiene prioridad sobre ambas (tests, custom).
func DataDir() (string, error) {
	return dataDirFor(runtime.GOOS, os.Getenv)
}

// dataDirFor es la versión inyectable de DataDir: recibe el SO y una
// función de lookup de entorno para poder testear Windows y Unix en
// cualquier plataforma (RNF-12).
func dataDirFor(goos string, getenv func(string) string) (string, error) {
	if h := getenv(envHomeOverride); h != "" {
		return filepath.Join(h, dataDirName), nil
	}
	home, err := userHome(goos, getenv)
	if err != nil {
		return "", err
	}
	return filepath.Join(home, dataDirName), nil
}

// userHome resuelve el home del usuario según la plataforma (ADR-0012):
// %USERPROFILE% en Windows, $HOME en Unix/WSL, con fallback a la API
// estándar os.UserHomeDir() (cubre casos borde de entorno).
func userHome(goos string, getenv func(string) string) (string, error) {
	var home string
	switch goos {
	case "windows":
		home = getenv("USERPROFILE")
	default:
		home = getenv("HOME")
	}
	if home == "" {
		uh, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("paths: no se pudo resolver el home del usuario: %w", err)
		}
		home = uh
	}
	return home, nil
}

// ClaudeSettingsPath devuelve la ruta del settings.json de Claude Code
// (~/.claude/settings.json): %USERPROFILE% en Windows, $HOME en Unix/WSL
// (mismo criterio ADR-0012). MEMWALLET_CLAUDE_SETTINGS tiene prioridad
// (tests, instalaciones custom). La usa el instalador de hooks de CC
// (internal/claude/install.go).
func ClaudeSettingsPath() (string, error) {
	return claudeSettingsPathFor(runtime.GOOS, os.Getenv)
}

// claudeSettingsPathFor es la versión inyectable de ClaudeSettingsPath
// (patrón dataDirFor, ADR-0012).
func claudeSettingsPathFor(goos string, getenv func(string) string) (string, error) {
	if p := getenv(envClaudeSettingsOverride); p != "" {
		return p, nil
	}
	home, err := userHome(goos, getenv)
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".claude", "settings.json"), nil
}

// ClaudeProjectsPath devuelve la ruta de los transcripts de Claude Code
// (~/.claude/projects, SC-15): %USERPROFILE% en Windows, $HOME en Unix/WSL
// (criterio ADR-0012). MEMWALLET_CLAUDE_PROJECTS tiene prioridad (tests,
// fixtures del scanner). La usa el scanner de backfill (internal/claude).
func ClaudeProjectsPath() (string, error) {
	return claudeProjectsPathFor(runtime.GOOS, os.Getenv)
}

// claudeProjectsPathFor es la versión inyectable de ClaudeProjectsPath
// (patrón dataDirFor/ClaudeSettingsPath, ADR-0012).
func claudeProjectsPathFor(goos string, getenv func(string) string) (string, error) {
	if p := getenv(envClaudeProjectsOverride); p != "" {
		return p, nil
	}
	home, err := userHome(goos, getenv)
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".claude", "projects"), nil
}

// OpencodeDBPath devuelve la ruta de la base SQLite de OpenCode
// (~/.local/share/opencode/opencode.db, ADR-0016): verificado empíricamente
// que OpenCode usa esa ruta XDG-style tanto en Windows nativo como en
// Unix/WSL (no %APPDATA%). MEMWALLET_OPENCODE_DB tiene prioridad (tests,
// fixtures del scanner). La usa el scanner de backfill (internal/opencode).
func OpencodeDBPath() (string, error) {
	return opencodeDBPathFor(runtime.GOOS, os.Getenv)
}

// CodexSessionsPath devuelve el directorio de sesiones rollout-*.jsonl de Codex CLI
// (prioridad: MEMWALLET_CODEX_SESSIONS → $CODEX_HOME/sessions → <home>/.codex/sessions).
func CodexSessionsPath() (string, error) {
	return codexSessionsPathFor(runtime.GOOS, os.Getenv)
}

func codexSessionsPathFor(goos string, getenv func(string) string) (string, error) {
	if p := getenv(envCodexSessionsOverride); p != "" {
		return p, nil
	}
	if codexHome := getenv("CODEX_HOME"); codexHome != "" {
		return filepath.Join(codexHome, "sessions"), nil
	}
	home, err := userHome(goos, getenv)
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".codex", "sessions"), nil
}

// opencodeDBPathFor es la versión inyectable de OpencodeDBPath (patrón
// dataDirFor/ClaudeProjectsPath, ADR-0012).
func opencodeDBPathFor(goos string, getenv func(string) string) (string, error) {
	if p := getenv(envOpencodeDBOverride); p != "" {
		return p, nil
	}
	home, err := userHome(goos, getenv)
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "share", "opencode", "opencode.db"), nil
}

// EnsureDataDir crea ~/.memwallet si no existe (idempotente).
func EnsureDataDir() error {
	dir, err := DataDir()
	if err != nil {
		return err
	}
	return os.MkdirAll(dir, 0o755)
}

// DBPath devuelve la ruta de la base SQLite global (~/.memwallet/memwallet.db).
func DBPath() (string, error) {
	dir, err := DataDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "memwallet.db"), nil
}

// ShimLogPath devuelve la ruta del log del shim (~/.memwallet/shim.log).
func ShimLogPath() (string, error) {
	dir, err := DataDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "shim.log"), nil
}

// PricingPath devuelve la ruta del pricing config del usuario
// (~/.memwallet/pricing.yaml). Si no existe, el daemon usa el default
// embebido en el binario (RF-3).
func PricingPath() (string, error) {
	dir, err := DataDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "pricing.yaml"), nil
}

// BaseName devuelve el último segmento de una ruta Windows o POSIX de forma
// consistente en cualquier SO (evita que filepath.Base en Linux/WSL trate
// '\' como carácter literal al importar sesiones creadas en Windows).
func BaseName(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, `\`, "/")
	s = strings.TrimRight(s, "/")
	if s == "" {
		return "/"
	}
	return path.Base(s)
}
