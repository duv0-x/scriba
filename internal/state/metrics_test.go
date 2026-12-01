package state

import (
	"math"
	"path/filepath"
	"testing"
	"time"
)

func searchesOf(t *testing.T, s *Store, kb string) []Search {
	t.Helper()
	out, err := s.Searches(kb, time.Unix(0, 0), 100)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestLogSearch(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "state.db"))
	t0 := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	q := Search{TS: t0, Source: "web", Query: "foo", Results: 3, Duration: 5 * time.Millisecond, Paths: []string{"a.md", "b.md"}}
	if err := s.LogSearch("kb", q, 0); err != nil {
		t.Fatal(err)
	}
	got := searchesOf(t, s, "kb")
	if len(got) != 1 {
		t.Fatalf("filas: %d", len(got))
	}
	g := got[0]
	if !g.TS.Equal(t0) || g.Source != "web" || g.Query != "foo" || g.Results != 3 ||
		g.Duration != 5*time.Millisecond || len(g.Paths) != 2 || g.Paths[0] != "a.md" || g.Paths[1] != "b.md" || g.Opened != "" {
		t.Fatalf("búsqueda: %+v", g)
	}

	// Con burst = 0 siempre inserta, aunque sea la misma fuente y muy juntas.
	if err := s.LogSearch("kb", Search{TS: t0.Add(time.Second), Source: "web", Query: "bar"}, 0); err != nil {
		t.Fatal(err)
	}
	if got := searchesOf(t, s, "kb"); len(got) != 2 {
		t.Fatalf("burst=0 debió insertar: %d filas", len(got))
	}
}

func TestLogSearchBurst(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "state.db"))
	t0 := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	if err := s.LogSearch("kb", Search{TS: t0, Source: "web", Query: "uno"}, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	// A 2 s, dentro del burst 5 s: se fusiona y queda la segunda query.
	if err := s.LogSearch("kb", Search{TS: t0.Add(2 * time.Second), Source: "web", Query: "dos", Results: 1}, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	got := searchesOf(t, s, "kb")
	if len(got) != 1 || got[0].Query != "dos" || got[0].Results != 1 || !got[0].TS.Equal(t0.Add(2*time.Second)) {
		t.Fatalf("fusión: %+v", got)
	}
	// A 10 s de la primera (8 s de la fusionada): fuera de la ventana, inserta.
	if err := s.LogSearch("kb", Search{TS: t0.Add(10 * time.Second), Source: "web", Query: "tres"}, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if got := searchesOf(t, s, "kb"); len(got) != 2 {
		t.Fatalf("fuera de ventana: %d filas", len(got))
	}
}

func TestLogSearchBurstYaAbierta(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "state.db"))
	t0 := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	if err := s.LogSearch("kb", Search{TS: t0, Source: "web", Query: "uno", Paths: []string{"a.md"}}, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	// Se abre un resultado: la fila queda con opened y ya no se fusiona.
	if err := s.LogUse("kb", "web", "web_open", "a.md", t0.Add(time.Minute), 10*time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := s.LogSearch("kb", Search{TS: t0.Add(2 * time.Second), Source: "web", Query: "dos"}, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	got := searchesOf(t, s, "kb")
	if len(got) != 2 {
		t.Fatalf("con opened no se fusiona: %d filas", len(got))
	}
	if got[1].Opened != "a.md" || got[0].Query != "dos" {
		t.Fatalf("filas: %+v", got)
	}
}

func TestLogUseMarcaOpened(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "state.db"))
	t0 := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	if err := s.LogSearch("kb", Search{TS: t0, Source: "mcp:x", Query: "q", Paths: []string{"a/b.md", "c/d.md"}}, 0); err != nil {
		t.Fatal(err)
	}
	if err := s.LogUse("kb", "mcp:x", "kb_read", "a/b.md", t0.Add(5*time.Minute), 10*time.Minute); err != nil {
		t.Fatal(err)
	}
	got := searchesOf(t, s, "kb")
	if got[0].Opened != "a/b.md" {
		t.Fatalf("opened: %+v", got[0])
	}
	var n int
	if err := s.db.QueryRow("SELECT count(*) FROM uses").Scan(&n); err != nil || n != 1 {
		t.Fatalf("uses: %d %v", n, err)
	}
}

func TestLogUseNoMarca(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "state.db"))
	t0 := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	if err := s.LogSearch("kb", Search{TS: t0, Source: "mcp:x", Query: "q", Paths: []string{"a/b.md"}}, 0); err != nil {
		t.Fatal(err)
	}
	casos := []struct {
		name, source, tool, path string
		ts                       time.Time
	}{
		{"fuera de ventana", "mcp:x", "kb_read", "a/b.md", t0.Add(15 * time.Minute)},
		{"ruta que no estaba", "mcp:x", "kb_read", "zzz.md", t0.Add(time.Minute)},
		{"otra source", "web", "web_open", "a/b.md", t0.Add(time.Minute)},
		{"tool kb_list", "mcp:x", "kb_list", "a/b.md", t0.Add(time.Minute)},
	}
	for _, c := range casos {
		if err := s.LogUse("kb", c.source, c.tool, c.path, c.ts, 10*time.Minute); err != nil {
			t.Fatal(err)
		}
		if got := searchesOf(t, s, "kb"); got[0].Opened != "" {
			t.Fatalf("%s: marcó opened", c.name)
		}
	}
}

