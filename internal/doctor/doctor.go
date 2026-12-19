// Package doctor implementa el diagnóstico local de salud e integraciones de memwallet
// sin exponer nunca secretos de entorno.
package doctor

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Status indica el resultado de una verificación individual.
type Status string

const (
	// StatusOK indica que la verificación pasó correctamente.
	StatusOK Status = "ok"
	// StatusWarn indica una configuración opcional ausente o degradada.
	StatusWarn Status = "warn"
	// StatusFail indica un problema bloqueante.
	StatusFail Status = "fail"
)

// Check representa una verificación diagnóstica individual.
type Check struct {
	Name   string `json:"name"`
	Status Status `json:"status"`
	Detail string `json:"detail"`
	Hint   string `json:"hint,omitempty"`
}

// Report agrupa el resultado completo de `memwallet doctor`.
type Report struct {
	Checks []Check `json:"checks"`
	OK     int     `json:"ok"`
	Warn   int     `json:"warn"`
	Fail   int     `json:"fail"`
}

// Deps inyecta todas las dependencias externas para mantener doctor testeable en unidad.
type Deps struct {
	HealthCheck func(ctx context.Context) (string, error)
	Getenv      func(string) string
	DataDir     func() (string, error)
	DBPath      func() (string, error)
	OpenCodeDir func() (string, error)
	ClaudePath  func() (string, error)
	Stat        func(string) (os.FileInfo, error)
	ReadFile    func(string) ([]byte, error)
	MCPStatus   func() (connected, detected []string)
}

const (
	openCodePluginFile = "memwallet-shim.js"
	claudeHookSuffix   = "/v1/hooks/claude/session-end"
)

