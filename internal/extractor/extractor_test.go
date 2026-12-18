package extractor

import (
	"context"
	"errors"
	"strings"
	"testing"

	"memwallet/internal/friction"
	"memwallet/internal/llm"
)

type spyLLM struct {
	enabled     bool
	resp        string
	err         error
	lastRequest llm.CompletionRequest
	called      int
}

func (s *spyLLM) Enabled() bool { return s.enabled }

func (s *spyLLM) Complete(_ context.Context, req llm.CompletionRequest) (llm.CompletionResponse, error) {
	s.called++
	s.lastRequest = req
	if s.err != nil {
		return llm.CompletionResponse{}, s.err
	}
	return llm.CompletionResponse{Content: s.resp}, nil
}

func TestExtract_DisabledLLMFallsBackDeterministically(t *testing.T) {
	svc := New(llm.NoopClient{})
	res, err := svc.Extract(context.Background(), Input{
		ProjectID: 1,
		Episode: friction.Episode{
			Detected: true,
			Kind:     "friction",
			Severity: "high",
			Summary:  "error repetido 3x en go test",
			Signals:  []friction.Signal{{Kind: friction.KindRepeatedError, Count: 3, Detail: "error repetido"}},
		},
	})
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if res.UsedLLM || res.FallbackReason != "llm_disabled" {
		t.Fatalf("res inesperado: %+v", res)
	}
	if len(res.Memories) != 1 || res.Memories[0].Type != "lesson" {
		t.Fatalf("memorias inesperadas: %+v", res.Memories)
	}
}

func TestExtract_RedactsBeforeCallingLLM(t *testing.T) {
	const fakeSecret = "ghp_1234567890abcdefghijklmnopqrstuvwxyz"
	spy := &spyLLM{
		enabled: true,
		resp:    "```json\n{\"memories\":[{\"type\":\"lesson\",\"scope\":\"project\",\"content\":\"Nunca hardcodear tokens\",\"tags\":[\"security\"],\"confidence\":0.9}]}\n```",
	}
	svc := New(spy)

	res, err := svc.Extract(context.Background(), Input{
		ProjectID: 1,
		Episode: friction.Episode{
			Detected: true,
			Kind:     "friction",
			Severity: "medium",
			Summary:  "fallo auth con token " + fakeSecret,
			Signals: []friction.Signal{
				{Kind: friction.KindRepeatedError, Count: 3, Detail: "401 usando " + fakeSecret},
			},
		},
		TranscriptTail: "Authorization: Bearer " + fakeSecret,
	})
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if !res.UsedLLM || res.RedactionHits == 0 {
		t.Fatalf("esperaba UsedLLM=true y RedactionHits>0: %+v", res)
	}
	if spy.called != 1 {
		t.Fatalf("spy.called = %d, want 1", spy.called)
	}
	if strings.Contains(spy.lastRequest.UserPrompt, fakeSecret) {
		t.Fatalf("se filtró secreto sin redactar hacia el LLM: %s", spy.lastRequest.UserPrompt)
	}
	if len(res.Memories) != 1 || res.Memories[0].Content != "Nunca hardcodear tokens" {
		t.Fatalf("memorias LLM inesperadas: %+v", res.Memories)
	}
}

func TestExtract_LLMErrorAndBadJSONFallback(t *testing.T) {
	for _, tc := range []struct {
		name   string
		spy    *spyLLM
		reason string
	}{
		{name: "error de red", spy: &spyLLM{enabled: true, err: errors.New("timeout")}, reason: "llm_error"},
		{name: "json inválido", spy: &spyLLM{enabled: true, resp: "no json"}, reason: "llm_invalid_json"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := New(tc.spy)
			res, err := svc.Extract(context.Background(), Input{
				ProjectID: 1,
				Episode: friction.Episode{
					Detected: true,
					Kind:     "friction",
					Severity: "medium",
					Summary:  "search thrashing",
					Signals:  []friction.Signal{{Kind: friction.KindSearchThrashing, Count: 4, Detail: "4 lecturas"}},
				},
			})
			if err != nil {
				t.Fatalf("Extract: %v", err)
			}
			if res.UsedLLM || res.FallbackReason != tc.reason || len(res.Memories) != 1 {
				t.Fatalf("res inesperado: %+v", res)
			}
		})
	}
}
