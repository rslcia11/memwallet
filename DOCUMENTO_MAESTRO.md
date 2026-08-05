# Documento Maestro del Proyecto
## Memoria con ciclo de vida + economía de tokens para agentes de código

**Versión:** 0.1 (borrador de trabajo)
**Fecha:** 22 de julio de 2026
**Autores:** Juan (fundador) + investigación asistida por IA
**Estado:** En auditoría — pendiente de revisión por agentes externos (ver sección 10)

---

## 1. Resumen ejecutivo

Este proyecto nace de un problema medido, no imaginado: en sesiones reales de trabajo con agentes de código (OpenCode + Kimi K3), el ratio de tokens de entrada contra salida alcanzó entre 150:1 y 200:1, muy por encima del rango típico de 30–80:1 de un agente de código bien gestionado. Una sola sesión arrastrada durante dos días llegó a 230.000 tokens de contexto, donde cada mensaje —incluso uno trivial— pagaba el reenvío completo del historial, y cada pausa larga generaba un cache miss de hasta $0.69 por request.

La causa raíz no es el modelo ni el agente: es que **la única forma de mantener contexto de calidad hoy es arrastrar sesiones gigantes**, porque al abrir una sesión nueva el agente pierde todo — decisiones de arquitectura, patrones que ya funcionaban, errores ya resueltos — y hay que re-explicarle todo o pagar un análisis completo del proyecto.

La solución propuesta es una herramienta agnóstica de agente y modelo con **dos pilares inseparables**:

1. **Economía de tokens medible.** Contabilidad de costos por sesión, proyecto y sprint; detección de cache hits/misses; compactación inteligente. El gancho: "mismo trabajo, fracción del costo", demostrable con logs.
2. **Memoria con ciclo de vida.** Captura basada en fricción, patrones canónicos anti-drift, invalidación de contradicciones, decay por uso, y gobernanza SCRUM (sprints, retrospectivas automáticas, promoción/poda). La tesis: *todos saben guardar; nadie sabe olvidar bien*.

El pilar 1 es la propuesta de valor que se ve en la factura. El pilar 2 es el mecanismo que la hace sostenible sin degradar la calidad del trabajo. Ninguno funciona como producto sin el otro.

---

## 2. Origen del problema (datos reales)

Evidencia extraída de la facturación real del fundador (julio 2026, OpenCode + Kimi K3):

- Ratio agregado de entrada:salida de aproximadamente 150–200:1 (~25M tokens de entrada vs ~160k de salida en el período analizado).
- Sesión `2OjeyBtH`: contexto arrastrado desde ~100k hasta 230k tokens durante ~36 horas. Responsable estimado del ~70% del gasto del período.
- Patrón de cache visible en los costos: requests con 200k+ de entrada costaban ~$0.06–0.08 con cache hit, pero $0.32–0.69 en cache miss (retomas de sesión tras inactividad).
- Abundancia de requests con salida de 70–150 tokens (confirmaciones triviales) que igual pagaban el reenvío de 200k+ tokens de entrada.

Diagnóstico de comportamiento (validado con el usuario):

- Las sesiones largas no son un descuido: son la **estrategia racional del usuario** para no perder contexto, porque el traspaso manual entre sesiones es costoso en tiempo y tokens, y las soluciones estáticas (AGENTS.md, CLAUDE.md) son manuales, se desactualizan y los agentes frecuentemente las ignoran.
- El contexto largo produce **drift**: el agente "olvida" cómo resolvió algo al inicio (ej. la forma correcta de conectar a la base de datos) e improvisa variantes peores más adelante. La percepción de que "cambiar de sesión baja la calidad" es cierta solo cuando no hay traspaso de contexto; con traspaso curado, se invierte (efecto "lost in the middle" de contextos enormes).

**Heurísticas del fundador que se convierten en features núcleo:**

1. **Fricción = memorabilidad.** Lo que costó trabajo resolver (múltiples intentos, errores repetidos, mucho tiempo) es exactamente lo que vale la pena recordar. Lo que salió a la primera, no.
2. **Patrones canónicos = anti-drift.** La primera solución que funciona limpio (conexión a BD, estructura de endpoint, manejo de env) debe congelarse como "la forma correcta" y reinyectarse cuando el agente vuelva a tocar ese tema.

---

## 3. Estado del arte (investigación, julio 2026)

### 3.1 Capa de memoria para agentes — mercado general

Frameworks dominantes: **Mem0** (~48k estrellas GitHub, Apache 2.0, extract-and-retrieve, mejor para personalización de chatbots), **Zep/Graphiti** (grafo de conocimiento temporal con ventanas de validez de hechos; Zep retiró la edición Community self-hosted, Graphiti sigue open source), **Letta** (ex-MemGPT, arquitectura tipo sistema operativo: contexto = RAM, memoria archival = disco, el agente autogestiona la paginación), **LangMem** (nativo de LangGraph), **Cognee** (pipeline Extract-Cognify-Load a grafo tipado).