// usageFixture inserta las 10 búsquedas conocidas del test de Usage.
func usageFixture(t *testing.T, s *Store, today time.Time) {
	t.Helper()
	results := []int{2, 0, 3, 1, 0, 4, 2, 1, 5, 3}
	queries := []string{"Foo ", "nada", "bar", "baz", "nada", "foo", "qux", "zap", "foo2", "bar2"}
	sources := []string{"web", "web", "web", "mcp:a", "web", "mcp:a", "web", "mcp:a", "mcp:a", "web"}
	opened := map[string]bool{"bar": true, "baz": true, "foo": true, "qux": true, "foo2": true}
	base := today.AddDate(0, 0, -20)
	for i := range queries {
		ts := base.Add(time.Duration(i) * time.Hour)
		if i == 0 {
			ts = today.Add(time.Hour) // hoy
		} else if i == 1 {
			ts = today.AddDate(0, 0, -3) // esta semana
		}
		q := Search{TS: ts, Source: sources[i], Query: queries[i], Results: results[i], Duration: time.Duration(i+1) * time.Millisecond}
		if err := s.LogSearch("kb", q, 0); err != nil {
			t.Fatal(err)
		}
		if opened[queries[i]] {
			if _, err := s.db.Exec("UPDATE searches SET opened = 'x' WHERE query = ?", queries[i]); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func localToday() time.Time {
	now := time.Now()
	return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
}

func TestUsage(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "state.db"))
	today := localToday()
	usageFixture(t, s, today)

	u, err := s.Usage("kb", today)
	if err != nil {
		t.Fatal(err)
	}
	if u.Today != 1 || u.Week != 2 || u.Month != 10 {
		t.Fatalf("ventanas: today=%d week=%d month=%d", u.Today, u.Week, u.Month)
	}
	if u.Useful != 50 || u.Empty != 20 || math.Abs(u.AvgResults-2.1) > 1e-9 {
		t.Fatalf("useful=%v empty=%v avg=%v", u.Useful, u.Empty, u.AvgResults)
	}
	if len(u.BySource) != 2 || u.BySource[0] != (Count{Key: "web", N: 6}) || u.BySource[1] != (Count{Key: "mcp:a", N: 4}) {
		t.Fatalf("by_source: %+v", u.BySource)
	}
	if u.P50 != 5*time.Millisecond || u.P95 != 10*time.Millisecond {
		t.Fatalf("p50=%v p95=%v", u.P50, u.P95)
	}
	if u.Slowest == nil || u.Slowest.Query != "bar2" || u.Slowest.Duration != 10*time.Millisecond {
		t.Fatalf("slowest: %+v", u.Slowest)
	}
	// Fastest ignora las de results = 0.
	if u.Fastest == nil || u.Fastest.Query != "Foo " || u.Fastest.Duration != time.Millisecond {
		t.Fatalf("fastest: %+v", u.Fastest)
	}

	// TopQueries agrupa "Foo " y "foo" (lower + trim): 10 filas, 8 claves.
	if len(u.TopQueries) != 8 {
		t.Fatalf("top_queries: %+v", u.TopQueries)
	}
	top := map[string]int{}
	for _, c := range u.TopQueries {
		top[c.Key] = c.N
	}
	if top["foo"] != 2 || top["nada"] != 2 {
		t.Fatalf("top_queries: %+v", u.TopQueries)
	}
	if len(u.TopEmpty) != 1 || u.TopEmpty[0] != (Count{Key: "nada", N: 2}) {
		t.Fatalf("top_empty: %+v", u.TopEmpty)
	}
	if len(u.ReadWrite) != 2 ||
		u.ReadWrite[0] != (ReadWrite{Source: "web", Reads: 6}) ||
		u.ReadWrite[1] != (ReadWrite{Source: "mcp:a", Reads: 4}) {
		t.Fatalf("read_write: %+v", u.ReadWrite)
	}
}

func TestUsageVacio(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "state.db"))
	u, err := s.Usage("kb", localToday())
	if err != nil {
		t.Fatal(err)
	}
	if u.Today != 0 || u.Week != 0 || u.Month != 0 || u.Useful != 0 || u.Empty != 0 || u.AvgResults != 0 ||
		u.P50 != 0 || u.P95 != 0 || u.Slowest != nil || u.Fastest != nil {
		t.Fatalf("vacío: %+v", u)
	}
	// Los slices vacíos van como [] (no nil) para el JSON.
	if u.BySource == nil || u.TopQueries == nil || u.TopEmpty == nil || u.TopRead == nil || u.ReadWrite == nil {
		t.Fatalf("slices nil: %+v", u)
	}
}

