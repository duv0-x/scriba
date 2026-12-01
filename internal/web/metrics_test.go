package web

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"regexp"
	"sync"
	"testing"
	"time"

	"github.com/duv0-x/scriba/internal/index"
	"github.com/duv0-x/scriba/internal/kbs"
	"github.com/duv0-x/scriba/internal/state"
	"github.com/duv0-x/scriba/internal/vault"
	"github.com/duv0-x/scriba/internal/writer"
)

// recMetrics es un Recorder falso (mutex + slices) para asserting el uso registrado.
type recMetrics struct {
	mu       sync.Mutex
	searches []recSearch
	uses     []recUse
}

type recSearch struct {
	kb    string
	q     state.Search
	burst bool
}

type recUse struct {
	kb, source, tool, path string
}

func (f *recMetrics) Search(kb string, q state.Search, burst bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.searches = append(f.searches, recSearch{kb, q, burst})
}

func (f *recMetrics) Use(kb, source, tool, path string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.uses = append(f.uses, recUse{kb, source, tool, path})
}

// metricsEnv arma un Server con State real, Writer y el Recorder falso.
func metricsEnv(t *testing.T) (*Server, http.Handler, *recMetrics) {
	t.Helper()
	v, err := vault.Open("../vault/testdata/vault")
	if err != nil {
		t.Fatal(err)
	}
	ix, err := index.Open(filepath.Join(t.TempDir(), "scriba.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ix.Close() })
	if err := ix.Rebuild(v); err != nil {
		t.Fatal(err)
	}
	st, err := state.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	rec := &recMetrics{}
	k := &kbs.KB{V: v, Ix: ix, W: writer.New(writer.Config{V: v, Ix: ix})}
	s := &Server{KBs: oneKB(k), State: st, Metrics: rec}
	return s, s.Handler(), rec
}

func TestMetricsBuscaRegistra(t *testing.T) {
	_, h, rec := metricsEnv(t)

	res, body := get(t, h, "/k/principal/buscar?q=configuracion", map[string]string{"HX-Request": "true"})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d\n%s", res.StatusCode, body)
	}
	rec.mu.Lock()
	if len(rec.searches) != 1 {
		t.Fatalf("búsquedas registradas = %d; quiero 1", len(rec.searches))
	}
	got := rec.searches[0]
	rec.mu.Unlock()
	if got.kb != "principal" || !got.burst {
		t.Errorf("kb = %q, burst = %v; quiero \"principal\", true", got.kb, got.burst)
	}
	if got.q.Source != "web" || got.q.Query != "configuracion" || got.q.Results < 1 {
		t.Errorf("search = %+v; quiero source web, query configuracion, results >= 1", got.q)
	}
	// Los paths registrados son los de los hits, en el mismo orden que se pintan.
	want := regexp.MustCompile(`<code>([^<]*)</code>`).FindAllStringSubmatch(body, -1)
	if len(want) != got.q.Results || len(want) != len(got.q.Paths) || len(want) < 1 {
		t.Fatalf("hits pintados = %d, results = %d, paths = %d", len(want), got.q.Results, len(got.q.Paths))
	}
	for i, w := range want {
		if got.q.Paths[i] != w[1] {
			t.Errorf("paths[%d] = %q; quiero %q", i, got.q.Paths[i], w[1])
		}
	}

	// La página completa (sin HX) también registra.
	if res, _ := get(t, h, "/k/principal/buscar?q=configuracion", nil); res.StatusCode != http.StatusOK {
		t.Fatalf("búsqueda página status = %d", res.StatusCode)
	}
	// Consulta vacía: no registra.
	if res, _ := get(t, h, "/k/principal/buscar?q=", map[string]string{"HX-Request": "true"}); res.StatusCode != http.StatusOK {
		t.Fatalf("consulta vacía status = %d", res.StatusCode)
	}
	rec.mu.Lock()
	n := len(rec.searches)
	rec.mu.Unlock()
	if n != 2 {
		t.Errorf("búsquedas registradas = %d; quiero 2 (parcial y página, no la vacía)", n)
	}
}

func TestMetricsNotaSeRegistraSoloLaPagina(t *testing.T) {
	_, h, rec := metricsEnv(t)
	const nota = "decisions/personal/adr-001.md"

	res, body := get(t, h, "/k/principal/n/"+nota, nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d\n%s", res.StatusCode, body)
	}
	check := func(want int, why string) {
		t.Helper()
		rec.mu.Lock()
		defer rec.mu.Unlock()
		if len(rec.uses) != want {
			t.Fatalf("%s: usos = %d; quiero %d", why, len(rec.uses), want)
		}
	}
	check(1, "página completa")
	if u := rec.uses[0]; u.kb != "principal" || u.source != "web" || u.tool != "web_open" || u.path != nota {
		t.Errorf("uso = %+v; quiero principal/web/web_open/%s", u, nota)
	}

	for _, target := range []string{
		"/k/principal/n/" + nota + "?fragmento=1",
		"/k/principal/n/" + nota + "?datos=1",
		"/k/principal/n/no-existe.md",
	} {
		if res, _ := get(t, h, target, nil); res.StatusCode == http.StatusInternalServerError {
			t.Errorf("%s = 500", target)
		}
	}
	check(1, "fragmento, datos y 404 no registran")
}

func TestMetricsEndpoint(t *testing.T) {
	// Sin estado no hay panel.
	empty := (&Server{KBs: oneKB(&kbs.KB{})}).Handler()
	if res, _ := get(t, empty, "/k/principal/api/metricas", nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("sin State status = %d; quiero 404", res.StatusCode)
	}

	// Con una búsqueda en el estado, sale en usage y searches.
	s, h, _ := metricsEnv(t)
	if err := s.State.LogSearch("principal", state.Search{
		TS: time.Now(), Source: "web", Query: "configuracion", Results: 1, Paths: []string{"a.md"},
	}, 0); err != nil {
		t.Fatal(err)
	}

	res, body := get(t, h, "/k/principal/api/metricas", nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d\n%s", res.StatusCode, body)
	}
	if ct := res.Header.Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q; quiero application/json", ct)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal([]byte(body), &m); err != nil {
		t.Fatalf("no es JSON: %v\n%s", err, body)
	}
	for _, k := range []string{"kb", "usage", "searches", "daily"} {
		if _, ok := m[k]; !ok {
			t.Errorf("falta la clave %q", k)
		}
	}
	var slug string
	if err := json.Unmarshal(m["kb"], &slug); err != nil || slug != "principal" {
		t.Errorf("kb = %q (%v); quiero principal", m["kb"], err)
	}
	var usage state.Usage
	if err := json.Unmarshal(m["usage"], &usage); err != nil {
		t.Fatal(err)
	}
	if usage.Month != 1 {
		t.Errorf("usage.month = %d; quiero 1", usage.Month)
	}
	var searches []state.Search
	if err := json.Unmarshal(m["searches"], &searches); err != nil {
		t.Fatal(err)
	}
	if len(searches) != 1 || searches[0].Query != "configuracion" {
		t.Errorf("searches = %+v; quiero 1 con query configuracion", searches)
	}
	var daily []state.Daily
	if err := json.Unmarshal(m["daily"], &daily); err != nil || daily == nil {
		t.Errorf("daily = %s (%v); quiero []", m["daily"], err)
	}
}

func TestMetricsRutaLegacy(t *testing.T) {
	_, h, _ := metricsEnv(t)
	res, _ := get(t, h, "/api/metricas", nil)
	if res.StatusCode != http.StatusMovedPermanently {
		t.Errorf("status = %d; quiero 301", res.StatusCode)
	}
	if got := res.Header.Get("Location"); got != "/k/principal/api/metricas" {
		t.Errorf("Location = %q; quiero /k/principal/api/metricas", got)
	}
}