Datos de benchmarks citados públicamente (tomar con cautela, muchos son first-party): Mem0 ~49% en LongMemEval, Zep ~63.8%, con brechas de hasta 15 puntos entre arquitecturas en recuperación temporal. Predicción de mercado circulante: consolidación esperada del sector por fragmentación excesiva.

**Lectura estratégica:** este mercado es para memoria de *aplicaciones/chatbots*. No es nuestro campo de batalla directo, pero define expectativas de arquitectura (extracción automática, búsqueda híbrida, self-hosting).

### 3.2 Capa de memoria para agentes de CÓDIGO — competencia directa

- **agentmemory** (rohitg00, ~13k estrellas, Apache 2.0, TypeScript): memoria persistente para Claude Code, Codex CLI, Cursor, Gemini CLI, OpenCode y clientes MCP. Captura por hooks/MCP/REST, comprime observaciones, indexa con búsqueda híbrida BM25+vector+grafo (fusión RRF), sirve contexto de vuelta. 53 tools MCP, 15 skills, hooks de ciclo de vida (SessionStart, PreCompact, etc.). Instalación real: `npx -y @agentmemory/agentmemory` o `npm install -g @agentmemory/agentmemory`.
- **claude-mem** (thedotmack): captura todo lo que hace el agente, comprime con IA e inyecta contexto en sesiones futuras. Soporta Claude Code, Codex, Gemini, Copilot, OpenCode y más (el nombre engaña: ya no es solo Claude).
- **Supermemory (plugin Claude Code/OpenCode):** cada resumen de compactación se guarda con tag de proyecto; la sesión nueva arranca con el resumen de ayer + perfil + memorias relevantes. Es cloud (los datos salen de tu máquina). Feature "Dynamic Dreaming": consolidación nocturna de memorias.
- **Otros:** MUSE (memoria en Markdown plano + gobernanza multi-rol), Omega (MCP con 25 tools, lecciones y checkpoints), YourMemory (decay biológicamente inspirado — curva de olvido de Ebbinghaus, poda automática de hechos obsoletos, 100% de precisión reportada en memoria stale), lean-ctx (binario Rust, 76 tools MCP, memoria cross-session + compresión).
- **Claude Code nativo:** auto-memory (el agente escribe lo que aprende sin actualizar CLAUDE.md a mano) y arquitectura de memoria de 3 capas con `memory.md` como índice de punteros y "self-healing memory" (el agente reescribe sus propios archivos de memoria al descubrir que una suposición era errónea).

### 3.3 Capa de proxy/compresión de contexto — competencia directa

- **Headroom:** capa de compresión OSS establecida, soporta Anthropic/OpenAI/Gemini; hay solicitudes activas de integrarla como middleware transparente en gestores de proveedores (ej. issue en cc-switch pidiendo exactamente el patrón `Agente → Proxy local → Provider`). El issue documenta que en sesiones típicas de Claude Code/OpenCode, el 60–90% de tokens son tool outputs que el modelo lee una vez y nunca vuelve a referenciar.
- **RTK:** binario único en Rust que comprime la salida de comandos de desarrollo 60–90% antes de que llegue al contexto del agente.
- **llmtrim:** proxy local con *quality gating* — comprime prompts, tool outputs y respuestas, y **revierte cualquier paso que no ahorre tokens** (reporta -31% input / -74% output en 112 casos A/B). El concepto de quality-gate es robable.
- **llm-interactive-proxy:** proxy con compactación de contexto, compresión dinámica de tool outputs, retry/failover, circuit breaker.
- **Proyecto sin nombre identificado en GitHub topics:** reverse proxy local de streaming entre agentes (Claude Code, Cursor, Codex) y APIs (Anthropic, OpenAI, Gemini, MiniMax) que mide cada token + costo USD, compacta contexto y corre **shadow-eval para probar que la calidad se mantuvo**. Es lo más cercano a nuestro pilar 1; hay que localizarlo, instalarlo y auditarlo en la fase de validación.
- **Curiosidad relevante:** existe hasta un proxy que renderiza el contexto a imágenes para que modelos de visión lo lean con ~39% menos tokens. Señal de cuánta creatividad hay en este espacio.

### 3.4 Gateways multi-provider (infraestructura, no competencia)

**LiteLLM** (~54k estrellas, MIT, Python, 100+ providers, usado por Netflix) es el estándar de facto; sufrió un ataque de cadena de suministro en PyPI en marzo 2026 (versiones 1.82.7/1.82.8 con malware roba-credenciales, limpiado en v1.83.0) — lección de seguridad para nosotros. Alternativas: **Bifrost** (Go, el más rápido), Portkey, Kong AI Gateway, OpenRouter (managed). Lectura: el ruteo multi-provider es problema resuelto; no reinventarlo. Si se necesita, integrar o inspirarse en Bifrost (Go, como nosotros).

### 3.5 Los providers se están comiendo la capa básica

Anthropic ya ofrece en su API: **compactación server-side** (resumen automático al acercarse al límite de contexto), **context editing** (limpieza de tool results del lado cliente), **memory tool** (almacenamiento persistente cuyo backend implementa el desarrollador) y **memory stores** gestionados (colecciones de documentos por workspace, montadas como directorio en el sandbox de la sesión, con límite de 2.000 memorias). Su cookbook oficial de context engineering documenta compaction + tool-result clearing + structured note-taking como las tres primitivas.