func TestUsageTopRead(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "state.db"))
	today := localToday()
	uses := []struct {
		tool, path string
		n          int
	}{
		{"kb_read", "a.md", 3},
		{"web_open", "b.md", 2},
		{"kb_list", "c.md", 1}, // no es lectura de nota
		{"kb_read", "", 1},     // sin ruta
	}
	i := 0
	for _, us := range uses {
		for range us.n {
			if err := s.LogUse("kb", "web", us.tool, us.path, today.Add(time.Duration(i)*time.Hour), 10*time.Minute); err != nil {
				t.Fatal(err)
			}
			i++
		}
	}
	u, err := s.Usage("kb", today)
	if err != nil {
		t.Fatal(err)
	}
	want := []Count{{Key: "a.md", N: 3}, {Key: "b.md", N: 2}}
	if len(u.TopRead) != len(want) {
		t.Fatalf("top_read: %+v", u.TopRead)
	}
	for i, c := range want {
		if u.TopRead[i] != c {
			t.Fatalf("top_read[%d] = %+v, se esperaba %+v", i, u.TopRead[i], c)
		}
	}
}

func TestUsageReadWrite(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "state.db"))
	today := localToday()
	ts := today.Add(time.Hour)
	// web: 2 búsquedas + kb_read → 3 Reads; kb_write → 1 Write.
	for range 2 {
		if err := s.LogSearch("kb", Search{TS: ts, Source: "web", Query: "q"}, 0); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.LogSearch("kb", Search{TS: ts, Source: "mcp:a", Query: "q"}, 0); err != nil {
		t.Fatal(err)
	}
	for _, us := range []struct{ source, tool string }{
		{"web", "kb_read"}, {"web", "kb_write"}, {"mcp:a", "kb_append"}, {"mcp:a", "kb_list"},
	} {
		if err := s.LogUse("kb", us.source, us.tool, "", ts, 10*time.Minute); err != nil {
			t.Fatal(err)
		}
	}
	u, err := s.Usage("kb", today)
	if err != nil {
		t.Fatal(err)
	}
	want := []ReadWrite{
		{Source: "web", Reads: 3, Writes: 1},
		{Source: "mcp:a", Reads: 2, Writes: 1},
	}
	if len(u.ReadWrite) != len(want) {
		t.Fatalf("read_write: %+v", u.ReadWrite)
	}
	for i, rw := range want {
		if u.ReadWrite[i] != rw {
			t.Fatalf("read_write[%d] = %+v, se esperaba %+v", i, u.ReadWrite[i], rw)
		}
	}
}

