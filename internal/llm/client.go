package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// ErrNotConfigured se devuelve cuando el cliente LLM está deshabilitado o sin configuración.
var ErrNotConfigured = errors.New("llm: cliente no configurado")

const (
	defaultTimeout          = 30 * time.Second
	defaultMaxResponseBytes = 1 << 20 // 1 MiB
)

// CompletionRequest describe una llamada de chat completion agnóstica de proveedor.
type CompletionRequest struct {
	SystemPrompt string
	UserPrompt   string
	Temperature  float64
	MaxTokens    int
}

// CompletionResponse encapsula el texto devuelto y métricas básicas de tokens.
type CompletionResponse struct {
	Content          string
	Model            string
	PromptTokens     int
	CompletionTokens int
}

// Client define la interfaz mínima para ejecutar completions opcionales.
type Client interface {
	Enabled() bool
	Complete(ctx context.Context, req CompletionRequest) (CompletionResponse, error)
}

// NoopClient mantiene la integración LLM apagada por defecto sin realizar llamadas de red.
type NoopClient struct{}

// Enabled indica siempre false en NoopClient.
func (NoopClient) Enabled() bool { return false }

// Complete devuelve ErrNotConfigured inmediatamente.
func (NoopClient) Complete(context.Context, CompletionRequest) (CompletionResponse, error) {
	return CompletionResponse{}, ErrNotConfigured
}

// Config configura un OpenAICompatClient usando net/http de librería estándar.
type Config struct {
	BaseURL          string
	APIKey           string
	Model            string
	HTTPClient       *http.Client
	Timeout          time.Duration
	MaxResponseBytes int64
}

// OpenAICompatClient implementa Client contra cualquier endpoint /v1/chat/completions.
type OpenAICompatClient struct {
	endpoint         string
	apiKey           string
	model            string
	httpClient       *http.Client
	maxResponseBytes int64
}

// NewOpenAICompat construye un cliente OpenAI-compatible o NoopClient si falta URL o modelo.
func NewOpenAICompat(cfg Config) Client {
	baseURL := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	model := strings.TrimSpace(cfg.Model)
	if baseURL == "" || model == "" {
		return NoopClient{}
	}
	endpoint := baseURL + "/chat/completions"
	if strings.HasSuffix(baseURL, "/chat/completions") {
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
		maxBytes = defaultMaxResponseBytes
	}
	return &OpenAICompatClient{
		endpoint:         endpoint,
		apiKey:           strings.TrimSpace(cfg.APIKey),
		model:            model,
		httpClient:       hc,
		maxResponseBytes: maxBytes,
	}
}

// FromEnv lee MEMWALLET_LLM_URL, MEMWALLET_LLM_MODEL y MEMWALLET_LLM_API_KEY.
// Si no están configurados URL y modelo, retorna NoopClient (OFF por defecto).
func FromEnv(getenv func(string) string) Client {
	if getenv == nil {
		return NoopClient{}
	}
	return NewOpenAICompat(Config{
		BaseURL: getenv("MEMWALLET_LLM_URL"),
		Model:   getenv("MEMWALLET_LLM_MODEL"),
		APIKey:  getenv("MEMWALLET_LLM_API_KEY"),
	})
}

// Enabled indica true para OpenAICompatClient.
func (c *OpenAICompatClient) Enabled() bool { return true }

type chatPayload struct {
	Model       string        `json:"model"`
	Messages    []chatMessage `json:"messages"`
	Temperature float64       `json:"temperature,omitempty"`
	MaxTokens   int           `json:"max_tokens,omitempty"`
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type chatAPIResponse struct {
	Model   string `json:"model"`
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
	Usage struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
	} `json:"usage"`
}

// Complete ejecuta /chat/completions con límite de respuesta de 1 MiB y 1 reintento
// ante fallos transitorios (429 / 5xx / error de red).
func (c *OpenAICompatClient) Complete(ctx context.Context, req CompletionRequest) (CompletionResponse, error) {
	var msgs []chatMessage
	if s := strings.TrimSpace(req.SystemPrompt); s != "" {
		msgs = append(msgs, chatMessage{Role: "system", Content: s})
	}
	msgs = append(msgs, chatMessage{Role: "user", Content: req.UserPrompt})

	bodyBytes, err := json.Marshal(chatPayload{
		Model:       c.model,
		Messages:    msgs,
		Temperature: req.Temperature,
		MaxTokens:   req.MaxTokens,
	})
	if err != nil {
		return CompletionResponse{}, fmt.Errorf("llm: marshal request: %w", err)
	}

	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		resp, retryable, callErr := c.doOnce(ctx, bodyBytes)
		if callErr == nil {
			return resp, nil
		}
		lastErr = callErr
		if !retryable || ctx.Err() != nil {
			break
		}
	}
	return CompletionResponse{}, lastErr
}

func (c *OpenAICompatClient) doOnce(ctx context.Context, body []byte) (CompletionResponse, bool, error) {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(body))
	if err != nil {
		return CompletionResponse{}, false, fmt.Errorf("llm: build request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if c.apiKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+c.apiKey)
	}

	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return CompletionResponse{}, true, fmt.Errorf("llm: request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, c.maxResponseBytes+1))
	if readErr != nil {
		return CompletionResponse{}, true, fmt.Errorf("llm: read response: %w", readErr)
	}
	if int64(len(raw)) > c.maxResponseBytes {
		return CompletionResponse{}, false, fmt.Errorf("llm: response exceeded %d bytes", c.maxResponseBytes)
	}

	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
		return CompletionResponse{}, true, fmt.Errorf("llm: http status %d", resp.StatusCode)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return CompletionResponse{}, false, fmt.Errorf("llm: http status %d", resp.StatusCode)
	}

	var parsed chatAPIResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return CompletionResponse{}, false, fmt.Errorf("llm: decode response: %w", err)
	}
	if len(parsed.Choices) == 0 {
		return CompletionResponse{}, false, fmt.Errorf("llm: response without choices")
	}

	model := parsed.Model
	if model == "" {
		model = c.model
	}
	return CompletionResponse{
		Content:          parsed.Choices[0].Message.Content,
		Model:            model,
		PromptTokens:     parsed.Usage.PromptTokens,
		CompletionTokens: parsed.Usage.CompletionTokens,
	}, false, nil
}

// StripCodeFence remueve bloques markdown ```json ... ``` o ``` ... ``` de respuestas LLM.
func StripCodeFence(s string) string {
	trimmed := strings.TrimSpace(s)
	if !strings.HasPrefix(trimmed, "```") {
		return trimmed
	}
	if idx := strings.IndexByte(trimmed, '\n'); idx >= 0 {
		trimmed = trimmed[idx+1:]
	} else {
		trimmed = strings.TrimPrefix(trimmed, "```")
	}
	trimmed = strings.TrimSuffix(strings.TrimSpace(trimmed), "```")
	return strings.TrimSpace(trimmed)
}
