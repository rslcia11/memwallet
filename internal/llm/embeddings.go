package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const defaultMaxEmbedResponseBytes = 2 << 20 // 2 MiB

// EmbeddingClient define la interfaz mínima para generar embeddings opcionales.
type EmbeddingClient interface {
	Enabled() bool
	Model() string
	Embed(ctx context.Context, text string) ([]float32, error)
}

// NoopEmbedder mantiene deshabilitados los embeddings por defecto (100% FTS5 local).
type NoopEmbedder struct{}

// Enabled indica siempre false en NoopEmbedder.
func (NoopEmbedder) Enabled() bool { return false }

// Model devuelve cadena vacía en NoopEmbedder.
func (NoopEmbedder) Model() string { return "" }

// Embed retorna ErrNotConfigured inmediatamente.
func (NoopEmbedder) Embed(context.Context, string) ([]float32, error) {
	return nil, ErrNotConfigured
}

// EmbedConfig parametriza OpenAIEmbedClient sobre net/http stdlib.
type EmbedConfig struct {
	BaseURL          string
	APIKey           string
	Model            string
	HTTPClient       *http.Client
	Timeout          time.Duration
	MaxResponseBytes int64
}

// OpenAIEmbedClient implementa EmbeddingClient contra cualquier endpoint /embeddings.
type OpenAIEmbedClient struct {
	endpoint         string
	apiKey           string
	model            string
	httpClient       *http.Client
	maxResponseBytes int64
}

// NewOpenAIEmbedClient construye un cliente OpenAI-compatible o NoopEmbedder si falta URL o modelo.
func NewOpenAIEmbedClient(cfg EmbedConfig) EmbeddingClient {
	baseURL := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	model := strings.TrimSpace(cfg.Model)
	if baseURL == "" || model == "" {
		return NoopEmbedder{}
	}
	endpoint := baseURL + "/embeddings"
	if strings.HasSuffix(baseURL, "/embeddings") {
		endpoint = baseURL
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	hc := cfg.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: timeout}
	}
	maxBytes := cfg.MaxResponseBytes
	if maxBytes <= 0 {
		maxBytes = defaultMaxEmbedResponseBytes
	}
	return &OpenAIEmbedClient{
		endpoint:         endpoint,
		apiKey:           strings.TrimSpace(cfg.APIKey),
		model:            model,
		httpClient:       hc,
		maxResponseBytes: maxBytes,
	}
}

// EmbedderFromEnv lee MEMWALLET_EMBED_URL, MEMWALLET_EMBED_MODEL y MEMWALLET_EMBED_API_KEY.
// OFF por defecto cuando faltan URL o modelo.
func EmbedderFromEnv(getenv func(string) string) EmbeddingClient {
	if getenv == nil {
		return NoopEmbedder{}
	}
	return NewOpenAIEmbedClient(EmbedConfig{
		BaseURL: getenv("MEMWALLET_EMBED_URL"),
		Model:   getenv("MEMWALLET_EMBED_MODEL"),
		APIKey:  getenv("MEMWALLET_EMBED_API_KEY"),
	})
}

// Enabled indica true para OpenAIEmbedClient.
func (c *OpenAIEmbedClient) Enabled() bool { return true }

// Model devuelve el identificador del modelo de embeddings configurado.
func (c *OpenAIEmbedClient) Model() string { return c.model }

type embedRequestPayload struct {
	Model string `json:"model"`
	Input string `json:"input"`
}

type embedAPIResponse struct {
	Data []struct {
		Embedding []float32 `json:"embedding"`
	} `json:"data"`
}

// Embed solicita un vector de embedding con 1 reintento transitorio (429/5xx/red).
func (c *OpenAIEmbedClient) Embed(ctx context.Context, text string) ([]float32, error) {
	bodyBytes, err := json.Marshal(embedRequestPayload{Model: c.model, Input: text})
	if err != nil {
		return nil, fmt.Errorf("llm: marshal embed request: %w", err)
	}
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		vec, retryable, callErr := c.doEmbedOnce(ctx, bodyBytes)
		if callErr == nil {
			return vec, nil
		}
		lastErr = callErr
		if !retryable || ctx.Err() != nil {
			break
		}
	}
	return nil, lastErr
}

func (c *OpenAIEmbedClient) doEmbedOnce(ctx context.Context, body []byte) ([]float32, bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, false, fmt.Errorf("llm: build embed request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if c.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, true, fmt.Errorf("llm: embed request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, c.maxResponseBytes+1))
	if readErr != nil {
		return nil, true, fmt.Errorf("llm: read embed response: %w", readErr)
	}
	if int64(len(raw)) > c.maxResponseBytes {
		return nil, false, fmt.Errorf("llm: embed response exceeded %d bytes", c.maxResponseBytes)
	}
	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
		return nil, true, fmt.Errorf("llm: embed http status %d", resp.StatusCode)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, false, fmt.Errorf("llm: embed http status %d", resp.StatusCode)
	}
	var parsed embedAPIResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, false, fmt.Errorf("llm: decode embed response: %w", err)
	}
	if len(parsed.Data) == 0 || len(parsed.Data[0].Embedding) == 0 {
		return nil, false, fmt.Errorf("llm: embed response without vector")
	}
	return parsed.Data[0].Embedding, false, nil
}
