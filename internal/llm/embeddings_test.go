package llm

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestEmbedderFromEnvDefaultNoop(t *testing.T) {
	emb := EmbedderFromEnv(func(string) string { return "" })
	if emb.Enabled() || emb.Model() != "" {
		t.Fatal("esperaba NoopEmbedder deshabilitado por defecto")
	}
	if _, err := emb.Embed(context.Background(), "hola"); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("err = %v, want ErrNotConfigured", err)
	}
}

func TestOpenAIEmbedClient_SuccessAndRetry(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/embeddings" {
			t.Errorf("path = %q, want /v1/embeddings", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer emb-key" {
			t.Errorf("Authorization = %q, want Bearer emb-key", got)
		}
		if attempts.Add(1) == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"embedding":[0.1,0.2,0.3]}]}`))
	}))
	defer srv.Close()

	emb := EmbedderFromEnv(func(k string) string {
		switch k {
		case "MEMWALLET_EMBED_URL":
			return srv.URL + "/v1"
		case "MEMWALLET_EMBED_MODEL":
			return "nomic-embed-text"
		case "MEMWALLET_EMBED_API_KEY":
			return "emb-key"
		default:
			return ""
		}
	})
	vec, err := emb.Embed(context.Background(), "autenticación jwt")
	if err != nil {
		t.Fatalf("Embed: %v", err)
	}
	if attempts.Load() != 2 || len(vec) != 3 || emb.Model() != "nomic-embed-text" {
		t.Fatalf("resultado inesperado: attempts=%d vec=%v model=%q", attempts.Load(), vec, emb.Model())
	}
}

func TestOpenAIEmbedClient_HTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer srv.Close()
	emb := NewOpenAIEmbedClient(EmbedConfig{BaseURL: srv.URL, Model: "m"})
	if _, err := emb.Embed(context.Background(), "x"); err == nil {
		t.Fatal("esperaba error HTTP 400")
	}
}
