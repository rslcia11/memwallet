package paths

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// TestDataDirFor verifica la resolución de ~/.memwallet por plataforma
// (RNF-12, ADR-0012): %USERPROFILE% en Windows, $HOME en Unix/WSL,
// con override MEMWALLET_HOME. Table-driven, portátil entre SOs.
func TestDataDirFor(t *testing.T) {
	tests := []struct {
		name   string
		goos   string
		env    map[string]string
		want   string
		hasErr bool
	}{
		{
			name: "windows usa USERPROFILE",
			goos: "windows",
			env:  map[string]string{"USERPROFILE": `C:\Users\founder`},
			want: filepath.Join(`C:\Users\founder`, dataDirName),
		},
		{
			name: "unix usa HOME",
			goos: "linux",
			env:  map[string]string{"HOME": "/home/founder"},
			want: filepath.Join("/home/founder", dataDirName),
		},
		{
			name: "wsl usa HOME",
			goos: "linux",
			env:  map[string]string{"HOME": "/home/founder"},
			want: filepath.Join("/home/founder", dataDirName),
		},
		{
			name: "windows respeta override MEMWALLET_HOME",
			goos: "windows",
			env:  map[string]string{"USERPROFILE": `C:\Users\ignored`, "MEMWALLET_HOME": `D:\data`},
			want: filepath.Join(`D:\data`, dataDirName),
		},
		{
			name: "unix respeta override MEMWALLET_HOME",
			goos: "linux",
			env:  map[string]string{"HOME": "/home/ignored", "MEMWALLET_HOME": "/opt/mw"},
			want: filepath.Join("/opt/mw", dataDirName),
		},
		{
			name: "windows sin USERPROFILE cae al fallback sin error",
			goos: "windows",
			env:  map[string]string{},
			// El fallback es os.UserHomeDir(): no podemos forzar su valor,
			// solo verificamos que no haya error y devuelva algo no vacío.
			want:   "",
			hasErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			getenv := func(k string) string { return tt.env[k] }
			got, err := dataDirFor(tt.goos, getenv)
			if (err != nil) != tt.hasErr {
				t.Fatalf("dataDirFor() error = %v, wantErr %v", err, tt.hasErr)
			}
			if tt.want == "" {
				if got == "" {
					t.Fatal("dataDirFor() devolvió vacío, queríamos fallback no vacío")
				}
				return
			}
			if got != tt.want {
				t.Errorf("dataDirFor(%s) = %q, want %q", tt.goos, got, tt.want)
			}
		})
	}
}

// TestPathDerivations verifica que DBPath/ShimLogPath/PricingPath
// derivan de DataDir() (ADR-0012).
func TestPathDerivations(t *testing.T) {
	orig := os.Getenv("MEMWALLET_HOME")
	t.Setenv("MEMWALLET_HOME", t.TempDir())
	defer func() { _ = orig }()

	base, err := DataDir()
	if err != nil {
		t.Fatalf("DataDir() error = %v", err)
	}

	tests := []struct {
		name string
		fn   func() (string, error)
		want string
	}{
		{"DBPath", DBPath, filepath.Join(base, "memwallet.db")},
		{"ShimLogPath", ShimLogPath, filepath.Join(base, "shim.log")},
		{"PricingPath", PricingPath, filepath.Join(base, "pricing.yaml")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := tt.fn()
			if err != nil {
				t.Fatalf("%s() error = %v", tt.name, err)
			}
			if got != tt.want {
				t.Errorf("%s() = %q, want %q", tt.name, got, tt.want)
			}
		})
	}
}

// TestClaudeSettingsPathFor verifica la resolución de ~/.claude/settings.json
// por plataforma (T-8, REQ-14.5): %USERPROFILE% en Windows, $HOME en
// Unix/WSL, con override MEMWALLET_CLAUDE_SETTINGS. Table-driven y portátil.
func TestClaudeSettingsPathFor(t *testing.T) {
	tests := []struct {
		name   string
		goos   string
		env    map[string]string
		want   string
		hasErr bool
	}{
		{
			name: "windows usa USERPROFILE",
			goos: "windows",
			env:  map[string]string{"USERPROFILE": `C:\Users\founder`},
			want: filepath.Join(`C:\Users\founder`, ".claude", "settings.json"),
		},
		{
			name: "unix usa HOME",
			goos: "linux",
			env:  map[string]string{"HOME": "/home/founder"},
			want: filepath.Join("/home/founder", ".claude", "settings.json"),
		},
		{
			name: "wsl usa HOME",
			goos: "linux",
			env:  map[string]string{"HOME": "/home/founder"},
			want: filepath.Join("/home/founder", ".claude", "settings.json"),
		},
		{
			name: "override MEMWALLET_CLAUDE_SETTINGS",
			goos: "windows",
			env:  map[string]string{"USERPROFILE": `C:\Users\ignored`, "MEMWALLET_CLAUDE_SETTINGS": `D:\custom\settings.json`},
			want: `D:\custom\settings.json`,
		},
		{
			name: "sin home cae al fallback sin error",
			goos: "windows",
			env:  map[string]string{},
			// El fallback es os.UserHomeDir(): no podemos forzar su valor,
			// solo verificamos que no haya error y devuelva algo no vacío.
			want:   "",
			hasErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			getenv := func(k string) string { return tt.env[k] }
			got, err := claudeSettingsPathFor(tt.goos, getenv)
			if (err != nil) != tt.hasErr {
				t.Fatalf("claudeSettingsPathFor() error = %v, wantErr %v", err, tt.hasErr)
			}
			if tt.want == "" {
				if got == "" {
					t.Fatal("claudeSettingsPathFor() devolvió vacío, queríamos fallback no vacío")
				}
				return
			}
			if got != tt.want {
				t.Errorf("claudeSettingsPathFor(%s) = %q, want %q", tt.goos, got, tt.want)
			}
		})
	}
}