**Implicación estratégica crítica:** la compactación cruda y la memoria genérica se están volviendo commodity del provider. Competir ahí es perder. El valor defendible está en lo que un provider *no* va a construir: gobernanza de ciclo de vida multi-proveedor, captura por fricción, gestión SCRUM, y contabilidad de costos cross-provider.

### 3.6 Investigación académica y validación del problema

- Paper "Anatomy of Agentic Memory" (arXiv, 2026): análisis sistemático de sistemas de memoria agéntica; concluye que frecuentemente quedan cortos de su promesa teórica, con problemas de saturación de benchmarks, validez de métricas, sensibilidad al modelo base y **overhead de mantenimiento** — exactamente los huecos que atacamos.
- Crítica comunitaria (Reddit, recopilada en análisis de agentmemory): contradicciones sin manejar, memoria procedural obsoleta, crecimiento de almacenamiento, diseño de benchmarks cuestionable, overhead de tokens de la propia memoria, y dudas sobre confiabilidad tras meses de uso.
- Nota sobre la investigación previa del fundador (documento Kimi): las técnicas "SWE-Pruner" y "Focus" con cifras específicas (23–54%, 22.7%) **no fueron verificadas** en esta investigación; tratarlas como no confirmadas hasta localizar los papers. Las ideas subyacentes (skimmer barato que filtra contexto; compresión autónoma periódica) sí son válidas y están implementadas en herramientas reales.

---

## 4. Análisis competitivo honesto

Regla de este documento: **no sobrevender**. La tabla "nadie lo hace" del borrador anterior era falsa en varias celdas y nos restaría credibilidad ante audiencia técnica.

| Capacidad | agentmemory | claude-mem | Supermemory | YourMemory | llmtrim / Headroom | Nosotros |
|---|---|---|---|---|---|---|
| Captura automática de sesiones | Sí | Sí | Sí | Parcial | No (solo compresión) | Sí |
| Búsqueda híbrida (BM25+vector+grafo) | Sí | Parcial | Sí | Grafo | No | Fase 2+ |
| Captura basada en fricción | No | No | No | No | No | **Sí (núcleo)** |
| Decay / poda de memoria stale | No | No | Parcial (Dreaming) | **Sí** | N/A | Sí (por uso + retrospectiva) |
| Invalidación de contradicciones | No | No | No | **Sí (reporta 100%)** | N/A | Sí (con historial de versiones) |
| Gobernanza de ciclo de vida (sprints, retrospectivas, promoción/poda) | No | No | No | No | No | **Sí (tesis)** |
| Contabilidad de costos por sesión/proyecto/sprint | No | No | No | No | Parcial (uno mide costo) | **Sí (núcleo)** |
| Inyección cache-aware (no romper prefijo) | No documentado | No documentado | No documentado | No | Headroom: estabiliza prefijos KV | **Sí (desde día 1)** |
| Quality-gate de compresión | No | No | No | No | **Sí (llmtrim)** | Adoptar el concepto |
| Agnóstico de agente | Sí | Sí | Parcial | MCP | Sí | Sí |
| Local-first | Sí | Sí | **No (cloud)** | Sí | Sí | Sí |
| Binario único sin runtime | No (Node) | No (Node) | No | No | RTK/lean-ctx: sí (Rust) | Sí (Go) |

**Conclusiones:**

1. El espacio de "memoria para agentes de código" está poblado (agentmemory con 13k estrellas es el incumbente) y el de "proxy de compresión" también. Llegar con "otro memory layer" u "otro compresor" es llegar tarde.
2. Nadie integra el ciclo completo: fricción → extracción → inyección cache-aware → validación de contradicciones → decay por uso → gobernanza SCRUM → contabilidad de costos. Cada competidor tiene 1–2 piezas; la integración con gobernanza es el hueco.
3. YourMemory validó que el decay funciona (adoptar curva de olvido reforzada por uso). llmtrim validó el quality-gating (adoptar: toda intervención del proxy debe demostrar ahorro o revertirse). Supermemory validó el flujo de UX deseado (sesión nueva arranca "al día" sin esfuerzo). Robar lo validado, integrar lo que nadie integra.
4. El diferenciador de posicionamiento único que ningún competidor puede copiar fácil: **el burndown de tokens por sprint** — costo de IA como artefacto de gestión de proyecto. Une los dos pilares en una sola pantalla.

---

## 5. Tesis y propuesta de valor

**Tesis técnica:** la memoria de los agentes se pudre — hechos obsoletos, contradicciones, crecimiento infinito, overhead de tokens — porque nadie gestiona su ciclo de vida. La gestión de conocimiento profesional (SCRUM) resuelve esto: los sprints dan scoping, las retrospectivas dan poda con criterio, las decisiones se versionan e invalidan con historial.

**Propuesta de valor (dos pilares, un pitch):**

