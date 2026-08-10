package store

import (
	"context"
	"errors"
	"testing"
)

// Adiciones del Batch 4 (T-15/T-17) por necesidad real del daemon: el
// endpoint GET /v1/context?root_path= y POST /v1/memories necesitan
// resolver el proyecto sin crear una sesión (el daemon nunca toca SQL,
// ADR-0011), y el endpoint de requests necesita el modelo de la sesión.
// Estas adiciones son ADITIVAS: no modifican comportamiento existente.

// --- ProjectRepo (nuevo, Batch 4) ---------------------------------------

// TestProjectByRootPath cubre la resolución por root_path (UNIQUE en
// 0001_init) — la forma no ambigua de identificar un proyecto.
func TestProjectByRootPath(t *testing.T) {
	s := setupStore(t)
	repo := NewProjectRepo(s.DB())
	sessRepo := NewSessionRepo(s.DB())

	t.Run("resuelve un proyecto creado por CreateSession", func(t *testing.T) {
		sess := mustSession(t, sessRepo, CreateSessionParams{
			ProjectName: "personal", RootPath: `C:\projects\personal`,
			Agent: "opencode", Model: "kimi-k3",
		})
		p, err := repo.ProjectByRootPath(context.Background(), `C:\projects\personal`)
		if err != nil {
			t.Fatalf("ProjectByRootPath() error = %v", err)
		}
		if p.ID != sess.ProjectID || p.Name != "personal" || p.RootPath != `C:\projects\personal` {
			t.Errorf("proyecto = %+v, want id=%d name=personal", p, sess.ProjectID)
		}
		if p.CreatedAt.IsZero() {
			t.Error("created_at sin asignar")
		}
	})

	t.Run("root_path inexistente → ErrNotFound", func(t *testing.T) {
		_, err := repo.ProjectByRootPath(context.Background(), `C:\no\existe`)
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("error = %v, want ErrNotFound", err)
		}
	})

	t.Run("root_path vacío → ErrInvalid", func(t *testing.T) {
		_, err := repo.ProjectByRootPath(context.Background(), "")
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("error = %v, want ErrInvalid", err)
		}
	})
}

// TestProjectByName cubre la resolución por name. projects.name NO es
// UNIQUE en v0.1 (nota apply B1 #3): con varios matches devuelve el más
// reciente — comportamiento documentado, fallback del daemon.
func TestProjectByName(t *testing.T) {
	s := setupStore(t)
	repo := NewProjectRepo(s.DB())
	sessRepo := NewSessionRepo(s.DB())

	mustSession(t, sessRepo, CreateSessionParams{
		ProjectName: "personal", RootPath: `C:\projects\personal`,
		Agent: "opencode", Model: "kimi-k3",
	})
	latest := mustSession(t, sessRepo, CreateSessionParams{
		ProjectName: "personal", RootPath: `C:\projects\personal-v2`,
		Agent: "opencode", Model: "kimi-k3",
	})

	t.Run("name único devuelve el proyecto", func(t *testing.T) {
		p, err := repo.ProjectByName(context.Background(), "personal")
		if err != nil {
			t.Fatalf("ProjectByName() error = %v", err)
		}
		if p.ID == 0 || p.Name != "personal" {
			t.Errorf("proyecto = %+v", p)
		}
	})

	t.Run("name duplicado → el más reciente", func(t *testing.T) {
		p, err := repo.ProjectByName(context.Background(), "personal")
		if err != nil {
			t.Fatalf("ProjectByName() error = %v", err)
		}
		if p.ID != latest.ProjectID {
			t.Errorf("ProjectByName() = id %d, want el más reciente %d", p.ID, latest.ProjectID)
		}
	})

	t.Run("name inexistente → ErrNotFound", func(t *testing.T) {
		_, err := repo.ProjectByName(context.Background(), "no-existe")
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("error = %v, want ErrNotFound", err)
		}
	})
}

// TestProjectByID cubre la resolución por id (adición Batch 4): la usa
// GET /v1/memories?project_id= para responder 404 si el proyecto filtrado
// no existe (design §3 "404 proyecto").
func TestProjectByID(t *testing.T) {
	s := setupStore(t)
	repo := NewProjectRepo(s.DB())

	p, err := repo.UpsertProject(context.Background(), "personal", `C:\projects\personal`)
	if err != nil {
		t.Fatalf("UpsertProject() error = %v", err)
	}

	t.Run("id existente devuelve el proyecto", func(t *testing.T) {
		got, err := repo.ProjectByID(context.Background(), p.ID)
		if err != nil {
			t.Fatalf("ProjectByID() error = %v", err)
		}
		if got.ID != p.ID || got.Name != "personal" || got.RootPath != `C:\projects\personal` {
			t.Errorf("ProjectByID = %+v, want id=%d", got, p.ID)
		}
	})

	t.Run("id inexistente → ErrNotFound", func(t *testing.T) {
		_, err := repo.ProjectByID(context.Background(), 999999)
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("error = %v, want ErrNotFound", err)
		}
	})
}