// TestClaudeProjectsPathFor verifica la resolución de ~/.claude/projects
// (SC-15, T-3): %USERPROFILE% en Windows, $HOME en Unix/WSL, con override
// MEMWALLET_CLAUDE_PROJECTS. Mismo patrón que ClaudeSettingsPath (ADR-0012).
func TestClaudeProjectsPathFor(t *testing.T) {
	tests := []struct {
		name   string
		goos   string
		env    map[string]string
		want   string
		hasErr bool
	}{
		{
			name: "windows usa USERPROFILE",
			goos: "windows",
			env:  map[string]string{"USERPROFILE": `C:\Users\founder`},
			want: filepath.Join(`C:\Users\founder`, ".claude", "projects"),
		},
		{
			name: "unix usa HOME",
			goos: "linux",
			env:  map[string]string{"HOME": "/home/founder"},
			want: filepath.Join("/home/founder", ".claude", "projects"),
		},
		{
			name: "wsl usa HOME",
			goos: "linux",
			env:  map[string]string{"HOME": "/home/founder"},
			want: filepath.Join("/home/founder", ".claude", "projects"),
		},
		{
			name: "override MEMWALLET_CLAUDE_PROJECTS",
			goos: "windows",
			env:  map[string]string{"USERPROFILE": `C:\Users\ignored`, "MEMWALLET_CLAUDE_PROJECTS": `D:\custom\projects`},
			want: `D:\custom\projects`,
		},
		{
			name: "sin home cae al fallback sin error",
			goos: "windows",
			env:  map[string]string{},
			// El fallback es os.UserHomeDir(): no podemos forzar su valor,
			// solo verificamos que no haya error y devuelva algo no vacío.
			want:   "",
			hasErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			getenv := func(k string) string { return tt.env[k] }
			got, err := claudeProjectsPathFor(tt.goos, getenv)
			if (err != nil) != tt.hasErr {
				t.Fatalf("claudeProjectsPathFor() error = %v, wantErr %v", err, tt.hasErr)
			}
			if tt.want == "" {
				if got == "" {
					t.Fatal("claudeProjectsPathFor() devolvió vacío, queríamos fallback no vacío")
				}
				return
			}
			if got != tt.want {
				t.Errorf("claudeProjectsPathFor(%s) = %q, want %q", tt.goos, got, tt.want)
			}
		})
	}
}

// TestOpencodeDBPathFor verifica la resolución de
// ~/.local/share/opencode/opencode.db (ADR-0016): %USERPROFILE% en Windows,
// $HOME en Unix/WSL — verificado empíricamente que OpenCode usa esa ruta
// XDG-style en ambas plataformas, no %APPDATA%. Con override
// MEMWALLET_OPENCODE_DB. Mismo patrón que ClaudeProjectsPath.
func TestOpencodeDBPathFor(t *testing.T) {
	tests := []struct {
		name   string
		goos   string
		env    map[string]string
		want   string
		hasErr bool
	}{
		{
			name: "windows usa USERPROFILE",
			goos: "windows",
			env:  map[string]string{"USERPROFILE": `C:\Users\founder`},
			want: filepath.Join(`C:\Users\founder`, ".local", "share", "opencode", "opencode.db"),
		},
		{
			name: "unix usa HOME",
			goos: "linux",
			env:  map[string]string{"HOME": "/home/founder"},
			want: filepath.Join("/home/founder", ".local", "share", "opencode", "opencode.db"),
		},
		{
			name: "override MEMWALLET_OPENCODE_DB",
			goos: "windows",
			env:  map[string]string{"USERPROFILE": `C:\Users\ignored`, "MEMWALLET_OPENCODE_DB": `D:\custom\opencode.db`},
			want: `D:\custom\opencode.db`,
		},
		{
			name: "sin home cae al fallback sin error",
			goos: "windows",
			env:  map[string]string{},
			// El fallback es os.UserHomeDir(): no podemos forzar su valor,
			// solo verificamos que no haya error y devuelva algo no vacío.
			want:   "",
			hasErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			getenv := func(k string) string { return tt.env[k] }
			got, err := opencodeDBPathFor(tt.goos, getenv)
			if (err != nil) != tt.hasErr {
				t.Fatalf("opencodeDBPathFor() error = %v, wantErr %v", err, tt.hasErr)
			}
			if tt.want == "" {
				if got == "" {
					t.Fatal("opencodeDBPathFor() devolvió vacío, queríamos fallback no vacío")
				}
				return
			}
			if got != tt.want {
				t.Errorf("opencodeDBPathFor(%s) = %q, want %q", tt.goos, got, tt.want)
			}
		})
	}
}

