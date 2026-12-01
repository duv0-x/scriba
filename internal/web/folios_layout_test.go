package web

import (
	"strings"
	"testing"
)

// Chips de filtro de Folios (ADR-018): markup en la sidebar y el script cargado.
func TestFoliosChips(t *testing.T) {
	e := newLiveServer(t, false)
	_, body := get(t, e.h, "/k/principal/", nil)
	for _, want := range []string{
		`<button type="button" data-f="" aria-pressed="true">Todo</button>`,
		`<button type="button" data-f="recientes" aria-pressed="false">Recientes</button>`,
		`<button type="button" data-f="nuevos" aria-pressed="false">Nuevos</button>`,
		`<button type="button" data-f="editados" aria-pressed="false">Editados</button>`,
		`<div class="chips" role="group" aria-label="Filtrar Folios">`,
		`<div class="tree-filtered" hidden></div>`,
		`id="folios-status"`,
		`<script src="/static/folios.js?v=`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("layout sin %q", want)
		}
	}
	if n := strings.Count(body, `aria-pressed="true"`); n != 1 {
		t.Errorf("aria-pressed=\"true\" aparece %d veces", n)
	}
}

// live.js reemite el evento SSE changed como scriba:changed para los filtros (ADR-018).
func TestLiveJSReemiteChanged(t *testing.T) {
	e := newLiveServer(t, false)
	_, js := get(t, e.h, "/static/live.js", nil)
	if !strings.Contains(js, "scriba:changed") {
		t.Error("live.js no reemite scriba:changed")
	}
}
