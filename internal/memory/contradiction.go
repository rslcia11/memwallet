package memory

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"memwallet/internal/llm"
	"memwallet/internal/redact"
	"memwallet/internal/store"
)

// Relation describe la relación semántica entre una memoria existente y una nueva candidata.
type Relation string

const (
	// RelationContradicts indica que la nueva memoria invalida o contradice a la existente.
	RelationContradicts Relation = "contradicts"
	// RelationRefines indica que la nueva memoria refina o reemplaza con mayor precisión a la existente.
	RelationRefines Relation = "refines"
	// RelationUnrelated indica que ambas memorias coexisten sin conflicto.
	RelationUnrelated Relation = "unrelated"
	// RelationDuplicates indica duplicación equivalente.
	RelationDuplicates Relation = "duplicates"
)

const (
	contradictionConfidenceThreshold = 0.75
	contradictionCandidateLimit      = 5
)

// Judgment es el dictamen devuelto por un ContradictionJudge.
type Judgment struct {
	Relation   Relation `json:"relation"`
	Confidence float64  `json:"confidence"`
	Reason     string   `json:"reason"`
}

// ContradictionJudge evalúa si una memoria candidata reemplaza o contradice a otra existente.
type ContradictionJudge interface {
	Judge(ctx context.Context, existing, candidate store.Memory) (Judgment, error)
}

// ResolutionResult resume el resultado de evaluar contradicciones al guardar o revisar una memoria.
type ResolutionResult struct {
	Memory        store.Memory `json:"memory"`
	SupersededIDs []int64      `json:"superseded_ids,omitempty"`
	JudgedCount   int          `json:"judged_count"`
	UsedJudge     bool         `json:"used_judge"`
}

// LLMContradictionJudge evalúa contradicciones usando un llm.Client con redacción previa obligatoria.
type LLMContradictionJudge struct {
	client   llm.Client
	redactor Redactor
}

// NewLLMContradictionJudge construye un juez basado en LLM (fail-soft cuando LLM está apagado).
func NewLLMContradictionJudge(client llm.Client, redactor Redactor) *LLMContradictionJudge {
	if client == nil {
		client = llm.NoopClient{}
	}
	if redactor == nil {
		redactor = RedactorFunc(redact.Redact)
	}
	return &LLMContradictionJudge{client: client, redactor: redactor}
}

// Judge redacta ambas memorias y consulta al LLM por relación estricta en JSON.
func (j *LLMContradictionJudge) Judge(ctx context.Context, existing, candidate store.Memory) (Judgment, error) {
	if j == nil || !j.client.Enabled() {
		return Judgment{Relation: RelationUnrelated}, nil
	}

	redExisting, err := j.redactor.Redact(existing.Content)
	if err != nil {
		return Judgment{}, fmt.Errorf("memory: redact existing for judge: %w", err)
	}
	redCandidate, err := j.redactor.Redact(candidate.Content)
	if err != nil {
		return Judgment{}, fmt.Errorf("memory: redact candidate for judge: %w", err)
	}

	payload, err := json.Marshal(struct {
		Existing  string `json:"existing"`
		Candidate string `json:"candidate"`
	}{
		Existing:  redExisting.Text,
		Candidate: redCandidate.Text,
	})
	if err != nil {
		return Judgment{}, fmt.Errorf("memory: marshal judge payload: %w", err)
	}

	resp, err := j.client.Complete(ctx, llm.CompletionRequest{
		SystemPrompt: "Compare the existing engineering memory against the new candidate memory. Reply ONLY with strict JSON: {\"relation\":\"contradicts|refines|unrelated|duplicates\",\"confidence\":0.0-1.0,\"reason\":\"short reason\"}.",
		UserPrompt:   string(payload),
		Temperature:  0.0,
		MaxTokens:    200,
	})
	if err != nil {
		return Judgment{}, err
	}

	var parsed Judgment
	if err := json.Unmarshal([]byte(llm.StripCodeFence(resp.Content)), &parsed); err != nil {
		return Judgment{}, fmt.Errorf("memory: decode judge json: %w", err)
	}
	parsed.Relation = normalizeRelation(parsed.Relation)
	if parsed.Confidence < 0 {
		parsed.Confidence = 0
	}
	if parsed.Confidence > 1 {
		parsed.Confidence = 1
	}
	return parsed, nil
}

func normalizeRelation(r Relation) Relation {
	switch Relation(strings.ToLower(strings.TrimSpace(string(r)))) {
	case RelationContradicts:
		return RelationContradicts
	case RelationRefines:
		return RelationRefines
	case RelationDuplicates:
		return RelationDuplicates
	default:
		return RelationUnrelated
	}
}
