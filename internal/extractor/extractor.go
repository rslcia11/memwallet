package extractor

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"memwallet/internal/friction"
	"memwallet/internal/llm"
	"memwallet/internal/redact"
)

// CandidateMemory representa una lección o patrón candidato a persistirse.
type CandidateMemory struct {
	Type       string   `json:"type"`
	Scope      string   `json:"scope"`
	Content    string   `json:"content"`
	Tags       []string `json:"tags,omitempty"`
	Confidence float64  `json:"confidence"`
}

// Input reúne el contexto necesario para extraer memorias desde un episodio.
type Input struct {
	ProjectID      int64
	Episode        friction.Episode
	TranscriptTail string
}

// Result contiene las memorias extraídas junto con telemetría de privacidad y fallback.
type Result struct {
	Memories       []CandidateMemory `json:"memories"`
	UsedLLM        bool              `json:"used_llm"`
	RedactionHits  int               `json:"redaction_hits"`
	FallbackReason string            `json:"fallback_reason,omitempty"`
}

// Service extrae lecciones accionables desde episodios usando redact previo obligatorio
// y degradación determinista cuando el LLM está apagado o falla.
type Service struct {
	client llm.Client
}

// New construye el extractor; si client es nil utiliza llm.NoopClient.
func New(client llm.Client) *Service {
	if client == nil {
		client = llm.NoopClient{}
	}
	return &Service{client: client}
}

var (
	validTypes = map[string]bool{
		"fact": true, "pattern": true, "lesson": true, "decision": true,
	}
	validScopes = map[string]bool{
		"project": true, "sprint": true, "session": true,
	}
)

// Extract redacta secretos antes de tocar cualquier LLM y produce candidatos válidos.
func (s *Service) Extract(ctx context.Context, in Input) (Result, error) {
	redSummary, err := redact.Redact(in.Episode.Summary)
	if err != nil {
		return Result{}, fmt.Errorf("extractor: redact summary: %w", err)
	}
	hits := redSummary.Hits

	redSignals := make([]friction.Signal, len(in.Episode.Signals))
	for i, sig := range in.Episode.Signals {
		redDetail, err := redact.Redact(sig.Detail)
		if err != nil {
			return Result{}, fmt.Errorf("extractor: redact signal detail: %w", err)
		}
		redSigText, err := redact.Redact(sig.Signature)
		if err != nil {
			return Result{}, fmt.Errorf("extractor: redact signal signature: %w", err)
		}
		redTarget, err := redact.Redact(sig.Target)
		if err != nil {
			return Result{}, fmt.Errorf("extractor: redact signal target: %w", err)
		}
		hits += redDetail.Hits + redSigText.Hits + redTarget.Hits
		sig.Detail = redDetail.Text
		sig.Signature = redSigText.Text
		sig.Target = redTarget.Text
		redSignals[i] = sig
	}

	redTail, err := redact.Redact(in.TranscriptTail)
	if err != nil {
		return Result{}, fmt.Errorf("extractor: redact transcript tail: %w", err)
	}
	hits += redTail.Hits

	sanitizedEp := in.Episode
	sanitizedEp.Summary = redSummary.Text
	sanitizedEp.Signals = redSignals

	if !sanitizedEp.Detected && strings.TrimSpace(redTail.Text) == "" {
		return Result{RedactionHits: hits}, nil
	}

	if !s.client.Enabled() {
		return Result{
			Memories:       deterministicExtract(sanitizedEp),
			UsedLLM:        false,
			RedactionHits:  hits,
			FallbackReason: "llm_disabled",
		}, nil
	}

	promptPayload, err := json.Marshal(struct {
		Kind           string            `json:"kind"`
		Severity       string            `json:"severity"`
		Summary        string            `json:"summary"`
		Signals        []friction.Signal `json:"signals"`
		TranscriptTail string            `json:"transcript_tail,omitempty"`
	}{
		Kind:           sanitizedEp.Kind,
		Severity:       sanitizedEp.Severity,
		Summary:        sanitizedEp.Summary,
		Signals:        sanitizedEp.Signals,
		TranscriptTail: truncateTail(redTail.Text, 3000),
	})
	if err != nil {
		return Result{}, fmt.Errorf("extractor: marshal prompt: %w", err)
	}

	resp, err := s.client.Complete(ctx, llm.CompletionRequest{
		SystemPrompt: "Extract concise engineering lessons from the friction episode. Reply ONLY with strict JSON: {\"memories\":[{\"type\":\"lesson|pattern|decision|fact\",\"scope\":\"project|sprint|session\",\"content\":\"...\",\"tags\":[\"...\"],\"confidence\":0.8}]}.",
		UserPrompt:   string(promptPayload),
		Temperature:  0.1,
		MaxTokens:    600,
	})
	if err != nil {
		return Result{
			Memories:       deterministicExtract(sanitizedEp),
			UsedLLM:        false,
			RedactionHits:  hits,
			FallbackReason: "llm_error",
		}, nil
	}

	parsed, parseErr := parseLLMResponse(resp.Content)
	if parseErr != nil || len(parsed) == 0 {
		return Result{
			Memories:       deterministicExtract(sanitizedEp),
			UsedLLM:        false,
			RedactionHits:  hits,
			FallbackReason: "llm_invalid_json",
		}, nil
	}

	for i := range parsed {
		redContent, rErr := redact.Redact(parsed[i].Content)
		if rErr != nil {
			return Result{}, fmt.Errorf("extractor: redact llm output: %w", rErr)
		}
		hits += redContent.Hits
		parsed[i].Content = redContent.Text
	}

	return Result{
		Memories:      parsed,
		UsedLLM:       true,
		RedactionHits: hits,
	}, nil
}

func parseLLMResponse(raw string) ([]CandidateMemory, error) {
	cleaned := llm.StripCodeFence(raw)
	var envelope struct {
		Memories []CandidateMemory `json:"memories"`
	}
	if err := json.Unmarshal([]byte(cleaned), &envelope); err != nil {
		return nil, err
	}
	var valid []CandidateMemory
	for _, m := range envelope.Memories {
		m.Type = strings.TrimSpace(strings.ToLower(m.Type))
		if !validTypes[m.Type] {
			m.Type = "lesson"
		}
		m.Scope = strings.TrimSpace(strings.ToLower(m.Scope))
		if !validScopes[m.Scope] {
			m.Scope = "project"
		}
		m.Content = strings.TrimSpace(m.Content)
		if m.Content == "" {
			continue
		}
		if m.Confidence <= 0 || m.Confidence > 1 {
			m.Confidence = 0.8
		}
		valid = append(valid, m)
	}
	return valid, nil
}

func deterministicExtract(ep friction.Episode) []CandidateMemory {
	if !ep.Detected || strings.TrimSpace(ep.Summary) == "" {
		return nil
	}
	tagSet := map[string]bool{"friction": true, "auto-extracted": true}
	for _, sig := range ep.Signals {
		if sig.Kind != "" {
			tagSet[string(sig.Kind)] = true
		}
	}
	tags := make([]string, 0, len(tagSet))
	for t := range tagSet {
		tags = append(tags, t)
	}
	sort.Strings(tags)

	return []CandidateMemory{
		{
			Type:       "lesson",
			Scope:      "project",
			Content:    fmt.Sprintf("Fricción (%s): %s", ep.Severity, ep.Summary),
			Tags:       tags,
			Confidence: 0.7,
		},
	}
}

func truncateTail(s string, maxChars int) string {
	s = strings.TrimSpace(s)
	if len(s) <= maxChars {
		return s
	}
	return s[len(s)-maxChars:]
}
