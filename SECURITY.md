# Política de Seguridad

## Modelo de seguridad de `memwallet`

`memwallet` está diseñado como herramienta **local-first y sin telemetría**:

- **Loopback estricto**: el daemon HTTP escucha únicamente en `127.0.0.1` (`ADR-0001`). No expone puertos a la red local ni a Internet.
- **Datos locales**: la base de datos SQLite y los archivos de configuración residen en `~/.memwallet/` (o `MEMWALLET_HOME`).
- **Redacción previa obligatoria**: `internal/redact` sanea claves API, tokens y credenciales antes de persistir memorias o de enviar cualquier texto a un proveedor externo.
- **Anti-memory-poisoning (OWASP LLM01)**: las memorias recuperadas se inyectan dentro de bloques XML declarativos `<memwallet_context data_only="true">` con escape de etiquetas y detección de payloads imperativos (`internal/memory/guard.go`).
- **LLM y embeddings apagados por defecto**: sin configurar `MEMWALLET_LLM_URL` ni `MEMWALLET_EMBED_URL`, ningún dato sale de tu máquina.
- **Dashboard offline**: la interfaz web embebida aplica CSP estricta (`default-src 'self'`), `X-Frame-Options: DENY` y `X-Content-Type-Options: nosniff`, sin recursos externos.
- **Instaladores verificados**: `scripts/install.sh` y `scripts/install.ps1` validan checksums SHA-256 antes de instalar binarios.

## Reportar una vulnerabilidad

Si encontrás una vulnerabilidad de seguridad (fuga de secretos en redacción, escape XML en framing de contexto, bypass en merge de configuración o problema de exposición HTTP):

1. **No abras un issue público** con detalles explotables ni secretos reales.
2. Usá **GitHub Security Advisories** en el repositorio (`Security` → `Report a vulnerability` en [rslcia11/memwallet](https://github.com/rslcia11/memwallet/security)).
3. Incluí pasos mínimos de reproducción, versión (`memwallet version`), sistema operativo y comportamiento esperado vs observado.

Respondemos lo antes posible para evaluar el impacto, coordinar la corrección y publicar el parche.
