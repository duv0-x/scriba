---
title: "Borrado de notas por MCP: kb_delete con cualquier token de agente y borrado duro"
number: 16
date: 2026-12-01
domain: mcp
status: "aceptado"
tags: [mcp, writer, actividad, permisos]
---

# ADR-016: Borrado de notas por MCP: `kb_delete` con cualquier token de agente y borrado duro

## Contexto

La KB se escribe solo vía Scriba, pero el MCP no tiene cómo borrar una nota (duv0-x/scriba#35). Borrarla en GitHub salta el Writer: el índice y el árbol no se enteran hasta el siguiente pull, y el commit no queda a nombre del agente. El issue deja abiertas dos preguntas: quién puede borrar y si el borrado es duro o va a una papelera.

## Decisión

1. **Cualquier token de agente puede borrar** las notas de su KB, sin confirmación del dueño desde la web. No cambia el modelo de permisos de ADR-007: `kb_write` ya permite vaciar o reemplazar una nota entera, y borrarla no da más poder que eso.
2. **Borrado duro.** El historial de git ya es la papelera: el commit `<agente> via Scriba` con mensaje `<agente>: borra <ruta>` deja la nota recuperable con `git revert` o `git show`. Una carpeta `_trash/` duplicaría ese papel y ensuciaría el árbol, la búsqueda y los backlinks.
3. **`Writer.Delete` sigue el camino de las escrituras**: valida la ruta (las mismas reglas, y además rechaza el `README.md` de la raíz y los directorios), hace antes el commit web pendiente de la ruta, quita la nota del índice, hace el commit y el push, y registra `delete` en Actividad con el agente, el cliente y lo que se quitó (`−N líneas`).
4. **Los backlinks no se reescriben**: `kb_delete` devuelve las notas que enlazaban a la borrada, calculadas antes de borrar, para que el agente decida si las corrige.
5. **Un solo aviso por borrado**: el Writer publica el evento `deleted` con el agente (`Publisher.AgentDeleted`), y el aviso del watcher para la misma ruta dentro de la ventana del Publisher se descarta, igual que con las escrituras. Así Actividad no registra el borrado dos veces, una con agente y otra sin él.

## Consecuencias

- ADR-015 §3 deja de ser cierto en parte: un borrado sin agente en Actividad sigue viniendo de fuera de Scriba, pero los de `kb_delete` llevan el agente.
- Si el watcher tarda más que la ventana del Publisher (2 s), puede quedar una segunda fila sin agente: el mismo compromiso que ya aceptan las escrituras.
- Un agente con un token comprometido puede borrar notas; se recuperan desde git, igual que tras un `kb_write` destructivo.
