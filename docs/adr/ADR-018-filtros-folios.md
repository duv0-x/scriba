---
title: "Filtros rápidos en Folios"
number: 18
date: 2026-12-01
domain: frontend
status: "aceptado"
tags: [folios, sidebar, navegacion, git, frontend, accesibilidad]
---

# ADR-018: Filtros rápidos en Folios

## Contexto

Folios pinta el vault entero como árbol (~455 notas). Encontrar lo reciente obliga a abrir carpetas (duv0-x/scriba#24). Con la navegación parcial (ADR-009) la sidebar no se vuelve a pintar al cambiar de nota: lo que viva en ella dura lo que dure la pestaña.

## Decisión

1. Una fila de chips encima del árbol: **Todo**, **Recientes**, **Nuevos** y **Editados**. Son `<button aria-pressed>` dentro de un `role="group"`.
2. Con un filtro activo, el árbol se oculta (`hidden`, conserva sus `<details>` abiertos) y en su lugar va una lista plana de como mucho 30 notas, que sirve `GET /k/{kb}/folios?f=recientes|nuevos|editados` como fragmento HTML. Un valor desconocido es 400.
3. Orden de cada filtro:
   - **Recientes**: fecha de la nota (frontmatter, o la fecha al inicio del nombre del archivo), la más nueva primero; las notas sin fecha no salen.
   - **Editados**: fecha del último commit que tocó la nota, de los 300 commits más recientes (`git log -n 300`), con caché por `HEAD` como la del dashboard.
   - **Nuevos**: las notas sin leer del usuario (la misma regla que el punto de Folios), ordenadas por último commit y, sin commit, por fecha de la nota.
4. El filtro activo se recuerda por pestaña en `sessionStorage` (`scriba.folios`). No va en la URL: la navegación parcial cambia la URL de la vista y la sidebar no se vuelve a pintar.
5. `live.js` reemite cada evento SSE `changed` como `scriba:changed`; con **Nuevos** o **Editados** activos, la lista se vuelve a pedir (con un debounce de 500 ms).
6. El filtro opcional **Agentes** del issue queda fuera.

## Alternativas descartadas

- Pintar las tres listas en cada página y alternar con CSS: corre `git log` y el cálculo de "sin leer" en cada petición aunque nadie use los filtros, y las listas quedan viejas con la navegación parcial.
- `?folios=` en la URL: se pierde en cada navegación parcial (los enlaces no lo llevan) y obliga a reescribir todos los `href`.
- `localStorage`: se compartiría entre pestañas; el issue pide el filtro por pestaña.

## Consecuencias

- Al recargar con un filtro guardado, el árbol se ve un instante antes de que llegue la lista.
- "Editados" no ve notas cuyo último commit sea anterior a los 300 más recientes; con el ritmo actual son meses de historial.
- La lista reutiliza `.tree a[data-path]`, así que `aria-current`, el punto de "sin leer" y el de agente escribiendo funcionan sin código nuevo.
