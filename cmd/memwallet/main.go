// Command memwallet es la CLI y el daemon local de contabilidad de tokens
// y memoria persistente para agentes de código (v0.1).
//
// La lógica vive en cli.go (testable); este archivo solo despacha. Ver
// `memwallet help` para los subcomandos.
package main

import (
	"os"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, nil))
}