> "Tu agente recuerda lo que costó aprender, olvida lo que estorba, y te muestra cuánto cuesta cada sprint en IA. Mismo trabajo, fracción del costo, cero re-explicaciones."

**Principios de diseño no negociables:**

1. **El ahorro es medible o no existe.** Todo lo que el proxy haga debe reflejarse en el dashboard de costos con evidencia. Quality-gate estilo llmtrim: intervención que no ahorra (o degrada calidad), se revierte.
2. **Cache-aware por diseño.** La inyección de memoria jamás invalida el prefijo cacheado: memoria estable de proyecto va al prefijo (cambia rara vez, en puntos controlados); memoria dinámica va después del punto de corte del cache. Romper el cache = pagar 10x = traicionar el pilar 1.
3. **La inyección no depende de la obediencia del agente.** Modo proxy: se fuerza a nivel de infraestructura. (Los AGENTS.md ignorados fueron una de las quejas fundacionales.)
4. **Local-first.** Las memorias del código de un cliente jamás salen de la máquina del desarrollador. Ventaja directa vs Supermemory.
5. **Honestidad en métricas.** Publicar solo lo demostrable con logs propios. Objetivo realista de reducción: 30–60% (higiene de sesiones + compactación + tool-output clearing), no el 70%+ fantasioso. El aporte de la memoria es además cualitativo: cero re-explicaciones, cero drift de patrones.

---

## 6. Arquitectura

### 6.1 Vista general

```
┌────────────────────────────────────────────────────────────┐
│  Agente (Claude Code / OpenCode / Codex / Cursor / etc.)   │
└──────────────────────────┬─────────────────────────────────┘
                           │  (base URL apuntada al proxy)
┌──────────────────────────▼─────────────────────────────────┐
│  BINARIO ÚNICO (Go)                                        │
│                                                            │
│  Modo A: PROXY transparente (streaming SSE)                │
│   ├─ Traductor de dialectos (OpenAI ⇄ Anthropic Messages)  │
│   ├─ Contador de tokens/costos + detector cache hit/miss   │
│   ├─ Compactador (umbral configurable, preserva prefijo)   │
│   ├─ Limpiador de tool-results obsoletos                   │
│   └─ Inyector cache-aware de memoria                       │
│                                                            │
│  Modo B: PLUGIN (adopción sin proxy)                       │
│   ├─ Hooks de Claude Code (SessionStart, PreCompact, Stop) │
│   ├─ Plugin de OpenCode                                    │
│   └─ Servidor MCP genérico                                 │
│                                                            │
│  NÚCLEO (compartido por ambos modos)                       │
│   ├─ Detector de fricción (señales estructurales)          │
│   ├─ Extractor de lecciones/patrones (modelo barato)       │
│   ├─ Resolutor de contradicciones (embeddings + juez)      │
│   ├─ Decay por uso (hits + curva de olvido)                │
│   └─ Gobernanza SCRUM (sprints, retrospectiva, promoción)  │
│                                                            │
│  STORAGE: SQLite embebido, ~/.{nombre}/projects/{id}/      │
└──────────────────────────┬─────────────────────────────────┘
                           │
        ┌──────────────────┼──────────────────┐
        ▼                  ▼                  ▼
    Kimi/Moonshot      Anthropic          OpenAI/otros
```

### 6.2 Decisiones de arquitectura y su justificación

**Go, binario único.** Sin runtime (a diferencia de agentmemory/claude-mem que requieren Node), cross-platform real (Windows/Mac/Linux), goroutines ideales para proxy de streaming, SQLite embebido vía driver puro (sin CGo para facilitar cross-compilación). Los proyectos que están ganando adopción en esta categoría (RTK, lean-ctx, Bifrost) son binarios Go/Rust — no es casualidad.

**Doble dialecto de API, obligatorio.** Punto ciego corregido: no todos los agentes hablan formato OpenAI. Claude Code habla el formato **Anthropic Messages** (`/v1/messages`, bloques de contenido, `tool_use`/`tool_result`, cache_control explícito); OpenCode/Codex/Cursor hablan formato **OpenAI Chat Completions**. El proxy debe exponer ambos endpoints y traducir hacia cualquier backend. Sin esto, "agnóstico" es mentira.

**Streaming SSE de primera clase.** Los agentes de código usan streaming siempre. El proxy debe reenviar chunks sin buffering perceptible, y las intervenciones (inyección, compactación) ocurren en el request saliente, nunca bloqueando la respuesta entrante. Complejidad real: manejo de tool_use por chunks, reconexión, y el caso borde de compactar *entre* turnos sin corromper un stream activo.

**Modo dual proxy/plugin.** El proxy da la garantía fuerte (inyección forzada); los hooks/MCP bajan la barrera de adopción para quien no quiere tocar su base URL. Mismo núcleo, dos puertas de entrada. El modo plugin además aprovecha eventos nativos (PreCompact de Claude Code es el momento perfecto para capturar antes de que el agente resuma).

