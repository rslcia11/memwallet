package redact

import (
	"strings"
	"testing"
)

// --- T-12: tests table-driven de las 11 reglas (RF-13, RNF-10, ES-6) --------

func TestRedactRules(t *testing.T) {
	tests := []struct {
		name          string
		input         string
		wantPh        string // placeholder esperado en la salida
		secret        string // el valor NO debe aparecer en la salida (ES-6)
		wantHits      int
		wantUnchanged bool // texto normal sin matches
	}{
		{
			name:     "1: llave privada PEM completa",
			input:    "-----BEGIN RSA PRIVATE KEY-----\nMIIEowIBAAKCAQEA7dAqRj7secret\n-----END RSA PRIVATE KEY-----",
			wantPh:   "{{PRIVATE_KEY}}",
			secret:   "MIIEowIBAAKCAQEA7dAqRj7secret",
			wantHits: 1,
		},
		{
			name:     "2: llave Anthropic sk-ant",
			input:    "key sk-ant-api03-abcdefghijklmnopqrstuvwxyz1234567890 guardada",
			wantPh:   "{{ANTHROPIC_KEY}}",
			secret:   "sk-ant-api03-abcdefghijklmnopqrstuvwxyz1234567890",
			wantHits: 1,
		},
		{
			name:     "3: llave OpenAI sk-proj",
			input:    "sk-proj-abcdefghijklmnopqrstuvwxyz1234567890",
			wantPh:   "{{OPENAI_KEY}}",
			secret:   "sk-proj-abcdefghijklmnopqrstuvwxyz1234567890",
			wantHits: 1,
		},
		{
			name:     "4: sk genérica OpenAI",
			input:    "token sk-abcd1234abcd1234abcd1234abcd1234abcd1234 fin",
			wantPh:   "{{OPENAI_KEY}}",
			secret:   "sk-abcd1234abcd1234abcd1234abcd1234abcd1234",
			wantHits: 1,
		},
		{
			name:     "5: GitHub token ghp",
			input:    "ghp_ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstu",
			wantPh:   "{{GITHUB_TOKEN}}",
			secret:   "ghp_ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstu",
			wantHits: 1,
		},
		{
			name:     "6: AWS access key AKIA",
			input:    "aws_access_key_id=AKIAIOSFODNN7EXAMPLE",
			wantPh:   "{{AWS_ACCESS_KEY_ID}}",
			secret:   "AKIAIOSFODNN7EXAMPLE",
			wantHits: 1,
		},
		{
			name:     "7: AWS secret access key",
			input:    "aws_secret_access_key = wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY",
			wantPh:   "{{AWS_SECRET_ACCESS_KEY}}",
			secret:   "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY",
			wantHits: 1,
		},
		{
			name:     "8: Slack token xox",
			input:    "token " + "xoxb" + "-123456789012-abcdefghijklmn listo",
			wantPh:   "{{SLACK_TOKEN}}",
			secret:   "xoxb" + "-123456789012-abcdefghijklmn",
			wantHits: 1,
		},
		{
			name:     "9: Google API key AIza",
			input:    "AIzaSyD4e9vx8yW1a2b3c4d5e6f7g8h9i0j1k2l3m4",
			wantPh:   "{{GOOGLE_API_KEY}}",
			secret:   "AIzaSyD4e9vx8yW1a2b3c4d5e6f7g8h9i0j1k2l3m4",
			wantHits: 1,
		},
		{
			name:     "10: URI de base de datos con credenciales",
			input:    "conexion: postgres://admin:miPasswordSecreta@db.example.com:5432/app",
			wantPh:   "{{DB_URI}}",
			secret:   "miPasswordSecreta",
			wantHits: 1,
		},
		{
			name:     "10b: mysql URI con credenciales",
			input:    "mysql://root:s3cr3t0!@localhost:3306/prod",
			wantPh:   "{{DB_URI}}",
			secret:   "s3cr3t0!",
			wantHits: 1,
		},
		{
			name:     "11: password = valor",
			input:    "const password = \"hunter2hunter2\"",
			wantPh:   "{{PASSWORD}}",
			secret:   "hunter2hunter2",
			wantHits: 1,
		},
		{
			name:     "11b: api_key con valor",
			input:    "api_key=AbCdEfGh12345678",
			wantPh:   "{{API_KEY}}",
			secret:   "AbCdEfGh12345678",
			wantHits: 1,
		},
		{
			name:     "11c: secret con dos puntos",
			input:    "secret: XyZ9876543210AbCdEfGh",
			wantPh:   "{{SECRET}}",
			secret:   "XyZ9876543210AbCdEfGh",
			wantHits: 1,
		},
		{
			name:     "11d: jwt explícito",
			input:    "auth jwt=eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.SflKxwRJSMeKKF2QT4fwpMeJf36POk6yJV_adQssw5c fin",
			wantPh:   "{{JWT}}",
			secret:   "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9",
			wantHits: 1,
		},
		{
			name:          "texto normal sin secretos: sin cambios",
			input:         "El proyecto usa Go 1.26 y SQLite. La clave del exito es iterar rapido.",
			wantPh:        "La clave del exito",
			wantHits:      0,
			wantUnchanged: true,
		},
		{
			name:     "min-length: valor corto no se redacta",
			input:    "password=abc1234",
			wantPh:   "password=abc1234",
			wantHits: 0,
		},
		{
			name:     "entrada vacia",
			input:    "",
			wantPh:   "",
			wantHits: 0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Redact(tt.input)
			if err != nil {
				t.Fatalf("Redact() error = %v (nunca falla en runtime)", err)
			}
			if got.Hits != tt.wantHits {
				t.Errorf("Redact().Hits = %d, want %d", got.Hits, tt.wantHits)
			}
			if !strings.Contains(got.Text, tt.wantPh) {
				t.Errorf("Redact().Text = %q, no contiene %q", got.Text, tt.wantPh)
			}
			if tt.secret != "" && strings.Contains(got.Text, tt.secret) {
				t.Errorf("FUGA (ES-6): el secreto %q aparece en la salida redactada: %q", tt.secret, got.Text)
			}
			if tt.wantUnchanged && got.Text != tt.input {
				t.Errorf("Redact() modificó texto normal: %q → %q", tt.input, got.Text)
			}
		})
	}
}