// Run ejecuta todos los checks locales y retorna un Report determinista.
func Run(ctx context.Context, d Deps) Report {
	getenv := d.Getenv
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	stat := d.Stat
	if stat == nil {
		stat = os.Stat
	}
	readFile := d.ReadFile
	if readFile == nil {
		readFile = os.ReadFile
	}

	var rep Report
	add := func(c Check) {
		switch c.Status {
		case StatusOK:
			rep.OK++
		case StatusWarn:
			rep.Warn++
		case StatusFail:
			rep.Fail++
		}
		rep.Checks = append(rep.Checks, c)
	}

	// 1. Daemon loopback reachable.
	if d.HealthCheck == nil {
		add(Check{Name: "daemon", Status: StatusWarn, Detail: "sin health checker configurado"})
	} else if ver, err := d.HealthCheck(ctx); err != nil {
		add(Check{
			Name:   "daemon",
			Status: StatusWarn,
			Detail: "daemon inalcanzable",
			Hint:   "iniciá el daemon con: memwallet daemon",
		})
	} else {
		detail := "activo"
		if strings.TrimSpace(ver) != "" {
			detail = fmt.Sprintf("activo (version=%s)", ver)
		}
		add(Check{Name: "daemon", Status: StatusOK, Detail: detail})
	}

	// 2. Base de datos local SQLite.
	if d.DBPath != nil {
		dbPath, err := d.DBPath()
		if err != nil {
			add(Check{Name: "database", Status: StatusFail, Detail: err.Error()})
		} else if fi, sErr := stat(dbPath); sErr != nil {
			add(Check{
				Name:   "database",
				Status: StatusWarn,
				Detail: fmt.Sprintf("no existe todavía (%s)", dbPath),
				Hint:   "se creará automáticamente al iniciar: memwallet daemon",
			})
		} else {
			add(Check{Name: "database", Status: StatusOK, Detail: fmt.Sprintf("%s (%d bytes)", dbPath, fi.Size())})
		}
	}

	// 3. Plugin shim de OpenCode.
	if d.OpenCodeDir != nil {
		dir, err := d.OpenCodeDir()
		if err != nil {
			add(Check{Name: "opencode_plugin", Status: StatusWarn, Detail: err.Error()})
		} else {
			pluginPath := filepath.Join(dir, openCodePluginFile)
			if _, sErr := stat(pluginPath); sErr != nil {
				add(Check{
					Name:   "opencode_plugin",
					Status: StatusWarn,
					Detail: fmt.Sprintf("no instalado (%s)", pluginPath),
					Hint:   "instalalo con: memwallet connect opencode",
				})
			} else {
				add(Check{Name: "opencode_plugin", Status: StatusOK, Detail: pluginPath})
			}
		}
	}

	// 4. Hook SessionEnd de Claude Code.
	if d.ClaudePath != nil {
		settingsPath, err := d.ClaudePath()
		if err != nil {
			add(Check{Name: "claude_hooks", Status: StatusWarn, Detail: err.Error()})
		} else if raw, rErr := readFile(settingsPath); rErr != nil {
			add(Check{
				Name:   "claude_hooks",
				Status: StatusWarn,
				Detail: fmt.Sprintf("settings no encontrado (%s)", settingsPath),
				Hint:   "instalalo con: memwallet hooks install",
			})
		} else if !strings.Contains(string(raw), claudeHookSuffix) {
			add(Check{
				Name:   "claude_hooks",
				Status: StatusWarn,
				Detail: fmt.Sprintf("hook SessionEnd no detectado en %s", settingsPath),
				Hint:   "instalalo con: memwallet hooks install",
			})
		} else {
			add(Check{Name: "claude_hooks", Status: StatusOK, Detail: settingsPath})
		}
	}

	// 5. Configuración LLM opcional (NUNCA exponer MEMWALLET_LLM_API_KEY).
	llmURL := strings.TrimSpace(getenv("MEMWALLET_LLM_URL"))
	llmModel := strings.TrimSpace(getenv("MEMWALLET_LLM_MODEL"))
	hasKey := strings.TrimSpace(getenv("MEMWALLET_LLM_API_KEY")) != ""
	switch {
	case llmURL == "" && llmModel == "":
		add(Check{
			Name:   "llm_config",
			Status: StatusOK,
			Detail: fmt.Sprintf("deshabilitado (modo offline determinista; api_key_set=%t)", hasKey),
		})
	case llmURL == "" || llmModel == "":
		add(Check{
			Name:   "llm_config",
			Status: StatusWarn,
			Detail: fmt.Sprintf("configuración parcial (url_set=%t, model_set=%t, api_key_set=%t)", llmURL != "", llmModel != "", hasKey),
			Hint:   "definí tanto MEMWALLET_LLM_URL como MEMWALLET_LLM_MODEL para activar LLM",
		})
	default:
		add(Check{
			Name:   "llm_config",
			Status: StatusOK,
			Detail: fmt.Sprintf("habilitado (model=%s, api_key_set=%t)", llmModel, hasKey),
		})
	}

	// 6. Kill switch MEMWALLET_DISABLED.
	if getenv("MEMWALLET_DISABLED") == "1" {
		add(Check{
			Name:   "kill_switch",
			Status: StatusWarn,
			Detail: "MEMWALLET_DISABLED=1 (shim desactivado)",
			Hint:   "eliminá o poné MEMWALLET_DISABLED=0 para reactivar",
		})
	} else {
		add(Check{Name: "kill_switch", Status: StatusOK, Detail: "inactivo"})
	}

	// 7. Clientes MCP conectados (opcional).
	if d.MCPStatus != nil {
		connected, detected := d.MCPStatus()
		switch {
		case len(connected) > 0:
			add(Check{
				Name:   "mcp_clients",
				Status: StatusOK,
				Detail: fmt.Sprintf("conectados: %s (detectados: %d)", strings.Join(connected, ", "), len(detected)),
			})
		case len(detected) > 0:
			add(Check{
				Name:   "mcp_clients",
				Status: StatusWarn,
				Detail: fmt.Sprintf("detectados sin memwallet: %s", strings.Join(detected, ", ")),
				Hint:   "conectalos con: memwallet connect all",
			})
		default:
			add(Check{
				Name:   "mcp_clients",
				Status: StatusWarn,
				Detail: "no se detectaron clientes MCP conocidos",
				Hint:   "usá: memwallet connect print",
			})
		}
	}

	return rep
}

// Render formatea el diagnóstico en texto plano claro para terminal.
func Render(r Report) string {
	var b strings.Builder
	for _, c := range r.Checks {
		tag := strings.ToUpper(string(c.Status))
		fmt.Fprintf(&b, "[%-4s] %-16s %s\n", tag, c.Name, c.Detail)
		if c.Hint != "" {
			fmt.Fprintf(&b, "       -> %s\n", c.Hint)
		}
	}
	fmt.Fprintf(&b, "\nresumen: %d ok, %d warn, %d fail\n", r.OK, r.Warn, r.Fail)
	return b.String()
}
