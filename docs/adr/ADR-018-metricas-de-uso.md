---
title: "Métricas de uso: qué se registra de búsquedas y lecturas y cuánto se guarda"
number: 18
date: 2026-12-01
domain: actividad
status: "aceptado"
tags: [actividad, metricas, busqueda, mcp, privacidad]
---

# ADR-018: Métricas de uso: qué se registra de búsquedas y lecturas y cuánto se guarda

## Contexto

Actividad muestra escrituras y presencia, pero no si la base se consulta ni si las búsquedas encuentran algo (duv0-x/scriba#27). Para saberlo hay que guardar las consultas, que son texto del usuario y de sus agentes.

## Decisión

1. **Qué se registra.** Cada búsqueda (`kb_search` por MCP y `/buscar` en la web) en la tabla `searches`: fecha, fuente (`mcp:<agente>` o `web`), consulta, número de resultados, duración de la consulta FTS5 (en µs), las rutas devueltas y la ruta abierta después. Cada llamada a una tool MCP que sale bien (salvo `kb_search`) y cada apertura de una nota en la web (`web_open`), en `uses`: fecha, fuente, tool y, para `kb_read` y `web_open`, la ruta. Las recargas parciales del lector (`?datos=1`, `?fragmento=1`) no cuentan como aperturas.
2. **Dónde.** Solo en `state.db`. Nunca en el vault ni en git: no se versiona ni se empuja a GitHub.
3. **Cuánto.** 90 días de detalle. Al purgar (al arrancar y cada 24 h) las filas viejas se resumen en `metrics_daily` (KB, día UTC, fuente, métrica, conteo) y se borran; la consulta en sí no sobrevive a la retención.
4. **Búsqueda útil.** Cuenta como útil si, en los 10 minutos siguientes, la misma fuente abre una de las rutas que devolvió (`kb_read` o una apertura en la web). Se marca la búsqueda más reciente que cumpla.
5. **Ráfagas de la búsqueda en vivo.** La web consulta con cada pausa al teclear. Una búsqueda web a 5 s o menos de la anterior, si esa no se abrió, la reemplaza: queda la última de la ráfaga.
6. **Fuera del camino de la petición.** El registro va por un canal con buffer y una goroutine (`internal/metrics`). Si la cola se llena, el evento se descarta con un aviso en el log: perder una métrica es preferible a sumar latencia a `kb_search`.
7. **Exportable.** `GET /k/{kb}/api/metricas` devuelve en JSON el resumen del panel, el detalle de búsquedas (90 días, hasta 5000) y los conteos diarios. Va detrás de Cloudflare Access como el resto de la web (ADR-004).

## Consecuencias

- El panel "Uso de la base" de Actividad lee agregados con `LIMIT`; los percentiles se calculan con `OFFSET` sin traer todas las duraciones.
- Una búsqueda por MCP sin `kb_read` posterior no cuenta como útil aunque el fragmento le bastara al agente: la métrica es una cota inferior.
- La web registra como fuente `web`, sin distinguir personas.
- Borrar `state.db` borra las métricas; el índice sigue siendo descartable y no las guarda.