**Puntos de corte de cache explícitos.** El prompt inyectado se estructura en tres zonas: (1) prefijo estable — system del agente + memoria de proyecto consolidada, solo se actualiza en eventos SCRUM (cierre de sprint, promoción de memoria); (2) historial de conversación; (3) cola dinámica — memoria de sprint/sesión relevante al turno actual, después del último breakpoint de cache. Actualizar la zona 1 invalida el cache una vez por sprint (aceptable); la zona 3 cambia por turno sin costo de cache.

### 6.3 Componentes núcleo

**Detector de fricción — señales estructurales primero, texto después.** El substring matching ("no me sale") es frágil y dependiente del idioma. Señales primarias, medibles desde el tráfico que el proxy ya ve: tool calls consecutivos con error; el mismo archivo editado ≥N veces en ≤M turnos; stack traces con firma repetida; turnos transcurridos entre la primera aparición de un error y su desaparición; reversiones (edit que deshace un edit previo). Cada señal suma a un score de fricción por "episodio". Un episodio se cierra cuando la señal desaparece (los tests pasan, el error no vuelve) — ese es el trigger de extracción: hubo problema Y hubo solución. Los patrones de texto (frustración del usuario, "otra vez lo mismo") son señal secundaria de refuerzo, nunca única.

**Extractor de lecciones y patrones.** Al cerrar un episodio de fricción, un modelo barato (configurable: DeepSeek, Haiku, GLM, o local vía Ollama) recibe el episodio y extrae JSON estructurado: qué falló, causa raíz, solución final, archivos/temas involucrados (tags), snippet canónico si aplica. Costo estimado: centavos por lección. En paralelo, el detector de patrones canónicos captura "primeras veces que algo funcionó limpio" en categorías configurables (conexión a BD, auth, estructura de endpoints, comandos de build/test) y las congela como `pattern` con el snippet exacto.

**Inyector con matching de relevancia.** Por cada request, se puntúa la memoria disponible contra el turno actual: coincidencia de tags/archivos tocados (barato, exacto) + similitud de embeddings locales (para relevancia semántica). Presupuesto de inyección estricto (configurable, ej. máx 2k tokens de memoria dinámica) — la memoria que no cabe compite por score. Cada inyección incrementa `hits` de la memoria usada; si el episodio posterior muestra que el agente siguió el patrón inyectado sin fricción, se refuerza.

**Resolutor de contradicciones.** No O(n²) con función mágica: al insertar una memoria nueva, embeddings locales encuentran las k más similares del mismo scope; solo sobre esas candidatas, el modelo barato actúa como juez ("¿estos dos hechos son contradictorios, complementarios o independientes?"). Si hay contradicción: la más reciente y/o de mayor confianza gana; la perdedora se marca `invalidated_at` con referencia a la ganadora — nunca se borra, queda el historial de por qué cambió (auditable, estilo "decisiones versionadas").

**Decay por uso (adoptado de YourMemory, integrado con SCRUM).** Cada memoria tiene score de vitalidad = f(hits, recencia de uso, nivel de fricción original, scope). Las memorias no usadas decaen; las reforzadas persisten. La retrospectiva de cierre de sprint es el punto de ejecución del decay: promoción a scope proyecto (lecciones repetidas o de alta fricción muy usadas), archivo (útiles pero frías) o descarte (nunca inyectadas, vitalidad bajo umbral). Sin trabajo manual: la ceremonia corre sola al cerrar el sprint, con reporte legible de qué se promovió/archivó/descartó y por qué.

**Gobernanza SCRUM.** Entidades: proyecto → sprints → episodios/memorias. Comandos CLI: `sprint start "objetivo"`, `sprint close` (dispara retrospectiva automática), `sprint report` (burndown de tokens: costo total, costo por historia si se taggean, cache hit rate, top lecciones del sprint, memoria promovida). El reporte de sprint es el artefacto estrella del producto: ningún equipo tiene hoy "este sprint costó $12 en IA y aprendimos estas 4 cosas".

### 6.4 Esquema de datos (SQLite, por proyecto)

```sql
projects(id, name, root_path, created_at)
sprints(id, project_id, goal, status, started_at, closed_at)
sessions(id, project_id, sprint_id, agent, model, started_at)
requests(id, session_id, ts, input_tokens, output_tokens,
         cached_tokens, cost_usd, cache_hit)
episodes(id, session_id, friction_score, signals_json,
         opened_at, closed_at, resolved)
memories(id, project_id, sprint_id, episode_id,
         type,            -- 'fact'|'pattern'|'lesson'|'decision'
         scope,           -- 'project'|'sprint'|'session'
         content, tags, snippet,
         confidence, hits, last_hit_at, vitality,
         created_at, invalidated_at, invalidated_by)
embeddings(memory_id, vector BLOB)
```

---

## 7. Puntos ciegos identificados (lo que habíamos pasado por alto)

Esta sección es el "plus" solicitado: riesgos y dimensiones ausentes en todas las iteraciones previas del plan.