// TestUpsertProject cubre el upsert por root_path: crea si no existe y
// actualiza el name si ya existe (misma semántica que CreateSession).
func TestUpsertProject(t *testing.T) {
	s := setupStore(t)
	repo := NewProjectRepo(s.DB())

	t.Run("crea proyecto nuevo", func(t *testing.T) {
		p, err := repo.UpsertProject(context.Background(), "nuevo", `C:\projects\nuevo`)
		if err != nil {
			t.Fatalf("UpsertProject() error = %v", err)
		}
		if p.ID == 0 || p.Name != "nuevo" || p.RootPath != `C:\projects\nuevo` {
			t.Errorf("proyecto = %+v", p)
		}
	})

	t.Run("mismo root_path actualiza el name (no duplica)", func(t *testing.T) {
		p1, err := repo.UpsertProject(context.Background(), "nuevo", `C:\projects\nuevo`)
		if err != nil {
			t.Fatalf("UpsertProject() error = %v", err)
		}
		p2, err := repo.UpsertProject(context.Background(), "nuevo (renombrado)", `C:\projects\nuevo`)
		if err != nil {
			t.Fatalf("UpsertProject() error = %v", err)
		}
		if p1.ID != p2.ID {
			t.Errorf("upsert creó proyecto duplicado: %d vs %d", p1.ID, p2.ID)
		}
		if p2.Name != "nuevo (renombrado)" {
			t.Errorf("name = %q, want actualizado", p2.Name)
		}
		var count int
		if err := s.DB().QueryRow(`SELECT COUNT(*) FROM projects WHERE root_path = ?`,
			`C:\projects\nuevo`).Scan(&count); err != nil {
			t.Fatalf("count: %v", err)
		}
		if count != 1 {
			t.Errorf("count = %d, want 1 fila", count)
		}
	})

	t.Run("params vacíos → ErrInvalid", func(t *testing.T) {
		_, err := repo.UpsertProject(context.Background(), "", "")
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("error = %v, want ErrInvalid", err)
		}
	})
}

// --- SessionByID (adición Batch 4) ---------------------------------------

// TestSessionByID cubre la lectura de la sesión completa: el daemon la
// usa en POST /v1/sessions/{id}/requests para conocer el modelo (el
// request no duplica model, design §2) y el estado abierto/cerrado.
func TestSessionByID(t *testing.T) {
	s := setupStore(t)
	repo := NewSessionRepo(s.DB())

	sess := mustSession(t, repo, CreateSessionParams{
		ProjectName: "personal", RootPath: `C:\projects\personal`,
		Agent: "opencode", Model: "kimi-k3",
	})

	t.Run("sesión abierta", func(t *testing.T) {
		got, err := repo.SessionByID(context.Background(), sess.ID)
		if err != nil {
			t.Fatalf("SessionByID() error = %v", err)
		}
		if got.ID != sess.ID || got.ProjectID != sess.ProjectID {
			t.Errorf("SessionByID = %+v, want id=%d project=%d", got, sess.ID, sess.ProjectID)
		}
		if got.Agent != "opencode" || got.Model != "kimi-k3" {
			t.Errorf("agent/model = %q/%q", got.Agent, got.Model)
		}
		if got.EndedAt != nil {
			t.Errorf("ended_at = %v, want nil (abierta)", got.EndedAt)
		}
	})

	t.Run("sesión cerrada → ended_at seteado", func(t *testing.T) {
		if _, err := repo.CloseSession(context.Background(), sess.ID, ""); err != nil {
			t.Fatalf("CloseSession() error = %v", err)
		}
		got, err := repo.SessionByID(context.Background(), sess.ID)
		if err != nil {
			t.Fatalf("SessionByID() error = %v", err)
		}
		if got.EndedAt == nil {
			t.Fatal("ended_at = nil, want seteado tras cerrar")
		}
	})

	t.Run("id inexistente → ErrNotFound", func(t *testing.T) {
		_, err := repo.SessionByID(context.Background(), 999999)
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("error = %v, want ErrNotFound", err)
		}
	})
}

// --- Store.Ping (adición Batch 4) ----------------------------------------

// TestStorePing cubre la verificación de vida de la DB que usa el
// endpoint GET /v1/health (design §3: "500 si DB caída").
func TestStorePing(t *testing.T) {
	s := setupStore(t)
	if err := s.Ping(); err != nil {
		t.Errorf("Ping() error = %v, want nil", err)
	}
}
