package web

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEstructuraAccesible(t *testing.T) {
	h, root := newEditor(t, true)
	contenido := editNote + "\n## Sección\n\nTexto.\n\n### Subsección\n\nMás texto.\n"
	if err := os.WriteFile(filepath.Join(root, "notes", "hoy.md"), []byte(contenido), 0o644); err != nil {
		t.Fatal(err)
	}
	_, body := get(t, h, "/k/principal/n/notes/hoy.md", nil)
	for _, want := range []string{
		`class="skip-link" href="#contenido" hx-boost="false"`,
		`<main class="view" id="contenido" tabindex="-1"`,
		`<nav class="nav" aria-label="Vistas">`,
		`<nav aria-label="En esta nota">`,
		`<div class="results" id="resultados"></div>`,
		`<div class="visually-hidden" id="search-status" role="status" aria-atomic="true"></div>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("HTML sin %q", want)
		}
	}
	for _, unwanted := range []string{`id="resultados" aria-live`, `id="resultados" role="status"`} {
		if strings.Contains(body, unwanted) {
			t.Errorf("anuncio ruidoso: %q", unwanted)
		}
	}

	compact := strings.ReplaceAll(strings.Join(strings.Fields(body), " "), ", ", ",")
	for _, want := range []string{
		`a.setAttribute("aria-current","page")`,
		`a.removeAttribute("aria-current")`,
		`res.querySelectorAll(".hits > a").length`,
		`status.textContent`,
	} {
		if !strings.Contains(compact, want) {
			t.Errorf("script servido sin %q", want)
		}
	}

}

func TestEstadosYAlternativasAccesibles(t *testing.T) {
	s, _ := dashVault(t, true)
	_, body := get(t, s.Handler(), "/k/principal/", nil)
	for _, want := range []string{
		`href="/k/principal/" class="on" aria-current="page"`,
		`role="img" aria-label="Mapa de calor de notas por día:`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("dashboard sin %q", want)
		}
	}

	h := newServer(t)
	_, body = get(t, h, "/k/principal/grafo", nil)
	if !strings.Contains(body, `aria-label="Grafo de notas y sus enlaces; no se opera con teclado. Usa Folios y los enlaces de cada nota para navegar."`) {
		t.Error("el canvas completo debe declarar su límite de teclado y alternativa")
	}
	_, body = get(t, h, "/k/principal/n/decisions/personal/adr-001.md", nil)
	if !strings.Contains(body, `aria-label="Notas conectadas con esta; no se opera con teclado. Usa Folios y Enlazada desde para navegar."`) {
		t.Error("el canvas local debe declarar su límite de teclado y alternativa")
	}
}

func TestCopiarTieneStatusHermano(t *testing.T) {
	e := newAgentsServer(t)
	_, body := post(t, e.h, "/agentes", url.Values{"name": {"qa-a11y"}}, nil)
	for _, want := range []string{
		`data-copy=`,
		`class="visually-hidden copy-status" role="status"`,
		`No se pudo copiar`,
		`navigator.clipboard.writeText`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("copia sin %q", want)
		}
	}
	if strings.Contains(body, "onclick=") {
		t.Error("la copia no debe depender de handlers inline")
	}
}