**7.1 Seguridad: envenenamiento de memoria (memory poisoning).** El más grave. Si el extractor guarda texto derivado de tool outputs (contenido de archivos, respuestas de APIs, páginas web que el agente leyó), un atacante puede plantar instrucciones en ese contenido para que acaben persistidas e inyectadas en *todas* las sesiones futuras — una prompt injection con persistencia. Mitigaciones de diseño: las memorias se almacenan y se inyectan como **datos declarativos, nunca como instrucciones** (formato estructurado con framing explícito de "hecho registrado, no comando"); sanitización del contenido extraído (detección de imperativos dirigidos al modelo); las memorias tipo `pattern` con snippets se inyectan como código citado, no como directivas; y comando de auditoría `memory review` para inspección humana. Este tema no aparece en la documentación de ningún competidor analizado — es además un ángulo de contenido técnico potente para el lanzamiento.

**7.2 Fuga de secretos a la memoria.** Los episodios de fricción frecuentemente contienen connection strings, API keys y tokens (¡son justo las cosas con las que uno pelea!). Si el extractor guarda "la solución fue usar postgres://user:PASSWORD@host", la memoria se convierte en un almacén de secretos en texto plano, e —peor— los reinyecta a providers externos en cada sesión. Mitigación obligatoria desde v0: redacción automática de patrones de secretos (regex estilo gitleaks/trufflehog embebidas) antes de almacenar, con placeholders (`{{DB_PASSWORD}}`) que preservan la utilidad del patrón sin el secreto.

**7.3 Riesgo de plataforma.** Anthropic ya hace compactación server-side y memory stores; OpenAI y Google seguirán. En 12–18 meses la capa básica será gratis del provider. Defensa: (a) todo lo cross-provider por definición no lo cubre un provider (contabilidad unificada, memoria portable entre modelos — cambias de Kimi a Claude y tu memoria de proyecto sigue); (b) la gobernanza SCRUM es opinionada y de nicho profesional, fuera del interés de un provider generalista; (c) velocidad: lanzar antes de que la commoditización llegue a los flujos de OpenCode/Kimi que usa nuestro público inicial.

**7.4 Evaluación reproducible o muerte por escepticismo.** HN/Reddit destrozan claims sin evidencia (la crítica a los benchmarks first-party de agentmemory lo demuestra). Necesitamos un harness de evaluación propio y publicable: mismo conjunto de tareas reales, con y sin la herramienta, midiendo tokens, costo, turnos hasta resolución y re-explicaciones necesarias. Inspiración: el shadow-eval del proxy anónimo encontrado en topics (probar que la calidad se mantuvo) y el quality-gate de llmtrim. El benchmark corre en CI y es reproducible por terceros.

**7.5 Memoria de equipo (multi-desarrollador).** Todo el diseño asume un dev, una máquina. Pero Juan trabaja con equipo (Wilson, Juan C.). ¿Las lecciones de un dev sirven al otro? Propuesta v1: exportar la memoria de scope `project` a un archivo versionable en el repo (`.{nombre}/memory.jsonl`) — se comparte vía git, con merge por timestamps + resolutor de contradicciones. Sin servidor, sin cloud, coherente con local-first. La memoria compartida por git es además un diferenciador narrativo fuerte ("la memoria de tu equipo vive en el repo, como el código").

**7.6 Telemetría y confianza.** El KPI ">95% instalación exitosa por telemetría" del borrador anterior es un tiro en el pie: una herramienta local-first que "llama a casa" pierde su argumento central. Decisión: cero telemetría por defecto; opt-in explícito y documentado si acaso. Los datos de adopción se miden por proxies públicos (descargas de releases, estrellas, issues).

**7.7 Cadena de suministro.** El incidente de LiteLLM (malware en PyPI, marzo 2026) marca el estándar: releases firmados, checksums publicados, dependencias mínimas y auditadas, builds reproducibles, SBOM. Para una herramienta que ve *todo* el tráfico del agente (código, prompts, keys), la confianza es el producto.

**7.8 Sostenibilidad.** Sin plan de sostenibilidad, los proyectos OSS mueren al año. Opciones compatibles con Apache 2.0 y local-first, en orden de preferencia: GitHub Sponsors + features de equipo/empresa futuras (dashboard multi-repo, SSO) como open-core, sin tocar jamás el núcleo local. Definir la línea open/paid ANTES del lanzamiento evita el drama comunitario clásico.

**7.9 Windows es primera clase, no afterthought.** El público objetivo (devs con WSL, como el fundador) vive en entornos mixtos. El binario debe funcionar nativo en Windows Y en WSL, con rutas, permisos y `%USERPROFILE%` vs `~` resueltos desde v0. La mayoría de herramientas de esta categoría tratan Windows como ciudadano de segunda — oportunidad de diferenciación silenciosa pero real en adopción.

**7.10 El nombre y la marca.** Pendiente. "Friction" describe el mecanismo pero vende mal el resultado. Criterios: evocar memoria-que-perdura y/o costo-que-baja; pronunciable en inglés y español; disponible en GitHub, npm (para el shim de instalación), crates/pkg y dominio. Decidir tras la auditoría externa (sección 10 incluye pregunta de branding a los agentes auditores).

---

## 8. Distribución e instalación (requisito: global, 1 línea, cualquier SO)

