# ADR-0006 — Redacción de secretos por regex con placeholders

**Fecha:** 2026-08-05 · **Estado:** aceptado · **Cambio:** sprint-1-wallet

## Contexto

RF-13: ninguna memoria persistida puede contener secretos (API keys,
credenciales, tokens). RNF-10: el punto único de redacción vive en el
dominio (`memory.Service`, T-13) ANTES de persistir — el store nunca
redacta. v0.1 sin redactor ML: regex estilo gitleaks son suficientes y
deterministas.

## Decisión

`internal/redact` (paquete hoja, sin deps) con 11 reglas embebidas
(design §6, tabla v0.1) y placeholders `{{TIPO}}` que preservan el
patrón del secreto sin el valor (§7.2: `{{API_KEY}}`, `{{PRIVATE_KEY}}`,
`{{DB_URI}}`, `{{UPPER(clave)}}`...). Reglas:

1. PEM private key (hasta END, DOTALL) → `{{PRIVATE_KEY}}`
2. `sk-ant-*` → `{{ANTHROPIC_KEY}}` · 3. `sk-proj-*` → `{{OPENAI_KEY}}`
4. `sk-*` genérica → `{{OPENAI_KEY}}` · 5. `ghp_/gho_/...` → `{{GITHUB_TOKEN}}`
6. `AKIA...` → `{{AWS_ACCESS_KEY_ID}}` · 7. `aws_secret_access_key=` → `{{AWS_SECRET_ACCESS_KEY}}`
8. `xox[baprs]-` → `{{SLACK_TOKEN}}` · 9. `AIza...` → `{{GOOGLE_API_KEY}}`
10. URIs `postgres|mysql|mongodb(+srv)://` → `{{DB_URI}}`
11. `key=valor` genérico (`api_key|apikey|secret|password|passwd|token|jwt`) → `{{UPPER(clave)}}`

Mecánica (design §6): orden específica → genérica; primer match por
POSICIÓN gana; avance desde el final del match (sin solapes); min-length
8 por regla (defensa anti false positives); tope de 1000 reemplazos por
texto (textos patológicos se redactan parcialmente, documentado).
`Redact(input) (Redaction{Text,Hits}, error)` nunca falla en runtime
(regex precompiladas; el error queda para la forma del contrato).

Detalles de implementación (desvíos menores del design, por RE2):
- El charset de valores de la regla 11 incluye `:/@?#&=+%!~` para
  consumir URIs/URLs completas como valor — evita la fuga
  `db_password: postgres://user:pass@host` (la regla db-uri matchea
  después porque la key empieza antes; sin esto, la URI quedaría
  parcialmente visible). El placeholder resultante es `{{PASSWORD}}`
  (captura `password` dentro de `db_password`).
- RE2 no tiene lookbehind: en vez de `\b` (que rompería `db_password`),
  se prioriza el consumo completo del valor.
- "jwt" se agregó al alternation de la regla 11 (tokens JWT); una regla
  dedicada de JWT desnudo quedó FUERA de v0.1 (el design fija 11 reglas)
  — revisitar si el dogfooding encuentra fugas.
- Valores con espacios no se capturan completos (el charset excluye
  espacios): pasphrases `password=mi frase secreta` redactan solo la
  primera palabra. Limitación aceptada en v0.1.

## Consecuencias

- Over-redactación aceptada (p.ej. hostnames de DB en ejemplos de
  config) — costo bajo frente al riesgo de fuga.
- El test de fuga (T-12/T-14, ES-6) verifica que el valor original NO
  aparece en la salida y que en SQLite solo existe el placeholder.
- Cualquier nuevo tipo de secreto = agregar una regla (tabla `rules`),
  sin tocar la mecánica.
