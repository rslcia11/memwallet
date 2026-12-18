package mcpserver

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"sync"
	"time"

	"memwallet/internal/daemon"
)

// DaemonSupervisor asegura que el daemon HTTP esté vivo antes de aceptar
// tool calls (ADR-0017): cierra ~90% del hueco de auto-spawn que ADR-0016
// dejó pendiente, reusando el contrato de lanzamiento de MCP (Claude Code
// YA garantiza que mcp-serve arranca cada sesión) en vez de construir un
// supervisor propio estilo Watchman/lockfile.
//
// Spawn es inyectable (mismo patrón que newClient en cmd/memwallet/cli.go):
// producción usa SpawnDaemon; los tests pasan un stub sin lanzar procesos
// reales. mu serializa el slow-path de check-then-spawn (double-checked
// locking) para evitar carreras y spawns duplicados cuando el cliente MCP
// dispara tool calls en paralelo.
type DaemonSupervisor struct {
	Client        *daemon.Client
	Spawn         func() error
	HealthTimeout time.Duration
	RetryDelay    time.Duration
	MaxRetries    int
	mu            sync.Mutex
}

// config devuelve los timeouts y reintentos efectivos sin mutar el struct
// (seguro para llamadas concurrentes desde múltiples goroutines).
func (s *DaemonSupervisor) config() (healthTimeout, retryDelay time.Duration, maxRetries int) {
	healthTimeout = s.HealthTimeout
	if healthTimeout <= 0 {
		healthTimeout = 2 * time.Second
	}
	retryDelay = s.RetryDelay
	if retryDelay <= 0 {
		retryDelay = 500 * time.Millisecond
	}
	maxRetries = s.MaxRetries
	if maxRetries <= 0 {
		maxRetries = 10
	}
	return healthTimeout, retryDelay, maxRetries
}

// EnsureRunning healthchecka el daemon; si responde, no hace nada (fast-path
// sin lock: el daemon ya está corriendo, p.ej. vía Task Scheduler o sesión
// previa). Si no responde, toma mu y re-verifica (double-checked locking)
// antes de lanzar Spawn y reintentar el healthcheck hasta MaxRetries — evita
// spawns duplicados cuando MCP ejecuta tool calls concurrentes. Nunca hace
// panic ni bloquea indefinidamente (principio R4 fail-soft).
func (s *DaemonSupervisor) EnsureRunning(ctx context.Context) error {
	healthTimeout, retryDelay, maxRetries := s.config()
	if err := s.healthy(ctx, healthTimeout); err == nil {
		return nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	// Double-check: otra goroutine pudo haber levantado el daemon mientras
	// esperábamos el lock.
	if err := s.healthy(ctx, healthTimeout); err == nil {
		return nil
	}
	if s.Spawn == nil {
		return fmt.Errorf("supervisor: daemon caído y no hay Spawn configurado")
	}
	if err := s.Spawn(); err != nil {
		return fmt.Errorf("supervisor: no se pudo lanzar el daemon: %w", err)
	}
	var lastErr error
	for i := 0; i < maxRetries; i++ {
		timer := time.NewTimer(retryDelay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
		if err := s.healthy(ctx, healthTimeout); err == nil {
			return nil
		} else {
			lastErr = err
		}
	}
	// lastErr (hallazgo de /code-review): antes se descartaba y el mensaje
	// final no distinguía "nunca arrancó" de "arrancó pero /v1/health
	// falla" (DB corrupta, puerto ocupado por otro proceso) — mismos
	// síntomas, causas muy distintas de diagnosticar.
	return fmt.Errorf("supervisor: el daemon no respondió tras %d reintentos (%s c/u): %w",
		maxRetries, retryDelay, lastErr)
}

// healthy hace un GET /v1/health con timeout acotado — nunca deja que un
// daemon colgado bloquee EnsureRunning indefinidamente. Devuelve el error
// real (no solo bool) para que EnsureRunning pueda reportar la causa.
func (s *DaemonSupervisor) healthy(ctx context.Context, timeout time.Duration) error {
	hctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	_, err := s.Client.Health(hctx)
	return err
}

// SpawnDaemon construye la función Spawn de producción: lanza binPath con
// args como proceso hijo. Hereda Stderr del proceso padre (hallazgo de
// /code-review: runDaemon ya loguea sus propios errores de arranque —DB
// corrupta, puerto ocupado, pricing inválido— vía fmt.Fprintf(stderr, ...);
// sin heredar el descriptor esos mensajes se perdían en /dev/null y el
// operador solo veía el timeout genérico de EnsureRunning, sin causa). NO
// hereda Stdout: mcp-serve usa su propio stdout para el protocolo MCP
// (StdioTransport) y mezclar ahí la salida del daemon lo corrompería.
//
// Lanza un reaper en background tras Start() (otro hallazgo de
// /code-review): sin Wait(), un hijo que termina (crash, kill, restart)
// queda zombie en la tabla de procesos de Linux/WSL hasta que mcp-serve —
// de larga vida, dura toda la sesión— termine él mismo. go cmd.Wait() no
// bloquea el Spawn ni requiere que nadie consuma su resultado.
//
// Aísla al proceso hijo del grupo de consola/sesión del padre vía
// detachProcess (build-tagged en spawn_windows.go / spawn_unix.go) para
// que el daemon sobreviva señales o cierres de mcp-serve en Windows y Linux/WSL.
func SpawnDaemon(binPath string, args []string) func() error {
	return func() error {
		cmd := exec.Command(binPath, args...)
		cmd.Stderr = os.Stderr
		detachProcess(cmd)
		if err := cmd.Start(); err != nil {
			return err
		}
		go func() { _ = cmd.Wait() }()
		return nil
	}
}