```bash
# Linux / macOS
curl -sSL https://<dominio>/install.sh | sh

# Windows (PowerShell)
irm https://<dominio>/install.ps1 | iex

# Gestores de paquetes (post-lanzamiento)
brew install <nombre>          # macOS/Linux
winget install <nombre>        # Windows
scoop install <nombre>         # Windows alternativo

# Docker (opcional, para quien lo prefiera)
docker run -v ~/.{nombre}:/data -p 4141:4141 <nombre>
```

Configuración de agentes en un comando: `<nombre> connect opencode` / `<nombre> connect claude-code` (reescribe la base URL o instala el hook, según el modo elegido). Primer arranque interactivo: detecta agentes instalados, pregunta provider y modelo barato para extracción, crea el proyecto. Objetivo: de cero a funcionando en menos de 2 minutos, sin editar archivos a mano.

---

## 9. Roadmap

**Fase 0 — Validación (semanas 1–2).**
Instalar y usar en serio a los competidores con comandos verificados de sus READMEs reales: agentmemory (`npx -y @agentmemory/agentmemory`), claude-mem (plugin, seguir README del repo de thedotmack), y localizar/probar el proxy de streaming con shadow-eval y llmtrim. Documentar con evidencia dónde duelen (stale memory, contradicciones, overhead, cache). En paralelo: dogfooding baseline — una semana de trabajo normal con OpenCode+Kimi registrando tokens/costos para tener el "antes" del benchmark. Entregable: documento de hallazgos + baseline de costos + arquitectura congelada.

**Fase 1 — El wallet (semanas 3–4).**
Proxy passthrough en Go: doble dialecto (OpenAI + Anthropic Messages), streaming SSE sólido, contador de tokens/costos por request/sesión/proyecto, detector de cache hit/miss, dashboard CLI (`<nombre> stats`). Redacción de secretos en logs desde ya. Entregable: herramienta ya útil por sí sola (nadie más da visibilidad de costos cross-provider local) — posible soft-launch temprano para feedback.

**Fase 2 — El cerebro (semanas 5–7).**
Detector de fricción estructural, extractor con modelo barato, patrones canónicos, inyector cache-aware con presupuesto y matching por tags+embeddings, redacción de secretos en memorias, framing anti-poisoning. Dogfooding intensivo en proyectos reales del fundador (Uberloxa, Fidelity, sandbox OddsPapi). Entregable: MVP del diferenciador con métricas del antes/después.

**Fase 3 — La tesis (semanas 8–10).**
Gobernanza SCRUM completa: sprints, retrospectiva automática con promoción/archivo/descarte, decay por uso, resolutor de contradicciones con historial, reporte de sprint con burndown de tokens, export de memoria de proyecto a git para equipos. Entregable: v0.9 feature-complete.

**Fase 4 — Lanzamiento (semanas 11–12).**
Harness de evaluación publicado con resultados reproducibles; instaladores multi-SO probados en máquinas limpias (incluye Windows nativo + WSL); releases firmados con checksums; README con GIF del antes/después y el reporte de sprint; documentación; posts en r/ClaudeAI, r/LocalLLaMA, r/ChatGPTCoding, Hacker News (Show HN), dev.to. Ángulos de contenido: la factura de Kimi como historia de origen; "por qué la memoria de tu agente se pudre"; "memory poisoning: el riesgo del que nadie habla". Entregable: v1.0.0.

**KPIs honestos:** reducción de costo por unidad de trabajo 30–60% (medida por el harness, no prometida); ratio entrada:salida objetivo <40:1 en sesiones gestionadas; cache hit rate >80% en sesiones activas; cero secretos en memorias (auditado); re-explicaciones por sesión nueva: 0. Estrellas: consecuencia, no KPI de ingeniería.

---

## 10. Protocolo de auditoría externa con agentes ajenos

Objetivo: someter este documento a agentes de IA distintos (GPT, Gemini, DeepSeek, Kimi, Grok) con roles adversariales específicos, para encontrar lo que este análisis pasó por alto. Reglas: pasar el documento completo; un rol por conversación (los roles mezclados diluyen); pedir salida estructurada; consolidar hallazgos en una matriz única.

**Prompt A — Auditor de arquitectura (recomendado: GPT/DeepSeek).**
"Actúa como arquitecto de software senior especializado en sistemas distribuidos y herramientas para desarrolladores. Audita el siguiente documento de diseño. Tu trabajo NO es elogiar: encuentra (1) decisiones técnicas que fallarán a escala o en casos borde, (2) complejidad subestimada (esfuerzo real vs estimado), (3) cuellos de botella del proxy de streaming, (4) problemas del esquema de datos, (5) todo supuesto no validado. Formato: tabla con hallazgo, severidad (crítica/alta/media), evidencia o razonamiento, y corrección propuesta."