// TestRedactOverlaps verifica la prioridad posición + específico primero:
// - un sk-ant dentro de un PEM lo gana el PEM (empieza antes)
// - en empate de posición, la regla más específica (orden de tabla) gana
func TestRedactOverlaps(t *testing.T) {
	t.Run("PEM gana a secreto embebido", func(t *testing.T) {
		input := "-----BEGIN PRIVATE KEY-----\nsk-ant-abcdefghijklmnopqrstuvwxyz1234567890\n-----END PRIVATE KEY-----"
		got, err := Redact(input)
		if err != nil {
			t.Fatalf("Redact() error = %v", err)
		}
		if got.Hits != 1 {
			t.Errorf("Hits = %d, want 1", got.Hits)
		}
		if !strings.Contains(got.Text, "{{PRIVATE_KEY}}") {
			t.Errorf("Text = %q, want {{PRIVATE_KEY}}", got.Text)
		}
		if strings.Contains(got.Text, "sk-ant-") {
			t.Errorf("FUGA: sk-ant quedó dentro del placeholder PEM: %q", got.Text)
		}
	})

	t.Run("empate de posicion: sk-ant (especifica) gana a sk generica", func(t *testing.T) {
		input := "sk-ant-abcdefghijklmnopqrstuvwxyz1234567890"
		got, err := Redact(input)
		if err != nil {
			t.Fatalf("Redact() error = %v", err)
		}
		if got.Hits != 1 || !strings.Contains(got.Text, "{{ANTHROPIC_KEY}}") {
			t.Errorf("Text = %q Hits = %d, want {{ANTHROPIC_KEY}}", got.Text, got.Hits)
		}
		if strings.Contains(got.Text, "{{OPENAI_KEY}}") {
			t.Errorf("Text = %q, no debe ser {{OPENAI_KEY}} (regla generica)", got.Text)
		}
	})

	t.Run("multiple secretos en un texto", func(t *testing.T) {
		input := "postgres://user:pass@db AKIAIOSFODNN7EXAMPLE"
		got, err := Redact(input)
		if err != nil {
			t.Fatalf("Redact() error = %v", err)
		}
		if got.Hits != 2 {
			t.Errorf("Hits = %d, want 2", got.Hits)
		}
		for _, ph := range []string{"{{DB_URI}}", "{{AWS_ACCESS_KEY_ID}}"} {
			if !strings.Contains(got.Text, ph) {
				t.Errorf("Text = %q, no contiene %q", got.Text, ph)
			}
		}
	})
}

