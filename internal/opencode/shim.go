// Package opencode contiene el shim de OpenCode (T-20/T-21, RF-9, RF-10,
// RNF-6, ADR-0007): el plugin JS best-effort embebido en el binario y el
// instalador de `memwallet connect opencode`.
//
// El shim es JS autocontenido: las rutas /v1 son literales en shim.mjs
// (contrato estable — design §4: "el shim es JS autocontenido con las
// rutas /v1 literales"). Este paquete Go solo lo EMBEBE (go:embed), expone
// las constantes de contrato compartidas (envs, timeout, rutas) y copia el
// archivo al directorio de plugins de opencode (T-21).
package opencode

import _ "embed"

//go:embed shim/shim.mjs
var shimSource []byte

// Constantes de contrato del shim (espejo de las literales en shim.mjs).
// Se referencian en tests estructurales para detectar deriva entre el JS
// y el contrato Go (RNF-4).
const (
	// EnvDisabled es el kill switch del shim: MEMWALLET_DISABLED=1 apaga el
	// plugin sin desinstalarlo (design §7, RF-9).
	EnvDisabled = "MEMWALLET_DISABLED"

	// EnvURL es la base URL del daemon (default DefaultURL, ADR-0001).
	EnvURL = "MEMWALLET_URL"

	// EnvLog es la ruta del log local del shim (default ~/.memwallet/shim.log).
	EnvLog = "MEMWALLET_LOG"

	// EnvPluginsDir sobreescribe el directorio de plugins de opencode
	// (tests/custom; por defecto ~/.config/opencode/plugins).
	EnvPluginsDir = "MEMWALLET_OPENCODE_PLUGINS"

	// DefaultURL es el daemon loopback por defecto (daemon.DefaultAddr).
	DefaultURL = "http://127.0.0.1:4141"

	// TimeoutMS es el timeout por request del shim (R4: 500ms, design §7).
	TimeoutMS = 500
)

// ShimSource devuelve el código fuente del plugin (shim.mjs embebido). El
// binario es la única fuente de verdad del shim: instalar = copiar este
// texto al directorio de plugins (T-21), nunca un archivo suelto.
func ShimSource() string {
	return string(shimSource)
}
