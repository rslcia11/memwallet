package store

import "strings"

// IsWindowsPath informa si p luce como una ruta absoluta con letra de unidad Windows.
func IsWindowsPath(p string) bool {
	s := strings.TrimSpace(p)
	if len(s) < 2 || s[1] != ':' {
		return false
	}
	c := s[0]
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// NormalizeRootPath canonicaliza root_path para evitar duplicar proyectos en Windows
// por distinta capitalización de letra de unidad o dirección de separadores,
// preservando intacta la sensibilidad a mayúsculas de rutas Unix/WSL.
func NormalizeRootPath(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if IsWindowsPath(s) {
		s = strings.ReplaceAll(s, "/", `\`)
		drive := strings.ToUpper(s[:1])
		rest := s[2:]
		for strings.Contains(rest, `\\`) {
			rest = strings.ReplaceAll(rest, `\\`, `\`)
		}
		s = drive + ":" + rest
		for len(s) > 3 && strings.HasSuffix(s, `\`) {
			s = s[:len(s)-1]
		}
		return s
	}
	for len(s) > 1 && strings.HasSuffix(s, "/") {
		s = s[:len(s)-1]
	}
	return s
}
