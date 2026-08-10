// Package daemon implementa el daemon HTTP loopback /v1 de memwallet
// (RF-7, RNF-7): el router (ServeMux de Go 1.22+ con patterns de método),
// los 8 endpoints /v1 (RF-8), las interfaces consumidor de store (seams
// Open/Closed, RNF-2, ADR-0008) y el Client oficial del contrato
// (RNF-4, ADR-0011: CLI y shim consumen /v1, nunca SQL directo).
//
// DI explícita (AGENTS.md, sin singletons): el server recibe un Deps con
// las interfaces chicas de store (implementadas por los repos concretos),
// el wallet.Pricer (seam #1) y el *memory.Service (seam #2, redactor
// inyectado con memory.RedactorFunc(redact.Redact) en la composición
// root). El ServeMux es el seam estructural de la API: agregar un
// endpoint = registrar una ruta (Server.Register), nunca tocar los
// handlers existentes (RNF-4, ADR-0008).
package daemon
