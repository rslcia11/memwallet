package llm

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestFromEnvDefaultNoop(t *testing.T) {
	c := FromEnv(func(string) string { return "" })
	if c.Enabled() {
		t.Fatal("esperaba NoopClient deshabilitado por defecto")
	}
	if _, err := c.Complete(context.Background(), CompletionRequest{UserPrompt: "hola"}); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("err = %v, want ErrNotConfigured", err)
	}
}

func TestOpenAICompatClient_SuccessAndRetry(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("path = %q, want /v1/chat/completions", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer secret" {
			t.Errorf("Authorization = %q, want Bearer secret", got)
		}
		if attempts.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"model":"gpt-local","choices":[{"message":{"content":"{\"ok\":true}"}}],"usage":{"prompt_tokens":10,"completion_tokens":5}}`))
	}))
	defer srv.Close()

	c := FromEnv(func(k string) string {
		switch k {
		case "MEMWALLET_LLM_URL":
			return srv.URL + "/v1"
		case "MEMWALLET_LLM_MODEL":
			return "gpt-local"
		case "MEMWALLET_LLM_API_KEY":
			return "secret"
		default:
			return ""
		}
	})
	if !c.Enabled() {
		t.Fatal("esperaba cliente habilitado")
	}
	resp, err := c.Complete(context.Background(), CompletionRequest{
		SystemPrompt: "sys",
		UserPrompt:   "user",
		MaxTokens:    100,
	})
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if attempts.Load() != 2 {
		t.Errorf("attempts = %d, want 2 (1 retry)", attempts.Load())
	}
	if resp.Content != `{"ok":true}` || resp.PromptTokens != 10 || resp.CompletionTokens != 5 {
		t.Fatalf("resp inesperado: %+v", resp)
	}
}

func TestOpenAICompatClient_MaxBytesLimit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"` + string(make([]byte, 200)) + `"}}]}`))
	}))
	defer srv.Close()

	c := NewOpenAICompat(Config{
		BaseURL:          srv.URL,
		Model:            "m",
		MaxResponseBytes: 64,
	})
	if _, err := c.Complete(context.Background(), CompletionRequest{UserPrompt: "x"}); err == nil {
		t.Fatal("esperaba error por límite de tamaño de respuesta")
	}
}

func TestStripCodeFence(t *testing.T) {
	in := "```json\n{\"a\":1}\n```"
	if got := StripCodeFence(in); got != `{"a":1}` {
		t.Fatalf("StripCodeFence = %q, want {\"a\":1}", got)
	}
}
