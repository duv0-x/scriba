package web

import (
	"os"
	"strings"
	"testing"
)

// La navegación parcial (ADR-009) va en todas las páginas.
func TestNavegacionParcial(t *testing.T) {
	h, _ := newEditor(t, true)
	const boost = `hx-boost:inherited="target:.view select:.view swap:outerHTML"`

	_, body := get(t, h, "/k/principal/n/notes/hoy.md", nil)
	for _, s := range []string{boost, `hx-history-elt data-current="notes/hoy.md"`} {
		if !strings.Contains(body, s) {
			t.Errorf("lector: falta %q", s)
		}
	}
	if strings.Contains(body, ">Editar</a>") {
		t.Error("el lector no debe llevar enlace de edición viejo")
	}

	// Enter en la búsqueda llega boosteado: necesita la página con .view, no el parcial de resultados.
	_, body = get(t, h, "/k/principal/buscar?q=texto", map[string]string{"HX-Request": "true", "HX-Boosted": "true"})
	if !strings.Contains(body, `class="view"`) {
		t.Error("/k/principal/buscar boosteado debe devolver la página con .view")
	}
	_, body = get(t, h, "/k/principal/buscar?q=texto", map[string]string{"HX-Request": "true"})
	if strings.Contains(body, `class="view"`) {
		t.Error("la búsqueda en vivo debe devolver solo el parcial")
	}
}

func TestViewTransitionsYPreload(t *testing.T) {
	h, _ := newEditor(t, true)
	_, body := get(t, h, "/k/principal/n/notes/hoy.md", nil)
	for _, want := range []string{
		`name="htmx-config" content="transitions:true"`,
		`rel="preload" href="/static/fonts/literata-latin-wght-normal.woff2" as="font" type="font/woff2" crossorigin`,
		`rel="preload" href="/static/fonts/ibm-plex-sans-latin-400-normal.woff2" as="font" type="font/woff2" crossorigin`,
		`hx-swap="innerHTML transition:false"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("layout sin %q", want)
		}
	}
	// El preload solo sirve si su URL es idéntica a la del @font-face; si no, la fuente se baja dos veces.
	css, err := os.ReadFile("styles/input.css")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"literata-latin-wght-normal.woff2", "ibm-plex-sans-latin-400-normal.woff2"} {
		if !strings.Contains(string(css), `url("/static/fonts/`+f+`")`) {
			t.Errorf("input.css no pide %s con la URL del preload", f)
		}
	}
}

func TestDrawerMovil(t *testing.T) {
	h, _ := newEditor(t, true)
	_, body := get(t, h, "/k/principal/n/notes/hoy.md", nil)
	for _, want := range []string{
		`class="menu-button nav-toggle" popovertarget="nav-drawer"`,
		`aria-controls="nav-drawer" aria-label="Abrir navegación"`,
		`class="side" id="nav-drawer" popover="auto"`,
		`matchMedia("(max-width: 720px)")`,
		`closeOverlays();`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("layout sin %q", want)
		}
	}
}

func TestBusquedaLimpiaAntesDeMoverFoco(t *testing.T) {
	h, _ := newEditor(t, true)
	_, body := get(t, h, "/k/principal/n/notes/hoy.md", nil)
	compact := strings.Join(strings.Fields(body), "")
	const want = `clearResults();q.value="";constf=document.activeElement;`
	if !strings.Contains(compact, want) {
		t.Error("los resultados y #q deben limpiarse antes de comprobar el foco")
	}
}