// TestClaudeProjectsPathReal sanity check: ClaudeProjectsPath() real no
// falla en la plataforma actual.
func TestClaudeProjectsPathReal(t *testing.T) {
	path, err := ClaudeProjectsPath()
	if err != nil {
		t.Fatalf("ClaudeProjectsPath() error = %v", err)
	}
	if path == "" {
		t.Fatal("ClaudeProjectsPath() vacío")
	}
	t.Logf("ClaudeProjectsPath() en %s = %s", runtime.GOOS, path)
}

// TestClaudeSettingsPathReal sanity check: ClaudeSettingsPath() real no
// falla en la plataforma actual.
func TestClaudeSettingsPathReal(t *testing.T) {
	path, err := ClaudeSettingsPath()
	if err != nil {
		t.Fatalf("ClaudeSettingsPath() error = %v", err)
	}
	if path == "" {
		t.Fatal("ClaudeSettingsPath() vacío")
	}
	t.Logf("ClaudeSettingsPath() en %s = %s", runtime.GOOS, path)
}

// TestEnsureDataDir verifica la creación de ~/.memwallet (RNF-12).
func TestEnsureDataDir(t *testing.T) {
	t.Setenv("MEMWALLET_HOME", filepath.Join(t.TempDir(), "home"))

	dir, err := DataDir()
	if err != nil {
		t.Fatalf("DataDir() error = %v", err)
	}

	if err := EnsureDataDir(); err != nil {
		t.Fatalf("EnsureDataDir() error = %v", err)
	}
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("os.Stat(%q) error = %v", dir, err)
	}
	if !info.IsDir() {
		t.Errorf("EnsureDataDir() no creó un directorio: %q", dir)
	}

	// Idempotente: llamar de nuevo no debe fallar.
	if err := EnsureDataDir(); err != nil {
		t.Errorf("EnsureDataDir() segunda llamada error = %v", err)
	}
}

// TestDataDirReal sanity check: DataDir() real no falla en la plataforma
// actual (Windows en dev, WSL/Linux en CI).
func TestDataDirReal(t *testing.T) {
	dir, err := DataDir()
	if err != nil {
		t.Fatalf("DataDir() error = %v", err)
	}
	if dir == "" {
		t.Fatal("DataDir() vacío")
	}
	t.Logf("DataDir() en %s = %s", runtime.GOOS, dir)
}

func TestCodexSessionsPathFor(t *testing.T) {
	p1, err := codexSessionsPathFor("windows", func(k string) string {
		if k == "MEMWALLET_CODEX_SESSIONS" {
			return `D:\custom\codex-sessions`
		}
		return ""
	})
	if err != nil || p1 != `D:\custom\codex-sessions` {
		t.Fatalf("override fallo: (%q, %v)", p1, err)
	}
	p2, err := codexSessionsPathFor("linux", func(k string) string {
		if k == "CODEX_HOME" {
			return "/opt/codex"
		}
		return ""
	})
	if err != nil || p2 != filepath.Join("/opt/codex", "sessions") {
		t.Fatalf("CODEX_HOME fallo: (%q, %v)", p2, err)
	}
	p3, err := codexSessionsPathFor("linux", func(k string) string {
		if k == "HOME" {
			return "/home/dev"
		}
		return ""
	})
	if err != nil || p3 != filepath.Join("/home/dev", ".codex", "sessions") {
		t.Fatalf("default fallo: (%q, %v)", p3, err)
	}
}

func TestBaseName(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want string
	}{
		{name: "windows sin slash final", raw: `C:\proj\mi-app`, want: "mi-app"},
		{name: "windows con slash final", raw: `C:\proj\mi-app\`, want: "mi-app"},
		{name: "posix sin slash final", raw: "/home/user/mi-app", want: "mi-app"},
		{name: "posix con slash final", raw: "/home/user/mi-app/", want: "mi-app"},
		{name: "raiz posix", raw: "/", want: "/"},
		{name: "vacio", raw: "", want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := BaseName(tt.raw); got != tt.want {
				t.Errorf("BaseName(%q) = %q, want %q", tt.raw, got, tt.want)
			}
		})
	}
}
