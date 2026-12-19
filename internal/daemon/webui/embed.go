// Package webui embebe el dashboard local offline-first de memwallet sin dependencias externas.
package webui

import _ "embed"

// IndexHTML contiene el dashboard single-file servido en GET / (loopback únicamente).
//
//go:embed index.html
var IndexHTML []byte
