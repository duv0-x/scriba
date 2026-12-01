---
title: "View Transitions en la navegación parcial"
number: 17
date: 2026-12-01
domain: frontend
status: "aceptado"
tags: [htmx, view-transitions, navegacion, frontend, accesibilidad]
---

# ADR-017: View Transitions en la navegación parcial

## Contexto

Con ADR-009, la navegación reemplaza `main.view` de golpe. htmx 4.0.1 puede envolver el swap en `document.startViewTransition` si `config.transitions` está activo. DESIGN pide calma: nada de slides.

## Decisión

1. `<meta name="htmx-config" content="transitions:true">` activa las transiciones para todos los swaps, el restore de historial incluido.
2. `.view` lleva `view-transition-name: view`. Solo ella funde (120 ms); `root` no se anima, así la sidebar y la barra superior no parpadean.
3. Los swaps que no son navegación llevan `transition:false` en `hx-swap`: la búsqueda en vivo, el polling de GitHub en Conectores y el botón de Kindle.
4. `prefers-reduced-motion: reduce` apaga las animaciones de `::view-transition-*`, que el selector `*` global no alcanza.
5. Sin soporte de View Transitions, htmx hace el swap directo.

## Alternativas descartadas

- `@view-transition { navigation: auto }`: solo aplica a navegaciones completas, y casi todas son parciales.
- Transición por swap (`hx-swap="… transition:true"`) con el flag global apagado: el boost hereda el swap del `body`, pero el restore de historial no.

## Consecuencias

- El settle corre dentro del callback de la transición: el foco y el scroll de ADR-009 quedan en la captura nueva. Lo que htmx deja para después de la animación (~120 ms) es `htmx:after:swap`, el cambio de `<title>` y el salto a un ancla (`nota.md#seccion` funde mostrando el principio y luego salta).
- Durante la transición, el overlay captura los clics.
- Un `hx-*` nuevo dentro del layout que no sea navegación debe llevar `transition:false`.
