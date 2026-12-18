package mcpserver_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"memwallet/internal/daemon"
	"memwallet/internal/mcpserver"
)

// fakeHealthServer sirve /v1/health con la respuesta configurada — más
// liviano que levantar un daemon.Server real para probar SOLO el
// healthcheck del supervisor (los tools ya se prueban contra un daemon
// real en tools_test.go).
func fakeHealthServer(t *testing.T, up bool) *daemon.Client {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/health", func(w http.ResponseWriter, r *http.Request) {
		if !up {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","version":"test","db":"ok"}`))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return daemon.NewClient(srv.URL)
}

func TestEnsureRunningDaemonYaVivoNoSpawnea(t *testing.T) {
	spawned := false
	s := &mcpserver.DaemonSupervisor{
		Client: fakeHealthServer(t, true),
		Spawn:  func() error { spawned = true; return nil },
	}
	if err := s.EnsureRunning(context.Background()); err != nil {
		t.Fatalf("EnsureRunning() error = %v, want nil (daemon ya vivo)", err)
	}
	if spawned {
		t.Error("Spawn() se llamó, want que NO se llame (el daemon ya respondía)")
	}
}

func TestEnsureRunningDaemonCaidoSpawneaYReintenta(t *testing.T) {
	// El daemon fake arranca "caído": el healthcheck falla hasta que Spawn
	// se ejecuta, momento en el que el test lo pasa a "vivo" — simula un
	// daemon real que tarda un instante en levantar el listener.
	var up atomic.Bool
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/health", func(w http.ResponseWriter, r *http.Request) {
		if !up.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","version":"test","db":"ok"}`))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	spawned := false
	s := &mcpserver.DaemonSupervisor{
		Client: daemon.NewClient(srv.URL),
		Spawn: func() error {
			spawned = true
			up.Store(true) // simula que el daemon recién lanzado ya puede responder
			return nil
		},
		RetryDelay: 5 * time.Millisecond,
		MaxRetries: 5,
	}
	if err := s.EnsureRunning(context.Background()); err != nil {
		t.Fatalf("EnsureRunning() error = %v, want nil", err)
	}
	if !spawned {
		t.Error("Spawn() no se llamó, want que sí (el daemon estaba caído)")
	}
}

func TestEnsureRunningSpawnFallaDevuelveErrorClaro(t *testing.T) {
	s := &mcpserver.DaemonSupervisor{
		Client: fakeHealthServer(t, false),
		Spawn:  func() error { return errors.New("binario roto") },
	}
	err := s.EnsureRunning(context.Background())
	if err == nil {
		t.Fatal("EnsureRunning() error = nil, want error (Spawn falló)")
	}
}

func TestEnsureRunningDaemonNuncaLevantaAgotaReintentos(t *testing.T) {
	// Spawn "funciona" (no devuelve error) pero el daemon nunca responde
	// al healthcheck — R4 fail-soft: EnsureRunning debe rendirse con un
	// error claro, nunca bloquear indefinidamente.
	s := &mcpserver.DaemonSupervisor{
		Client:     fakeHealthServer(t, false),
		Spawn:      func() error { return nil },
		RetryDelay: 2 * time.Millisecond,
		MaxRetries: 3,
	}
	start := time.Now()
	err := s.EnsureRunning(context.Background())
	if err == nil {
		t.Fatal("EnsureRunning() error = nil, want error (nunca respondió)")
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("EnsureRunning() tardó %s, want acotado por MaxRetries*RetryDelay", elapsed)
	}
}

func TestEnsureRunningSinSpawnConfiguradoEsErrorClaro(t *testing.T) {
	s := &mcpserver.DaemonSupervisor{Client: fakeHealthServer(t, false)}
	if err := s.EnsureRunning(context.Background()); err == nil {
		t.Fatal("EnsureRunning() error = nil, want error (Spawn nil)")
	}
}

func TestEnsureRunningRespetaCancelacionDeContexto(t *testing.T) {
	s := &mcpserver.DaemonSupervisor{
		Client:     fakeHealthServer(t, false),
		Spawn:      func() error { return nil },
		RetryDelay: time.Hour, // nunca vencería solo — el ctx debe cortar antes
		MaxRetries: 100,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	err := s.EnsureRunning(ctx)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("EnsureRunning() error = %v, want context.DeadlineExceeded", err)
	}
}

func TestEnsureRunningConcurrenteSpawneaUnaSolaVez(t *testing.T) {
	var up atomic.Bool
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/health", func(w http.ResponseWriter, r *http.Request) {
		if !up.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","version":"test","db":"ok"}`))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	var spawns atomic.Int32
	s := &mcpserver.DaemonSupervisor{
		Client: daemon.NewClient(srv.URL),
		Spawn: func() error {
			spawns.Add(1)
			time.Sleep(15 * time.Millisecond)
			up.Store(true)
			return nil
		},
		RetryDelay: 5 * time.Millisecond,
		MaxRetries: 10,
	}

	const workers = 10
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- s.EnsureRunning(context.Background())
		}()
	}
	wg.Wait()
	close(errs)

	for err := range errs {
		if err != nil {
			t.Errorf("EnsureRunning() concurrente error = %v, want nil", err)
		}
	}
	if got := spawns.Load(); got != 1 {
		t.Errorf("spawns = %d, want 1 (double-checked locking evita spawns duplicados)", got)
	}
}
