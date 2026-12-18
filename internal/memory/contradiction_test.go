package memory

import (
	"context"
	"errors"
	"strings"
	"testing"

	"memwallet/internal/llm"
	"memwallet/internal/redact"
	"memwallet/internal/store"
)

type spyJudgeLLM struct {
	enabled bool
	resp    string
	err     error
	lastReq llm.CompletionRequest
}

func (s *spyJudgeLLM) Enabled() bool { return s.enabled }

func (s *spyJudgeLLM) Complete(_ context.Context, req llm.CompletionRequest) (llm.CompletionResponse, error) {
	s.lastReq = req
	if s.err != nil {
		return llm.CompletionResponse{}, s.err
	}
	return llm.CompletionResponse{Content: s.resp}, nil
}

type fakeJudge struct {
	judgment Judgment
	err      error
	calls    int
}

func (f *fakeJudge) Judge(_ context.Context, _, _ store.Memory) (Judgment, error) {
	f.calls++
	return f.judgment, f.err
}

func TestLLMContradictionJudge_RedactsBeforeLLM(t *testing.T) {
	const secret = "sk-ant-abcdefghijklmnopqrstuvwxyz123456"
	spy := &spyJudgeLLM{
		enabled: true,
		resp:    "```json\n{\"relation\":\"contradicts\",\"confidence\":0.92,\"reason\":\"cambia backend\"}\n```",
	}
	j := NewLLMContradictionJudge(spy, RedactorFunc(redact.Redact))
	res, err := j.Judge(context.Background(),
		store.Memory{Content: "usar token " + secret + " en redis"},
		store.Memory{Content: "usar token " + secret + " en sqlite"},
	)
	if err != nil {
		t.Fatalf("Judge: %v", err)
	}
	if strings.Contains(spy.lastReq.UserPrompt, secret) {
		t.Fatalf("secreto enviado sin redactar al LLM: %s", spy.lastReq.UserPrompt)
	}
	if res.Relation != RelationContradicts || res.Confidence != 0.92 {
		t.Fatalf("Judgment inesperado: %+v", res)
	}

	disabled := NewLLMContradictionJudge(llm.NoopClient{}, nil)
	unrel, err := disabled.Judge(context.Background(), store.Memory{Content: "a"}, store.Memory{Content: "b"})
	if err != nil || unrel.Relation != RelationUnrelated {
		t.Fatalf("disabled Judge = (%+v, %v)", unrel, err)
	}
}

func TestService_ContradictionResolutionSupersedeAndHistory(t *testing.T) {
	svc, s := setupService(t)
	ctx := context.Background()
	proj, err := store.NewProjectRepo(s.DB()).UpsertProject(ctx, "personal", `C:\repo\personal`)
	if err != nil {
		t.Fatalf("UpsertProject: %v", err)
	}

	oldMem, err := svc.SaveMemory(ctx, store.SaveMemoryParams{
		ProjectID: proj.ID,
		Type:      "decision",
		Scope:     "project",
		Source:    "manual",
		Content:   "persistencia principal usando postgres externo",
	})
	if err != nil {
		t.Fatalf("SaveMemory old: %v", err)
	}

	// Caso 1: confianza baja (<0.75) NO invalida.
	svc.WithJudge(&fakeJudge{judgment: Judgment{Relation: RelationContradicts, Confidence: 0.50}})
	midRes, err := svc.SaveMemoryAndResolve(ctx, store.SaveMemoryParams{
		ProjectID: proj.ID,
		Type:      "decision",
		Scope:     "project",
		Source:    "manual",
		Content:   "evaluando sqlite para persistencia principal",
	})
	if err != nil {
		t.Fatalf("SaveMemoryAndResolve mid: %v", err)
	}
	if len(midRes.SupersededIDs) != 0 {
		t.Fatalf("no debía invalidar con confidence 0.50: %+v", midRes.SupersededIDs)
	}

	// Caso 2: error del juez es fail-soft y guarda igual.
	svc.WithJudge(&fakeJudge{err: errors.New("timeout")})
	errRes, err := svc.SaveMemoryAndResolve(ctx, store.SaveMemoryParams{
		ProjectID: proj.ID,
		Type:      "decision",
		Scope:     "project",
		Source:    "manual",
		Content:   "persistencia local en estudio",
	})
	if err != nil || errRes.Memory.ID == 0 {
		t.Fatalf("fail-soft esperado, got (%+v, %v)", errRes, err)
	}

	// Caso 2b: relación unrelated/independent con alta confianza (0.95) deja memorias activas intactas (REQ-C1).
	svc.WithJudge(&fakeJudge{judgment: Judgment{Relation: RelationUnrelated, Confidence: 0.95}})
	unrelRes, err := svc.SaveMemoryAndResolve(ctx, store.SaveMemoryParams{
		ProjectID: proj.ID,
		Type:      "fact",
		Scope:     "project",
		Source:    "manual",
		Content:   "persistencia auditoría mantiene métricas separadas",
	})
	if err != nil {
		t.Fatalf("SaveMemoryAndResolve unrelated: %v", err)
	}
	if len(unrelRes.SupersededIDs) != 0 {
		t.Fatalf("relación unrelated no debía invalidar ninguna memoria: %+v", unrelRes.SupersededIDs)
	}
	if stillActive, aErr := svc.MemoryByID(ctx, oldMem.ID); aErr != nil || stillActive.InvalidatedAt != nil {
		t.Fatalf("oldMem debía seguir activa tras unrelated: (%+v, %v)", stillActive, aErr)
	}

	// Caso 3: contradicción con confianza alta (>=0.75) invalida la previa coincidente en FTS5.
	svc.WithJudge(&fakeJudge{judgment: Judgment{Relation: RelationContradicts, Confidence: 0.90}})
	newRes, err := svc.SaveMemoryAndResolve(ctx, store.SaveMemoryParams{
		ProjectID: proj.ID,
		Type:      "decision",
		Scope:     "project",
		Source:    "manual",
		Content:   "persistencia principal usando sqlite embebido en lugar de postgres",
	})
	if err != nil {
		t.Fatalf("SaveMemoryAndResolve new: %v", err)
	}
	if len(newRes.SupersededIDs) == 0 {
		t.Fatalf("esperaba al menos una memoria invalidada, got %+v", newRes)
	}

	gotOld, err := svc.MemoryByID(ctx, oldMem.ID)
	if err != nil {
		t.Fatalf("MemoryByID(old): %v", err)
	}
	if gotOld.InvalidatedAt == nil || gotOld.InvalidatedBy == nil || *gotOld.InvalidatedBy != newRes.Memory.ID {
		t.Fatalf("oldMem debía quedar invalidada por %d: %+v", newRes.Memory.ID, gotOld)
	}

	hist, err := svc.History(ctx, oldMem.ID)
	if err != nil {
		t.Fatalf("History: %v", err)
	}
	if len(hist) < 2 {
		t.Fatalf("len(hist) = %d, want >= 2", len(hist))
	}
}
