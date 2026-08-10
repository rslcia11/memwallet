package daemon_test

import (
	"context"
	"net"
	"strings"
	"testing"
	"time"

	"memwallet/internal/daemon"
)

// client_r4_test.go — R4 / RNF-6 / RNF-7 / RNF-9 / ES-8 (T-19).

// TestR4DaemonCaido cubre ES-8: daemon caído → el Client falla con error
// (NUNCA panic ni bloqueo) — la sesión del agente continúa (R4).
func TestR4DaemonCaido(t *testing.T) {
	// Puerto de un listener que ya cerramos: connection refused inmediato.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	c := daemon.NewClient("http://" + addr)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	_, err = c.CreateSession(ctx, daemon.CreateSessionRequest{
		ProjectName: "r4", RootPath: `C:\projects\r4`,
		Agent: "opencode", Model: "kimi-k3",
	})
	if err == nil {
		t.Fatal("CreateSession() sin error con daemon caído, want error (R4)")
	}
	// Sin panic ni bloqueo: llegamos acá con el error.
	t.Logf("error esperado (R4): %v", err)
}

// TestR4Timeout cubre ES-8 con timeout: un endpoint que nunca responde →
// el Client respeta el contexto y devuelve error dentro del plazo (sin
// bloqueo infinito).
func TestR4Timeout(t *testing.T) {
	// Listener que acepta pero nunca responde (el request queda colgado
	// hasta el timeout del contexto).
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			defer conn.Close()
			// No leer ni responder: el cliente espera hasta su timeout.
			time.Sleep(10 * time.Second)
			_ = conn.Close()
		}
	}()

	c := daemon.NewClient("http://" + ln.Addr().String())
	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()

	_, err = c.Health(ctx)
	if err == nil {
		t.Fatal("Health() sin error con endpoint colgado, want error de timeout")
	}
	elapsed := time.Since(start)
	if elapsed > 3*time.Second {
		t.Fatalf("Health() tardó %v, want respetar el contexto (~300ms)", elapsed)
	}
	t.Logf("error esperado (R4 timeout): %v en %v", err, elapsed)
}

// TestLatenciaRequests cubre RNF-9: el POST de registro responde en
// <50ms en loopback (latencia invisible para el agente).
func TestLatenciaRequests(t *testing.T) {
	_, c := setupDaemon(t)
	sess := mustCreateSession(t, c, daemon.CreateSessionRequest{
		ProjectName: "latencia", RootPath: `C:\projects\latencia`,
		Agent: "opencode", Model: "kimi-k3",
	})

	// Calentamiento (JIT de la DB, WAL, pools): la primera llamada puede
	// pagar el cold start; la medición es sobre llamadas estables.
	if _, err := c.AddRequest(context.Background(), sess.SessionID,
		daemon.AddRequestRequest{InputTokens: 10, OutputTokens: 10}); err != nil {
		t.Fatalf("warmup AddRequest() error = %v", err)
	}

	const samples = 5
	start := time.Now()
	for i := 0; i < samples; i++ {
		if _, err := c.AddRequest(context.Background(), sess.SessionID,
			daemon.AddRequestRequest{InputTokens: 10, OutputTokens: 10}); err != nil {
			t.Fatalf("AddRequest() error = %v", err)
		}
	}
	avg := time.Since(start) / samples
	if avg >= 50*time.Millisecond {
		t.Errorf("latencia media = %v, want <50ms (RNF-9)", avg)
	}
	t.Logf("latencia media POST /v1/sessions/{id}/requests = %v", avg)
}

// TestLoopbackBind cubre RNF-7: el daemon bindea SOLO a 127.0.0.1 (sin
// bind externo). El addr efectivo del Server debe ser loopback y el
// default del binario es 127.0.0.1:4141 (ADR-0001).
func TestLoopbackBind(t *testing.T) {
	srv, _ := setupDaemon(t)
	if got := srv.Addr(); !strings.HasPrefix(got, "127.0.0.1:") {
		t.Errorf("Addr() = %q, want bind loopback 127.0.0.1 (RNF-7/ADR-0001)", got)
	}
	if got := daemon.DefaultAddr; got != "127.0.0.1:4141" {
		t.Errorf("DefaultAddr = %q, want 127.0.0.1:4141 (ADR-0001)", got)
	}
}

// TestServerShutdown cubre el cierre graceful: Shutdown devuelve sin error
// y los requests posteriores fallan (el daemon dejó de servir).
func TestServerShutdown(t *testing.T) {
	srv, c := setupDaemon(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown() error = %v", err)
	}
	if _, err := c.Health(context.Background()); err == nil {
		t.Error("Health() sin error tras Shutdown, want error")
	}
}
