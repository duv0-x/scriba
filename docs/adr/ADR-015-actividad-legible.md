---
title: "Actividad reciente desde la tabla activity, con resumen del cambio calculado al escribir"
number: 15
date: 2026-11-30
domain: web
status: "aceptado"
tags: [actividad, dashboard, writer, mcp, sqlite]
---

# ADR-015: Actividad reciente desde la tabla activity, con resumen del cambio calculado al escribir

## Contexto

El panel "Actividad reciente" del dashboard lee los 12 últimos commits (`gitvault.Log`) y muestra el autor, el asunto del commit y el título de la nota. No dice qué acción fue, qué cambió ni dónde está la nota, y una ráfaga de 20 escrituras con el mismo mensaje llena el panel (duv0-x/scriba#28). La tabla `activity` de `state.db` se llena desde el MVP en cada escritura del Writer (`create`, `write`, `append`, `journal`), pero nadie la pinta.

## Decisión

1. **El panel lee `activity`** (`state.Store.Activity`), no `git log`. El heatmap y los tiles siguen en git.
2. **La fila guarda el detalle** (migración `00006`): `client` (el `clientInfo.name` del `initialize` MCP; `""` para la web), `message` (solo el mensaje que el agente pasó a `kb_write`; los automáticos no aportan nada sobre el verbo) y `summary`, un JSON de `notediff.Summary` calculado al guardar con el contenido anterior y el nuevo que el Writer ya tiene: `+N −M` líneas, secciones `##` nuevas o modificadas y campos de frontmatter cambiados (con valores solo si son cortos). Al pintar no se corre git.
3. **Verbo por acción**: `create` creó, `write` editó (editó desde la web si el autor es `web`), `append` añadió una sección a, `journal` registró en el journal, `delete` borró. El borrado lo registra el watcher (agente vacío): ninguna tool borra notas, así que un borrado viene de fuera de Scriba (un pull o el disco).
4. **Ráfagas**: filas seguidas con el mismo agente, acción y mensaje no vacío se pintan como una entrada desplegable.
5. **Compatibilidad**: las filas viejas (`summary = ''`) se pintan como hasta ahora: autor, verbo y título de la nota.

## Consecuencias

- Las líneas `+N −M` se cuentan como multiconjunto de líneas (O(n)), no con un diff LCS: una línea movida no cuenta. Suficiente para un resumen.
- Los commits que llegan por un pull desde GitHub sin pasar por Scriba no aparecen en el panel, salvo sus borrados. Hoy todas las escrituras pasan por Scriba.
- `writer.Write`, `Append` y `LogJournal` reciben el cliente MCP como segundo argumento.