func TestPurgeMetrics(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "state.db"))
	may10 := time.Date(2024, 5, 10, 10, 0, 0, 0, time.UTC)
	may11 := time.Date(2024, 5, 11, 9, 0, 0, 0, time.UTC)
	may12 := time.Date(2024, 5, 12, 8, 0, 0, 0, time.UTC)
	before := time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC)
	newTS := time.Date(2024, 6, 5, 12, 0, 0, 0, time.UTC)

	// Detalle viejo: uses y búsquedas (una vacía, una útil, el resto normales).
	for _, u := range []struct {
		source, tool string
		ts           time.Time
	}{
		{"web", "kb_read", may10},
		{"web", "kb_read", may10.Add(5 * time.Minute)},
		{"web", "kb_write", may10.Add(time.Hour)},
		{"mcp:a", "kb_read", may11},
	} {
		if err := s.LogUse("kb", u.source, u.tool, "", u.ts, 10*time.Minute); err != nil {
			t.Fatal(err)
		}
	}
	viejas := []Search{
		{TS: may10.Add(2 * time.Hour), Source: "web", Query: "vacia"},
		{TS: may10.Add(3 * time.Hour), Source: "web", Query: "util", Results: 3},
		{TS: may12, Source: "web", Query: "normal", Results: 1},
		{TS: may11, Source: "mcp:a", Query: "otra"},
	}
	for _, q := range viejas {
		if err := s.LogSearch("kb", q, 0); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.db.Exec("UPDATE searches SET opened = 'x' WHERE query = 'util'"); err != nil {
		t.Fatal(err)
	}
	// Detalle nuevo: sobrevive a la purga.
	if err := s.LogSearch("kb", Search{TS: newTS, Source: "web", Query: "nueva", Results: 1}, 0); err != nil {
		t.Fatal(err)
	}
	if err := s.LogUse("kb", "web", "kb_read", "", newTS, 10*time.Minute); err != nil {
		t.Fatal(err)
	}

	checkDaily := func(want map[[3]string]int) {
		t.Helper()
		d, err := s.MetricsDaily("kb")
		if err != nil {
			t.Fatal(err)
		}
		got := map[[3]string]int{}
		for _, x := range d {
			got[[3]string{x.Day, x.Source, x.Metric}] = x.N
		}
		if len(got) != len(want) {
			t.Fatalf("metrics_daily: %v, se esperaba %v", got, want)
		}
		for k, v := range want {
			if got[k] != v {
				t.Fatalf("metrics_daily%v = %d, se esperaba %d (%v)", k, got[k], v, got)
			}
		}
	}
	want := map[[3]string]int{
		{"2024-05-10", "web", "kb_read"}:        2,
		{"2024-05-10", "web", "kb_write"}:       1,
		{"2024-05-11", "mcp:a", "kb_read"}:      1,
		{"2024-05-10", "web", "search"}:         2,
		{"2024-05-10", "web", "search_empty"}:   1,
		{"2024-05-10", "web", "search_useful"}:  1,
		{"2024-05-12", "web", "search"}:         1,
		{"2024-05-11", "mcp:a", "search"}:       1,
		{"2024-05-11", "mcp:a", "search_empty"}: 1,
	}

	if err := s.PurgeMetrics(before); err != nil {
		t.Fatal(err)
	}
	checkDaily(want)
	// Las filas viejas desaparecen del detalle; las nuevas se quedan.
	if got := searchesOf(t, s, "kb"); len(got) != 1 || !got[0].TS.Equal(newTS) {
		t.Fatalf("searches tras purga: %+v", got)
	}
	var nu int
	if err := s.db.QueryRow("SELECT count(*) FROM uses").Scan(&nu); err != nil || nu != 1 {
		t.Fatalf("uses tras purga: %d %v", nu, err)
	}

	// Segunda pasada con otra fila vieja: el upsert suma a lo ya agregado.
	if err := s.LogSearch("kb", Search{TS: may10, Source: "web", Query: "extra", Results: 1}, 0); err != nil {
		t.Fatal(err)
	}
	if err := s.PurgeMetrics(before); err != nil {
		t.Fatal(err)
	}
	want[[3]string{"2024-05-10", "web", "search"}] = 3
	checkDaily(want)
	if got := searchesOf(t, s, "kb"); len(got) != 1 {
		t.Fatalf("searches tras segunda purga: %+v", got)
	}
}
