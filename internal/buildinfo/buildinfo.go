// Package buildinfo expone metadata de compilación inyectable mediante -ldflags.
package buildinfo

import (
	"fmt"
	"runtime"
)

// Variables de compilación sobre-escribibles con -ldflags "-X memwallet/internal/buildinfo.Version=...".
var (
	Version = "0.1.0"
	Commit  = "dev"
	Date    = "unknown"
)

// Info encapsula los metadatos de versión y plataforma del binario.
type Info struct {
	Version   string `json:"version"`
	Commit    string `json:"commit"`
	Date      string `json:"date"`
	GoVersion string `json:"go_version"`
	OS        string `json:"os"`
	Arch      string `json:"arch"`
}

// Get devuelve un snapshot de la metadata actual de compilación.
func Get() Info {
	return Info{
		Version:   Version,
		Commit:    Commit,
		Date:      Date,
		GoVersion: runtime.Version(),
		OS:        runtime.GOOS,
		Arch:      runtime.GOARCH,
	}
}

// String formatea la metadata en una línea legible para `memwallet version`.
func (i Info) String() string {
	return fmt.Sprintf("memwallet %s (commit=%s, date=%s, go=%s, platform=%s/%s)",
		i.Version, i.Commit, i.Date, i.GoVersion, i.OS, i.Arch)
}