**Prompt B — Red team de seguridad (recomendado: el modelo más capaz disponible).**
"Actúa como investigador de seguridad ofensiva especializado en sistemas LLM. Este producto es un proxy local que ve todo el tráfico entre agentes de código y APIs de modelos, y persiste memoria extraída de sesiones. Enumera vectores de ataque: prompt injection persistente vía memoria, exfiltración de secretos, escalación vía snippets canónicos maliciosos, ataques al pipeline de extracción, riesgos del instalador curl|sh, y cadena de suministro. Para cada vector: escenario concreto de explotación, impacto, y mitigación. Sé específico, no genérico."

**Prompt C — Competidor hostil / steelman (recomendado: Gemini/Grok).**
"Eres el fundador de agentmemory (13k estrellas) y acabas de leer este plan de un competidor. Escribe el análisis interno para tu equipo: (1) qué de este plan te preocupa de verdad y por qué, (2) qué es humo que no te preocupa, (3) qué copiarías en 2 semanas para neutralizar su diferenciación antes de que lance, (4) dónde está su punto más débil para atacarlo públicamente cuando lance. Honestidad brutal."

**Prompt D — Product/GTM (recomendado: GPT/Claude).**
"Actúa como product manager con experiencia lanzando devtools open source exitosos. Audita: (1) ¿el pitch de dos pilares es comprensible en 10 segundos o confunde?, (2) ¿la audiencia inicial correcta es la elegida?, (3) fricción de onboarding restante, (4) qué features del roadmap cortar de v1 sin dañar la tesis, (5) crítica del plan de lanzamiento y ángulos de contenido, (6) 10 propuestas de nombre con justificación y riesgos de marca. Prioriza todo por impacto."

**Prompt E — Escéptico académico (recomendado: DeepSeek/Kimi).**
"Actúa como revisor de un paper sobre sistemas de memoria agéntica. Este documento afirma que la captura basada en fricción y la gobernanza tipo SCRUM resuelven los problemas de memoria stale y crecimiento sin control. Evalúa: (1) ¿qué evidencia falta para cada afirmación?, (2) ¿qué dice la literatura sobre olvido/consolidación de memoria en agentes que este documento ignora?, (3) diseña el experimento mínimo que validaría o refutaría la tesis de fricción, (4) modos de fallo previsibles del decay por uso y de la retrospectiva automática."

**Consolidación:** matriz única de hallazgos (fuente, hallazgo, severidad, ¿aceptado?, cambio al plan) anexada como sección 12 de la versión 0.2 de este documento. Regla de decisión: hallazgo crítico repetido por ≥2 auditores = cambio obligatorio al plan; hallazgo único = evaluación con criterio propio. El fundador arbitra los conflictos entre auditores.

---

## 11. Decisiones tomadas y pendientes

**Tomadas:** lenguaje Go, binario único; SQLite embebido; licencia Apache 2.0; local-first sin telemetría por defecto; modo dual proxy+plugin; doble dialecto de API; inyección cache-aware; redacción de secretos desde v0; KPIs honestos (30–60%); validación previa con competidores reales.

**Pendientes (bloquean fases posteriores, no la fase 0):** nombre y marca (tras auditoría, verificando disponibilidad GitHub/npm/dominio); modelo barato por defecto para extracción (candidatos: DeepSeek, Haiku, GLM, local/Ollama — decidir por costo/calidad en pruebas de fase 2); formato exacto del export de memoria de equipo; alcance open vs futuro paid (definir antes del lanzamiento).

---

## 12. Referencias de la investigación

Competencia y ecosistema: agentmemory (github.com/rohitg00/agentmemory) · claude-mem (github.com/thedotmack/claude-mem) · Supermemory — Infinitely Running Stateful Coding Agents (supermemory.ai/blog) · YourMemory (glama.ai/mcp/servers/sachitrafa/YourMemory) · llmtrim, RTK, lean-ctx, Headroom, llm-interactive-proxy (github.com/matdev83/llm-interactive-proxy) · awesome-llm-token-optimization (github.com/pleasedodisturb/awesome-llm-token-optimization) · cc-switch issue #4154 (middleware de compresión) · LiteLLM (docs + incidente PyPI 2026) · Bifrost.

Providers y documentación oficial: Claude Cookbook — Context engineering: memory, compaction, and tool clearing (platform.claude.com/cookbook) · Claude Platform Docs — Memory tool y Managed agents memory (platform.claude.com/docs).

Academia y análisis: "Anatomy of Agentic Memory: Taxonomy and Empirical Analysis" (arxiv.org/html/2602.19320) · Agentmemory Deep Dive con crítica comunitaria (agentpedia.codes) · Comparativas de frameworks de memoria 2026 (particula.tech, evermind.ai, atlan.com, techsy.io) · Claude Code memory architecture (mindstudio.ai).

Datos primarios: facturación real OpenCode + Kimi K3 del fundador, julio 2026 (sesiones 2OjeyBtH, gISOP7i9, 7M0ZGl0j y otras); investigación previa del fundador sobre context caching y poda (documento Kimi — técnicas SWE-Pruner/Focus pendientes de verificación).

---

*Versión 0.2 se genera tras consolidar la auditoría externa (sección 10). Este documento vive en el repo y se versiona con git desde el día 1 — coherente con la filosofía del propio producto.*
