package daemon_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"memwallet/internal/daemon"
	"memwallet/internal/syncgit"
)

func TestFase3B_HTTPFlowFrictionContradictionsAndSync(t *testing.T) {
	ctx := context.Background()
	_, c := setupDaemon(t)

	repoDir := t.TempDir()
	projectName := filepath.Base(repoDir)

	// 1. Transcript JSONL real con error repetido → POST /v1/episodes/analyze con auto_extract.
	transcriptPath := filepath.Join(repoDir, "trace.jsonl")
	jsonl := strings.Join([]string{
		`{"message":{"content":[{"type":"tool_use","id":"1","name":"Bash","input":{"command":"go test"}}]}}`,
		`{"message":{"content":[{"type":"tool_result","tool_use_id":"1","is_error":true,"content":"undefined: BuildFoo"}]}}`,
		`{"message":{"content":[{"type":"tool_use","id":"2","name":"Bash","input":{"command":"go test"}}]}}`,
		`{"message":{"content":[{"type":"tool_result","tool_use_id":"2","is_error":true,"content":"undefined: BuildFoo"}]}}`,
		`{"message":{"content":[{"type":"tool_use","id":"3","name":"Bash","input":{"command":"go test"}}]}}`,
		`{"message":{"content":[{"type":"tool_result","tool_use_id":"3","is_error":true,"content":"undefined: BuildFoo"}]}}`,
	}, "\n")
	if err := os.WriteFile(transcriptPath, []byte(jsonl), 0o644); err != nil {
		t.Fatalf("WriteFile trace: %v", err)
	}

	analyzed, err := c.AnalyzeEpisodes(ctx, daemon.AnalyzeEpisodesRequest{
		ProjectName:    projectName,
		RootPath:       repoDir,
		TranscriptPath: transcriptPath,
		AutoExtract:    true,
	})
	if err != nil {
		t.Fatalf("AnalyzeEpisodes: %v", err)
	}
	if !analyzed.Detected || analyzed.Episode == nil || len(analyzed.Extracted) != 1 {
		t.Fatalf("AnalyzeEpisodes inesperado: %+v", analyzed)
	}

	// GET /v1/episodes devuelve el episodio guardado.
	epList, err := c.ListEpisodes(ctx, analyzed.Episode.ProjectID, 10)
	if err != nil || epList.Total != 1 {
		t.Fatalf("ListEpisodes = (%+v, %v)", epList, err)
	}

	// 2. Guardar segunda memoria y superseder manualmente → GET /v1/memories/{id}/history.
	mNew, err := c.SaveMemory(ctx, daemon.SaveMemoryRequest{
		ProjectName: projectName,
		RootPath:    repoDir,
		Type:        "lesson",
		Scope:       "project",
		Content:     "siempre correr go vet antes del commit",
	})
	if err != nil {
		t.Fatalf("SaveMemory mNew: %v", err)
	}
	invResp, err := c.InvalidateMemory(ctx, analyzed.Extracted[0].ID, mNew.MemoryID, "reemplazada por regla más precisa")
	if err != nil {
		t.Fatalf("InvalidateMemory: %v", err)
	}
	if invResp.Status != "superseded" {
		t.Fatalf("invResp inesperado: %+v", invResp)
	}
	histResp, err := c.MemoryHistory(ctx, analyzed.Extracted[0].ID)
	if err != nil {
		t.Fatalf("MemoryHistory: %v", err)
	}
	if histResp.Total != 2 || histResp.History[0].InvalidatedBy == nil || *histResp.History[0].InvalidatedBy != mNew.MemoryID {
		t.Fatalf("histResp inesperado: %+v", histResp)
	}

	// 3. Export hacia .memwallet/memory.jsonl e import idempotente en segundo proyecto.
	expResp, err := c.ExportMemories(ctx, daemon.TeamSyncRequest{
		ProjectName: projectName,
		RootPath:    repoDir,
	})
	if err != nil {
		t.Fatalf("ExportMemories: %v", err)
	}
	expectedPath := filepath.Join(repoDir, syncgit.DefaultRelativePath)
	if expResp.Path != expectedPath || expResp.Exported != 1 {
		t.Fatalf("expResp inesperado: %+v", expResp)
	}

	otherRepo := t.TempDir()
	impResp, err := c.ImportMemories(ctx, daemon.TeamSyncRequest{
		ProjectName: filepath.Base(otherRepo),
		RootPath:    otherRepo,
		FilePath:    expectedPath,
	})
	if err != nil {
		t.Fatalf("ImportMemories: %v", err)
	}
	if impResp.Imported != 1 || impResp.Skipped != 0 {
		t.Fatalf("impResp inesperado: %+v", impResp)
	}
	impResp2, err := c.ImportMemories(ctx, daemon.TeamSyncRequest{
		ProjectName: filepath.Base(otherRepo),
		RootPath:    otherRepo,
		FilePath:    expectedPath,
	})
	if err != nil || impResp2.Imported != 0 || impResp2.Skipped != 1 {
		t.Fatalf("impResp2 idempotencia falló: (%+v, %v)", impResp2, err)
	}
}
