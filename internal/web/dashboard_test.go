package web

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/duv0-x/scriba/internal/gitvault"
	"github.com/duv0-x/scriba/internal/index"
	"github.com/duv0-x/scriba/internal/kbs"
	"github.com/duv0-x/scriba/internal/state"
	"github.com/duv0-x/scriba/internal/vault"
	"github.com/duv0-x/scriba/internal/writer"
)

// dashVault crea un vault en TempDir (con git si withGit) y devuelve el handler y los bytes en disco.
func dashVault(t *testing.T, withGit bool) (*Server, int) {
	t.Helper()
	dir := t.TempDir()
	today := time.Now().Format(time.DateOnly)
	files := map[string]string{
		"journal/hoy.md": "---\ndate: " + today + "\n---\n# Hoy\n\nuno dos tres [[otra]] [[falta]]\n",
		"docs/otra.md":   "# Otra\n\ncuatro cinco seis\n",
	}
	write := func(rel, content string) {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if withGit {
		if err := gitvault.Init(dir); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct{ agent, verb, rel string }{{"claude", "crea", "journal/hoy.md"}, {"opencode", "actualiza", "docs/otra.md"}} {
		write(c.rel, files[c.rel])
		if !withGit {
			continue
		}
		if _, _, err := gitvault.CommitAll(dir, c.agent, c.agent+": "+c.verb+" "+c.rel); err != nil {
			t.Fatal(err)
		}
	}
	size := 0
	for _, c := range files {
		size += len(c)
	}
	v, err := vault.Open(dir)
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
	return &Server{KBs: oneKB(&kbs.KB{V: v, Ix: ix}), State: st}, size
}

func TestDashboard(t *testing.T) {
	s, size := dashVault(t, true)
	// Una fila vieja (sin resumen) y una nueva con detalle, ambas en la KB de la petición.
	if err := s.State.AddActivity(testKB, state.Activity{
		TS: time.Now().Add(-time.Minute), Agent: "claude", Action: "write", Path: "docs/otra.md",
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.State.AddActivity(testKB, state.Activity{
		TS: time.Now(), Agent: "claude", Action: "create", Path: "journal/hoy.md",
		Client: "claude-code", Summary: `{"add":5}`,
	}); err != nil {
		t.Fatal(err)
	}
	// Dos escrituras seguidas con el mismo mensaje: una sola entrada desplegable.
	for i, p := range []string{"journal/a.md", "journal/b.md"} {
		if err := s.State.AddActivity(testKB, state.Activity{
			TS: time.Now().Add(-time.Duration(i+2) * time.Minute), Agent: "claude", Action: "journal",
			Path: p, Client: "claude-code", Message: "Journal: título", Summary: `{"add":1}`,
		}); err != nil {
			t.Fatal(err)
		}
	}
	res, body := get(t, s.Handler(), "/k/principal/", nil)
	if res.StatusCode != 200 {
		t.Fatalf("status = %d\n%s", res.StatusCode, body)
	}
	today := time.Now().Format(time.DateOnly)
	want := []string{
		"Actividad de la base de conocimiento",
		// tiles
		`<div class="tile-k">Notas</div><div class="tile-v">2 <span class="tile-pill">+2 esta semana</span>`,
		`<div class="tile-k">Palabras</div><div class="tile-v">12 </div>`,
		`<div class="tile-k">Indexadas</div><div class="tile-v">2 <small>/ 2</small>`,
		`<div class="tile-k">Disco</div><div class="tile-v">` + itoa(size) + ` <small>B</small>`,
		// heatmap: hoy hubo 2 commits; la fecha de journal/hoy.md no se suma encima
		`title="` + today + ` · 2"`,
		"2 contribuciones en el último año",
		// actividad reciente: fila nueva (create, con cliente)…
		`<span class="who agent">claude</span>`,
		`<span class="client">(Claude Code)</span>`,
		`<span class="verb">creó</span>`,
		`<span class="folder">journal/</span>`,
		`<a href="/k/principal/n/journal/hoy.md">Hoy</a>`,
		`<span class="lines">+5 líneas</span>`,
		// …y fila vieja (write, sin resumen): solo agente, verbo y título enlazado
		`<span class="verb">editó</span>`,
		`<a href="/k/principal/n/docs/otra.md">Otra</a>`,
		// la ráfaga de 2 notas pinta el título como contador, no como ruta
		`<span class="count">2 notas</span>`,
		`<summary>Ver 2 notas</summary>`,
		// almacenamiento
		"docs/</span>", "journal/</span>",
		"<dt>Wikilinks resueltos</dt><dd>1 / 2</dd>",
	}
	for _, w := range want {
		if !strings.Contains(body, w) {
			t.Errorf("falta %q", w)
		}
	}
	// 53 columnas × 7 días; los días futuros de la última semana van invisibles.
	if n := strings.Count(body, `<i data-l="`) - 5 + strings.Count(body, `<i class="fut">`); n != heatWeeks*7 {
		t.Errorf("celdas del heatmap = %d, quiero %d", n, heatWeeks*7)
	}
	if strings.Contains(body, `<p class="alert" role="status">`) {
		t.Error("aviso sin ?aviso=historial")
	}
	_, body = get(t, s.Handler(), "/k/principal/?aviso=historial", nil)
	if !strings.Contains(body, avisoHistorial) {
		t.Error("falta el aviso de historial")
	}
}

func TestDashboardUso(t *testing.T) {
	s, _ := dashVault(t, true)
	if err := s.State.LogSearch(testKB, state.Search{
		TS: time.Now(), Source: "mcp:claude", Query: "quimbaya", Results: 0, Duration: 2 * time.Millisecond,
	}, 0); err != nil {
		t.Fatal(err)
	}
	if err := s.State.LogUse(testKB, "web", "web_open", "docs/otra.md", time.Now(), 0); err != nil {
		t.Fatal(err)
	}
	res, body := get(t, s.Handler(), "/k/principal/", nil)
	if res.StatusCode != 200 {
		t.Fatalf("status = %d\n%s", res.StatusCode, body)
	}
	for _, w := range []string{"Uso de la base", "quimbaya", "mcp:claude", "Más lenta", ">Otra</a>"} {
		if !strings.Contains(body, w) {
			t.Errorf("falta %q", w)
		}
	}
	// Sin búsquedas ni usos registrados el panel muestra el estado vacío.
	s2, _ := dashVault(t, true)
	_, body = get(t, s2.Handler(), "/k/principal/", nil)
	if !strings.Contains(body, "Aún no hay búsquedas ni lecturas registradas.") {
		t.Error("panel sin datos sin el mensaje de vacío")
	}
}

// TestUsageOf cubre usageOf, ms y fecha (panel "Uso de la base", ADR-018).
func TestUsageOf(t *testing.T) {
	if got := ms(1500 * time.Microsecond); got != "1,5" {
		t.Errorf("ms = %q, quiero \"1,5\"", got)
	}
	if got := fecha(time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)); got != "3 dic 2026" {
		t.Errorf("fecha = %q, quiero \"3 dic 2026\"", got)
	}
	v := usageOf(context.Background(), state.Usage{}, nil)
	if !v.Empty {
		t.Error("usageOf con state.Usage{}: Empty = false")
	}
	if len(v.Tiles) != 4 {
		t.Errorf("tiles = %d, quiero 4", len(v.Tiles))
	}
	if len(v.Lists) != 5 {
		t.Errorf("listas = %d, quiero 5", len(v.Lists))
	}
}

func TestHeatmapRegionTeclado(t *testing.T) {
	s, _ := dashVault(t, true)
	_, body := get(t, s.Handler(), "/k/principal/", nil)
	for _, want := range []string{
		`class="heat-wrap" tabindex="0" role="region" aria-label="Historial anual de notas"`,
		`class="heat-inner"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("dashboard sin %q", want)
		}
	}
}

func TestDashboardSinGit(t *testing.T) {
	s, _ := dashVault(t, false)
	res, body := get(t, s.Handler(), "/k/principal/", nil)
	if res.StatusCode != 200 {
		t.Fatalf("status = %d\n%s", res.StatusCode, body)
	}
	for _, w := range []string{"Todavía no hay actividad en la base.", "1 contribución en el último año", "+1 esta semana"} {
		if !strings.Contains(body, w) {
			t.Errorf("falta %q", w)
		}
	}
}

func TestDashFormats(t *testing.T) {
	now := time.Date(2026, 11, 16, 12, 0, 0, 0, time.Local)
	cases := [][2]string{
		{miles(1284), "1.284"},
		{miles(int64(1234567)), "1.234.567"},
		{humanBytes(43_200_000), "41,2 MB"},
		{humanBytes(2048), "2,0 KB"},
		{wordsTile(184_213).Value, "184"},
		{wordsTile(1500).Value, "1,5"},
		{hace(now.Add(-4*time.Minute), now), "hace 4 min"},
		{hace(now.Add(-24*time.Hour), now), "ayer"},
		{hace(now.Add(-72*time.Hour), now), "hace 3 d"},
	}
	for _, c := range cases {
		if got, want := c[0], c[1]; got != want {
			t.Errorf("got %q, quiero %q", got, want)
		}
	}
	if heatLevel(0) != 0 || heatLevel(2) != 1 || heatLevel(5) != 2 || heatLevel(9) != 3 || heatLevel(10) != 4 {
		t.Error("umbrales del heatmap")
	}
}

func itoa(n int) string { return miles(n) }

// TestFeed cubre `feed`: verbos, cliente, resumen del diff, ráfagas y topes (ADR-015).
func TestFeed(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.Local)
	ctx := context.Background()
	titles := map[string]string{"docs/otra.md": "Otra"}

	mk := func(i int, agent, action, p, msg, sum string) state.Activity {
		return state.Activity{
			TS: now.Add(-time.Duration(i) * time.Minute), Agent: agent, Action: action,
			Path: p, Message: msg, Summary: sum,
		}
	}
	one := func(a state.Activity) feedItem {
		t.Helper()
		got := feed(ctx, []state.Activity{a}, titles, now)
		if len(got) != 1 {
			t.Fatalf("entradas = %d, quiero 1", len(got))
		}
		return got[0]
	}

	// Verbo por acción (y el borrado del watcher, con el agente vacío).
	for _, c := range []struct{ action, agent, verb, who string }{
		{"create", "claude", "creó", "claude"},
		{"write", "claude", "editó", "claude"},
		{"write", writer.WebAgent, "editó desde la web", writer.WebAgent},
		{"append", "claude", "añadió una sección a", "claude"},
		{"journal", "kimi", "registró en el journal", "kimi"},
		{"delete", "", "borró", ""},
		{"push", "claude", "push", "claude"},
	} {
		got := one(mk(0, c.agent, c.action, "docs/otra.md", "", ""))
		if got.Verb != c.verb || got.Who != c.who {
			t.Errorf("%s/%q: verb=%q who=%q, quiero %q/%q", c.action, c.agent, got.Verb, got.Who, c.verb, c.who)
		}
	}

	// Cliente del initialize MCP.
	for _, c := range []struct{ client, want string }{
		{"claude-code", "Claude Code"},
		{"kimi-code", "Kimi Code"},
		{"kimi", "Kimi Code"},
		{"opencode", "opencode"},
		{"otro", "otro"},
	} {
		a := mk(0, "claude", "create", "docs/otra.md", "", `{"add":1}`)
		a.Client = c.client
		if got := one(a); got.Client != c.want {
			t.Errorf("client %q → %q, quiero %q", c.client, got.Client, c.want)
		}
	}

	// Resumen: línea, campo de frontmatter cambiado y secciones.
	a := mk(0, "claude", "write", "docs/otra.md", "", `{"add":1,"del":1,"fm":[{"k":"title","op":"~","old":"Journal 2026-07-30","new":"2026-07-30"}]}`)
	got := one(a)
	if got.Diff != "+1 −1 líneas" {
		t.Errorf("diff = %q", got.Diff)
	}
	if len(got.Changes) != 1 || got.Changes[0] != `title: "Journal 2026-07-30" → "2026-07-30"` {
		t.Errorf("changes = %q", got.Changes)
	}

	a.Summary = `{"add":2,"sec":[{"t":"Nueva","new":true},{"t":"Vieja"}]}`
	if got = one(a); len(got.Changes) != 2 || got.Changes[0] != "nueva sección «Nueva»" || got.Changes[1] != "sección «Vieja»" {
		t.Errorf("secciones = %q", got.Changes)
	}

	// Un borrado solo dice cuántas líneas se quitaron, sin secciones ni campos.
	a = mk(0, "claude", "delete", "docs/otra.md", "", `{"del":7,"sec":[{"t":"Vieja"}]}`)
	if got = one(a); got.Diff != "−7 líneas" || len(got.Changes) != 0 {
		t.Errorf("delete: diff=%q changes=%q", got.Diff, got.Changes)
	}

	// journal: la sección registrada va aparte y no entra en los cambios.
	a = mk(0, "claude", "journal", "journal/2026-07-30.md", "", `{"add":1,"sec":[{"t":"Cierre","new":true}]}`)
	got = one(a)
	if got.Section != "Cierre" || len(got.Changes) != 0 {
		t.Errorf("journal: section=%q changes=%q", got.Section, got.Changes)
	}

	// Un tope de 4 cambios; el cuarto cuenta los que sobran.
	a = mk(0, "claude", "write", "docs/otra.md", "",
		`{"add":3,"sec":[{"t":"A","new":true},{"t":"B","new":true},{"t":"C","new":true}],"fm":[{"k":"x","op":"+"},{"k":"y","op":"-"},{"k":"z","op":"~"}]}`)
	if got = one(a); len(got.Changes) != 4 || got.Changes[3] != "y 3 cambios más" {
		t.Errorf("tope: %q", got.Changes)
	}

	// Ráfaga: tres filas seguidas con el mismo mensaje son una sola entrada.
	burst := []state.Activity{
		mk(0, "claude", "journal", "journal/a.md", "Journal: título", `{"add":1}`),
		mk(1, "claude", "journal", "journal/b.md", "Journal: título", `{"add":1}`),
		mk(2, "claude", "journal", "journal/c.md", "Journal: título", `{"add":1}`),
	}
	gotFeed := feed(ctx, burst, titles, now)
	if len(gotFeed) != 1 {
		t.Fatalf("ráfaga: entradas = %d, quiero 1", len(gotFeed))
	}
	if b := gotFeed[0]; b.Count != 3 || b.Title != "3 notas" || b.Folder != "journal/" ||
		len(b.Items) != 3 || b.Message != "Journal: título" || b.Who != "claude" {
		t.Errorf("ráfaga: count=%d title=%q folder=%q items=%d msg=%q who=%q",
			b.Count, b.Title, b.Folder, len(b.Items), b.Message, b.Who)
	}

	// Mensajes distintos no se agrupan.
	distintos := []state.Activity{
		mk(0, "claude", "journal", "journal/a.md", "m1", `{"add":1}`),
		mk(1, "claude", "journal", "journal/b.md", "m2", `{"add":1}`),
	}
	if gotFeed = feed(ctx, distintos, titles, now); len(gotFeed) != 2 {
		t.Errorf("mensajes distintos: entradas = %d, quiero 2", len(gotFeed))
	}

	// Sin mensaje tampoco se agrupan.
	sinMensaje := []state.Activity{
		mk(0, "claude", "journal", "journal/a.md", "", `{"add":1}`),
		mk(1, "claude", "journal", "journal/b.md", "", `{"add":1}`),
	}
	if gotFeed = feed(ctx, sinMensaje, titles, now); len(gotFeed) != 2 {
		t.Errorf("sin mensaje: entradas = %d, quiero 2", len(gotFeed))
	}

	// La misma nota dos veces: una entrada con "2 escrituras".
	misma := []state.Activity{
		mk(0, "claude", "write", "docs/otra.md", "m", `{"add":1}`),
		mk(1, "claude", "write", "docs/otra.md", "m", `{"add":1}`),
	}
	gotFeed = feed(ctx, misma, titles, now)
	if len(gotFeed) != 1 {
		t.Fatalf("misma nota: entradas = %d, quiero 1", len(gotFeed))
	}
	if m := gotFeed[0]; m.Count != 1 || m.Diff != "2 escrituras" || m.Title != "Otra" ||
		m.Folder != "docs/" || m.Href == "" || len(m.Items) != 2 {
		t.Errorf("misma nota: count=%d diff=%q title=%q folder=%q href=%q items=%d",
			m.Count, m.Diff, m.Title, m.Folder, m.Href, len(m.Items))
	}

	// El panel entra como mucho 12 entradas.
	var many []state.Activity
	for i := 0; i < 20; i++ {
		many = append(many, mk(i, "claude", "write", "docs/otra.md", "", ""))
	}
	if gotFeed = feed(ctx, many, titles, now); len(gotFeed) != 12 {
		t.Errorf("tope: entradas = %d, quiero 12", len(gotFeed))
	}
}
