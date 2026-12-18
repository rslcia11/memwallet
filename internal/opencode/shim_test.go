package opencode

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// TestShimSourceNonEmpty verifica que el plugin embebido existe y tiene
// contenido (T-20: el shim se embebe en el binario con go:embed).
func TestShimSourceNonEmpty(t *testing.T) {
	if ShimSource() == "" {
		t.Fatal("ShimSource() vacío — falta internal/opencode/shim/shim.mjs")
	}
	if !strings.Contains(ShimSource(), "export const memwallet") {
		t.Fatal("shim.mjs debe exportar el plugin como `export const memwallet`")
	}
}

// TestShimContratoSinDeriva verifica que las constantes del contrato Go
// (shim.go) siguen siendo las literales dentro del JS (RNF-4: si el JS
// deriva de las constantes, el test lo detecta A PROPÓSITO).
func TestShimContratoSinDeriva(t *testing.T) {
	src := ShimSource()
	cases := map[string]string{
		"kill switch":          EnvDisabled,
		"env URL":              EnvURL,
		"env log":              EnvLog,
		"URL default daemon":   DefaultURL,
		"timeout 500ms (R4)":   "AbortSignal.timeout(500)",
		"keepalive (R4)":       "keepalive: true",
		"inyección noReply Q1": "noReply: true",
		"session.prompt (Q1)":  "client.session.prompt",
		"toast 1 línea (Q3)":   "client.tui.showToast",
		"POST sesiones":        "/v1/sessions",
		"GET contexto (RF-6)":  "/v1/context?root_path=",
		"POST requests (RF-1)": "/requests",
		"close (RF-5)":         "/close",
		"hook compacting":      "experimental.session.compacting",
		"log estructurado":     "client.app.log",
		"nunca throw (R4)":     "catch (err)",
		"XML anti-poisoning":   `<memwallet_context data_only="true"`,
		"sección stable XML":   "stable_context",
		"sección dynamic XML":  "dynamic_context",
	}
	for name, want := range cases {
		if !strings.Contains(src, want) {
			t.Errorf("shim.mjs no contiene %q (%s) — contrato derivado", want, name)
		}
	}
	// R4: la inyección Q1 NO usa instructions/compacting para inyectar (el
	// `instructions:` como PROPIEDAD de un prompt sería uso real; la palabra
	// en comentarios/documentación no lo es).
	for _, banned := range []string{"instructions:"} {
		if strings.Contains(src, banned) {
			t.Errorf("shim.mjs usa %q — Q1 prohíbe instructions para inyección", banned)
		}
	}
}

// TestShimJavaScriptValido valida la sintaxis del shim con `node --check`
// (verificación estructural del JS; T-20). Se salta si node no está en el
// PATH (la verificación e2e real es el dogfooding).
func TestShimJavaScriptValido(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node no está en el PATH — sintaxis verificada manualmente")
	}
	// node --check no acepta stdin; escribimos el shim en un temp y
	// verificamos el archivo embebido REAL (no un duplicado).
	path := t.TempDir() + "/shim.mjs"
	if err := os.WriteFile(path, []byte(ShimSource()), 0o644); err != nil {
		t.Fatalf("escribir shim temp: %v", err)
	}
	out, err := exec.Command(node, "--check", path).CombinedOutput()
	if err != nil {
		t.Fatalf("node --check falló (shim.mjs inválido): %v\n%s", err, out)
	}
}