// TestRedactDBPasswordSinFuga cubre el caso de fuga potencial:
// "db_password: postgres://user:pass@host" debe redactarse COMPLETO
// (la regla 11 consume la URI entera como valor, con la clave capturada
// como "password" dentro de "db_password"), nunca dejar "user:pass"
// visible (ES-6).
func TestRedactDBPasswordSinFuga(t *testing.T) {
	input := "db_password: postgres://admin:superSecret1@db.internal:5432/prod"
	got, err := Redact(input)
	if err != nil {
		t.Fatalf("Redact() error = %v", err)
	}
	if got.Hits != 1 {
		t.Errorf("Hits = %d, want 1", got.Hits)
	}
	if !strings.Contains(got.Text, "{{PASSWORD}}") {
		t.Errorf("Text = %q, want placeholder {{PASSWORD}}", got.Text)
	}
	if strings.Contains(got.Text, "superSecret1") {
		t.Errorf("FUGA: credenciales de la URI visibles: %q", got.Text)
	}
	if strings.Contains(got.Text, "postgres") {
		t.Errorf("FUGA: la URI quedó parcialmente visible: %q", got.Text)
	}
}

// TestRedactTope verifica el tope de reemplazos por texto (anti false
// positives en textos patológicos).
func TestRedactTope(t *testing.T) {
	secret := "ghp_" + strings.Repeat("AbCdEfGh", 5) // ghp_ + 40 chars
	input := strings.TrimSpace(strings.Repeat(secret+" ", maxHitsPorTexto+3))

	got, err := Redact(input)
	if err != nil {
		t.Fatalf("Redact() error = %v", err)
	}
	if got.Hits != maxHitsPorTexto {
		t.Errorf("Hits = %d, want tope %d", got.Hits, maxHitsPorTexto)
	}
	// Los que exceden el tope quedan sin redactar (comportamiento documentado).
	if !strings.Contains(got.Text, "ghp_") {
		t.Error("esperaba secretos restantes tras el tope")
	}
}

// TestRedactUnicode verifica que texto con unicode no rompe el scanner.
func TestRedactUnicode(t *testing.T) {
	input := "nota con emojis 🚀 y acentos áéíóú y sin secretos"
	got, err := Redact(input)
	if err != nil {
		t.Fatalf("Redact() error = %v", err)
	}
	if got.Hits != 0 {
		t.Errorf("Hits = %d, want 0", got.Hits)
	}
	if got.Text != input {
		t.Errorf("Text = %q, want sin cambios", got.Text)
	}
}

// TestRedactNuncaFalla verifica la invariante RNF-10: Redact no falla en
// runtime con entradas arbitrarias.
func TestRedactNuncaFalla(t *testing.T) {
	inputs := []string{
		"\x00\x01\x02binary garbage",
		strings.Repeat("sk-", 100000),
		"token=",
		"-----BEGIN PRIVATE KEY-----",
	}
	for _, in := range inputs {
		if _, err := Redact(in); err != nil {
			t.Errorf("Redact(%q) error = %v, nunca debe fallar", in, err)
		}
	}
}
