package web

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/duv0-x/scriba/internal/gitvault"
	"github.com/duv0-x/scriba/internal/index"
	"github.com/duv0-x/scriba/internal/notediff"
	"github.com/duv0-x/scriba/internal/state"
	"github.com/duv0-x/scriba/internal/writer"
)

// heatWeeks son las columnas del heatmap: 52 semanas completas más la actual.
const heatWeeks = 53

var mesesCortos = [...]string{"Ene", "Feb", "Mar", "Abr", "May", "Jun", "Jul", "Ago", "Sep", "Oct", "Nov", "Dic"}

type tile struct {
	Label, Value, Unit, Hint string
	Pill                     bool // el hint va como chip
}

type heatCell struct {
	Title  string
	Level  int
	Future bool // día posterior a hoy: celda invisible
}

// feedItem es una entrada del panel "Actividad reciente" (ADR-015).
type feedItem struct {
	Who     string // agente; "" = borrado detectado en disco
	Client  string // "Claude Code"…; "" = desconocido o fila vieja
	Verb    string
	Folder  string // "tickets/personal/"; "" en la raíz o en filas viejas
	Title   string
	Href    string // "" = la nota ya no está en el índice
	Section string // journal: título de la sección registrada
	Diff    string // "+3 −1 líneas"
	Changes []string
	Message string
	Ago     string
	At      time.Time
	Count   int        // nº de notas distintas de una ráfaga; 0 = entrada simple
	Items   []feedItem // la ráfaga, desplegable (cada una sin Who/Client/Verb/Message repetidos)
}

// usageView es el panel "Uso de la base" (ADR-018).
type usageView struct {
	Empty   bool
	Tiles   []tile
	Records []usageRecord
	Lists   []rankList
}

// usageRecord es un récord de velocidad (la más lenta o la más rápida).
type usageRecord struct {
	Label, Query, Value, Date string // "Más lenta", consulta, "12,3 ms", "3 dic 2026"
	At                        time.Time
}

// rankList es una lista ordenada con su conteo a la derecha.
type rankList struct {
	Title, Empty string // Empty: texto si no hay filas
	Rows         []rankRow
}

// rankRow es una fila de una rankList; Href "" = sin enlace.
type rankRow struct{ Label, Href, Value string }

type storageSeg struct {
	Key, Name, Size string // Key: color del segmento ("0".."3", "o" = otros)
	Pct             float64
}

type dashData struct {
	Aviso   string
	Tiles   []tile
	Heat    []heatCell
	Months  []string // una etiqueta (o "") por columna
	Total   string
	Feed    []feedItem
	Storage []storageSeg
	Links   string     // "resueltos / total"; "" = sin wikilinks
	Usage   *usageView // nil = sin State
}

func (s *kbServer) dashboard(w http.ResponseWriter, r *http.Request) {
	sh, err := s.shellFor(r, "")
	if err != nil {
		serverError(w, err)
		return
	}
	d, err := s.dashData(r.Context(), time.Now())
	if err != nil {
		serverError(w, err)
		return
	}
	if r.URL.Query().Get("aviso") == "historial" {
		d.Aviso = avisoHistorial
	}
	page(w, r, http.StatusOK, layout(sh, "Scriba", dashboardPage(d)))
}

func (s *kbServer) dashData(ctx context.Context, now time.Time) (dashData, error) {
	var d dashData
	root := s.V.Root
	refs, err := s.Ix.Refs()
	if err != nil {
		return d, err
	}
	indexed, err := s.Ix.NoteCount()
	if err != nil {
		return d, err
	}
	ds, err := s.diskStats()
	if err != nil {
		return d, err
	}
	titles := make(map[string]string, len(refs))
	for _, r := range refs {
		titles[r.Path] = r.Title
	}

	today := day(now)
	weekAgo := today.AddDate(0, 0, -6)
	start := today.AddDate(0, 0, -int(today.Weekday())-7*(heatWeeks-1))
	gs, err := gitStats(ctx, root, weekAgo, start)
	if err != nil {
		return d, err
	}
	week := map[string]bool{}
	for _, c := range gs.week {
		for _, f := range c.Files {
			if strings.HasSuffix(f, ".md") {
				week[f] = true
			}
		}
	}
	for _, r := range refs {
		if t, ok := noteDay(r.Date); ok && !t.Before(weekAgo) && !t.After(today) {
			week[r.Path] = true
		}
	}

	d.Tiles = []tile{
		{Label: "Notas", Value: miles(indexed), Hint: fmt.Sprintf("+%s esta semana", miles(len(week))), Pill: true},
		wordsTile(ds.words),
		{Label: "Indexadas", Value: miles(indexed), Unit: "/ " + miles(ds.notes), Hint: "FTS5"},
		bytesTile(ds.total),
	}

	heatmap(&d, gs.days, refs, start, today)

	if s.State != nil {
		rows, err := s.State.Activity(s.Slug, time.Unix(0, 0), 200)
		if err != nil {
			return d, err
		}
		d.Feed = feed(ctx, rows, titles, now)
		u, err := s.State.Usage(s.Slug, today)
		if err != nil {
			return d, err
		}
		d.Usage = usageOf(ctx, u, titles)
	}

	d.Storage = ds.storage
	if ds.links > 0 {
		d.Links = miles(ds.resolved) + " / " + miles(ds.links)
	}
	return d, nil
}

// heatmap llena d.Heat columna a columna (domingo a sábado), desde start hasta la semana de today.
// Cada día cuenta sus commits; si no tuvo ninguno, las notas fechadas ese día (así se ve el
// historial importado sin commits sin contar dos veces lo que sí tiene commit).
func heatmap(d *dashData, commits map[string]int, refs []index.NoteRef, start, today time.Time) {
	dated := map[string]int{}
	for _, r := range refs {
		if t, ok := noteDay(r.Date); ok {
			dated[t.Format(time.DateOnly)]++
		}
	}
	total := 0
	d.Months = make([]string, heatWeeks)
	for i := range heatWeeks * 7 {
		t := start.AddDate(0, 0, i)
		if i%7 == 0 {
			col := i / 7
			prev := t.AddDate(0, 0, -7)
			// La primera columna se etiqueta solo si el mes no cambia enseguida (evita solapes).
			if (col > 0 && t.Month() != prev.Month()) || (col == 0 && t.Month() == t.AddDate(0, 0, 14).Month()) {
				d.Months[col] = mesesCortos[t.Month()-1]
			}
		}
		if t.After(today) {
			d.Heat = append(d.Heat, heatCell{Future: true})
			continue
		}
		key := t.Format(time.DateOnly)
		n := commits[key]
		if n == 0 {
			n = dated[key]
		}
		total += n
		d.Heat = append(d.Heat, heatCell{Title: fmt.Sprintf("%s · %d", key, n), Level: heatLevel(n)})
	}
	d.Total = miles(total) + " contribuciones"
	if total == 1 {
		d.Total = "1 contribución"
	}
}

type gitStat struct {
	week []gitvault.Commit // commits desde weekAgo
	days map[string]int    // commits por día desde el inicio del heatmap
}

// shortcut: caché global como diskCache; se invalida al cambiar HEAD o el día (1 proceso git por petición).
var gitCache struct {
	sync.Mutex
	root, head string
	weekAgo    time.Time
	st         gitStat
}

// gitStats lee el historial que usa el dashboard; en caliente solo corre git rev-parse HEAD.
func gitStats(ctx context.Context, root string, weekAgo, start time.Time) (gitStat, error) {
	head, _ := gitvault.Head(root) // sin repo o sin commits: "" (Log y DayCounts devuelven vacío)
	gitCache.Lock()
	defer gitCache.Unlock()
	if gitCache.root == root && gitCache.head == head && gitCache.weekAgo.Equal(weekAgo) {
		return gitCache.st, nil
	}
	var st gitStat
	var err error
	if st.week, err = gitvault.Log(ctx, root, weekAgo, 0); err != nil {
		return st, err
	}
	if st.days, err = gitvault.DayCounts(ctx, root, start); err != nil {
		return st, err
	}
	gitCache.root, gitCache.head, gitCache.weekAgo, gitCache.st = root, head, weekAgo, st
	return st, nil
}

func heatLevel(n int) int {
	switch {
	case n == 0:
		return 0
	case n <= 2:
		return 1
	case n <= 5:
		return 2
	case n <= 9:
		return 3
	}
	return 4
}

type diskStat struct {
	total, words, notes, links, resolved int64
	storage                              []storageSeg
}

// shortcut: caché global por raíz del vault (30 s); si un Server necesita la suya, moverla al struct.
var diskCache struct {
	sync.Mutex
	root string
	at   time.Time
	st   diskStat
}

// diskStats recorre el vault (sin .git) una vez cada 30 s: tamaños, palabras y wikilinks.
func (s *kbServer) diskStats() (diskStat, error) {
	diskCache.Lock()
	defer diskCache.Unlock()
	if diskCache.root == s.V.Root && time.Since(diskCache.at) < 30*time.Second {
		return diskCache.st, nil
	}
	var st diskStat
	byDir := map[string]int64{}
	err := filepath.WalkDir(s.V.Root, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if e.IsDir() {
			if e.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := e.Info()
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(s.V.Root, p)
		top, _, nested := strings.Cut(filepath.ToSlash(rel), "/")
		if !nested {
			top = "" // archivos sueltos en la raíz van a "otros"
		}
		byDir[top] += info.Size()
		st.total += info.Size()
		return nil
	})
	if err != nil {
		return st, err
	}
	err = s.V.Walk(func(rel string) error {
		st.notes++
		if n, err := s.V.Read(rel); err == nil {
			st.words += int64(n.Words)
		}
		links, err := s.Ix.Outlinks(rel)
		if err != nil {
			return err
		}
		for _, l := range links {
			st.links++
			if l.Exists {
				st.resolved++
			}
		}
		return nil
	})
	if err != nil {
		return st, err
	}
	st.storage = storage(byDir, st.total)
	diskCache.root, diskCache.at, diskCache.st = s.V.Root, time.Now(), st
	return st, nil
}

// storage: las 4 carpetas raíz más grandes y el resto como "otros".
func storage(byDir map[string]int64, total int64) []storageSeg {
	if total == 0 {
		return nil
	}
	names := make([]string, 0, len(byDir))
	for k := range byDir {
		if k != "" {
			names = append(names, k)
		}
	}
	sort.Slice(names, func(i, j int) bool {
		a, b := byDir[names[i]], byDir[names[j]]
		return a > b || (a == b && names[i] < names[j])
	})
	var out []storageSeg
	rest := byDir[""]
	for i, n := range names {
		if i >= 4 {
			rest += byDir[n]
			continue
		}
		out = append(out, storageSeg{Key: strconv.Itoa(i), Name: n + "/", Size: humanBytes(byDir[n]), Pct: pct(byDir[n], total)})
	}
	if rest > 0 {
		out = append(out, storageSeg{Key: "o", Name: "otros", Size: humanBytes(rest), Pct: pct(rest, total)})
	}
	return out
}

func pct(n, total int64) float64 { return float64(n) * 100 / float64(total) }

func day(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, t.Location())
}

// noteDay interpreta el date del frontmatter (los primeros 10 caracteres, YYYY-MM-DD) en hora local.
func noteDay(s string) (time.Time, bool) {
	if len(s) < 10 {
		return time.Time{}, false
	}
	t, err := time.ParseInLocation(time.DateOnly, s[:10], time.Local)
	return t, err == nil
}

// feed arma las entradas del panel desde la tabla activity (ADR-015): como mucho 12,
// con las ráfagas de filas seguidas del mismo agente, acción y mensaje contadas como una.
func feed(ctx context.Context, rows []state.Activity, titles map[string]string, now time.Time) []feedItem {
	var out []feedItem
	for i := 0; i < len(rows) && len(out) < 12; {
		n := 1
		if rows[i].Message != "" {
			for i+n < len(rows) && rows[i+n].Agent == rows[i].Agent &&
				rows[i+n].Action == rows[i].Action && rows[i+n].Message == rows[i].Message {
				n++
			}
		}
		if n == 1 {
			out = append(out, feedEntry(ctx, rows[i], titles, now))
			i++
			continue
		}
		out = append(out, feedBurst(ctx, rows[i:i+n], titles, now))
		i += n
	}
	return out
}

// feedEntry convierte una fila en una entrada simple.
func feedEntry(ctx context.Context, a state.Activity, titles map[string]string, now time.Time) feedItem {
	it := feedItem{
		Who: a.Agent, Verb: verbOf(a.Action, a.Agent), Message: a.Message,
		At: a.TS, Ago: hace(a.TS, now),
	}
	if t, ok := titles[a.Path]; ok {
		it.Title, it.Href = t, string(noteHref(ctx, a.Path))
	} else {
		it.Title = a.Path
	}
	sum, ok := summaryOf(a)
	if !ok {
		return it // fila vieja: sin cliente, carpeta, diff ni cambios
	}
	it.Client = clientLabel(a.Client)
	if d := path.Dir(a.Path); d != "." {
		it.Folder = d + "/"
	}
	if _, indexed := titles[a.Path]; !indexed {
		it.Title = strings.TrimSuffix(path.Base(a.Path), ".md")
	}
	it.Title = datedLabel(a.Path, it.Title)
	it.Diff, it.Changes = diffOf(a.Action, sum)
	if a.Action == "journal" {
		for _, s := range sum.Sections {
			if s.New {
				it.Section = s.Title
				break
			}
		}
	}
	return it
}

// feedBurst agrupa filas consecutivas del mismo agente, acción y mensaje en una entrada
// desplegable; la primera (la más reciente) pinta quién, cuándo y qué mensaje.
func feedBurst(ctx context.Context, rows []state.Activity, titles map[string]string, now time.Time) feedItem {
	first := feedEntry(ctx, rows[0], titles, now)
	out := feedItem{
		Who: first.Who, Client: first.Client, Verb: first.Verb, Message: first.Message,
		At: first.At, Ago: first.Ago, Items: make([]feedItem, 0, len(rows)),
	}
	paths, folders := map[string]bool{}, map[string]bool{}
	for _, r := range rows {
		it := feedEntry(ctx, r, titles, now)
		out.Items = append(out.Items, it)
		paths[r.Path] = true
		folders[it.Folder] = true
	}
	out.Count = len(paths)
	out.Title = fmt.Sprintf("%d notas", out.Count)
	switch {
	case out.Count == 1: // la misma nota repetida: no es "1 nota"
		out.Title, out.Folder, out.Href = first.Title, first.Folder, first.Href
		out.Diff = fmt.Sprintf("%d escrituras", len(rows))
	case len(folders) == 1:
		for f := range folders {
			out.Folder = f
		}
	}
	return out
}

// verbOf deriva el verbo que se pinta de la acción registrada (ADR-015).
func verbOf(action, agent string) string {
	switch action {
	case "create":
		return "creó"
	case "write":
		if agent == writer.WebAgent {
			return "editó desde la web"
		}
		return "editó"
	case "append":
		return "añadió una sección a"
	case "journal":
		return "registró en el journal"
	case "delete":
		return "borró"
	}
	return action
}

// clientLabel nombra el harness del agente para distinguirlo cuando comparte token.
func clientLabel(name string) string {
	switch name {
	case "claude-code":
		return "Claude Code"
	case "kimi-code", "kimi":
		return "Kimi Code"
	case "opencode":
		return "opencode"
	}
	return name
}

// summaryOf decodifica el resumen del cambio; una fila sin resumen o con JSON roto
// se pinta como las entradas anteriores a ADR-015.
func summaryOf(a state.Activity) (notediff.Summary, bool) {
	var s notediff.Summary
	if a.Summary == "" {
		return s, false
	}
	if err := json.Unmarshal([]byte(a.Summary), &s); err != nil {
		return s, false
	}
	return s, true
}

// diffOf traduce el resumen a la línea "+N −M líneas" y a la lista de cambios (máx. 4).
func diffOf(action string, s notediff.Summary) (string, []string) {
	// Un borrado no lista secciones ni campos, solo lo que se quitó.
	if action == "delete" {
		if s.Removed == 0 {
			return "", nil
		}
		return fmt.Sprintf("−%d líneas", s.Removed), nil
	}
	var diff string
	switch {
	case s.Added == 0 && s.Removed == 0:
	case action == "create":
		diff = fmt.Sprintf("+%d líneas", s.Added)
	default:
		diff = fmt.Sprintf("+%d −%d líneas", s.Added, s.Removed)
	}
	var ch []string
	if action != "create" && action != "journal" {
		for _, sec := range s.Sections {
			if sec.New {
				ch = append(ch, "nueva sección «"+sec.Title+"»")
			} else {
				ch = append(ch, "sección «"+sec.Title+"»")
			}
		}
	}
	if action != "create" {
		for _, f := range s.Fields {
			ch = append(ch, fieldChange(f))
		}
	}
	if len(ch) > 4 {
		ch = append(ch[:3], fmt.Sprintf("y %d cambios más", len(ch)-3))
	}
	return diff, ch
}

// fieldChange describe un campo del frontmatter; sin los dos valores no adivinamos.
func fieldChange(f notediff.Field) string {
	switch f.Op {
	case "-":
		return f.Key + " (quitado)"
	case "+":
		if f.New != "" {
			return fmt.Sprintf("%s: %q (nuevo)", f.Key, f.New)
		}
	case "~":
		if f.Old != "" && f.New != "" {
			return fmt.Sprintf("%s: %q → %q", f.Key, f.Old, f.New)
		}
	}
	return f.Key + " (cambió)"
}

func hace(t, now time.Time) string {
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return "ahora"
	case d < time.Hour:
		return fmt.Sprintf("hace %d min", int(d.Minutes()))
	case day(t).Equal(day(now)):
		return fmt.Sprintf("hace %d h", int(d.Hours()))
	}
	days := int(day(now).Sub(day(t)).Hours()/24 + 0.5)
	if days == 1 {
		return "ayer"
	}
	return fmt.Sprintf("hace %d d", days)
}

// miles formatea con punto como separador de miles (1.284).
func miles[T int | int64](n T) string {
	s := strconv.FormatInt(int64(n), 10)
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	var b strings.Builder
	for i, c := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte('.')
		}
		b.WriteRune(c)
	}
	if neg {
		return "-" + b.String()
	}
	return b.String()
}

// decimal: un decimal con coma (41,2).
func decimal(f float64) string {
	return strings.Replace(strconv.FormatFloat(f, 'f', 1, 64), ".", ",", 1)
}

func wordsTile(w int64) tile {
	t := tile{Label: "Palabras"}
	switch {
	case w < 1000:
		t.Value = miles(w)
	case w < 10000:
		t.Value, t.Unit = decimal(float64(w)/1000), "k"
	default:
		t.Value, t.Unit = miles((w+500)/1000), "k"
	}
	return t
}

func bytesTile(n int64) tile {
	v, u, _ := strings.Cut(humanBytes(n), " ")
	return tile{Label: "Disco", Value: v, Unit: u, Hint: "vault sin .git"}
}

func humanBytes(n int64) string {
	switch {
	case n < 1<<10:
		return fmt.Sprintf("%d B", n)
	case n < 1<<20:
		return decimal(float64(n)/(1<<10)) + " KB"
	case n < 1<<30:
		return decimal(float64(n)/(1<<20)) + " MB"
	}
	return decimal(float64(n)/(1<<30)) + " GB"
}

// usageOf arma el panel "Uso de la base" (ADR-018) desde las métricas de state.
func usageOf(ctx context.Context, u state.Usage, titles map[string]string) *usageView {
	v := &usageView{Empty: u.Month == 0 && len(u.ReadWrite) == 0}
	v.Tiles = []tile{
		{Label: "Búsquedas", Value: miles(u.Today), Unit: "hoy", Hint: "7 d: " + miles(u.Week) + " · 30 d: " + miles(u.Month)},
		{Label: "Útiles", Value: decimal(u.Useful), Unit: "%", Hint: "abren un resultado en 10 min"},
		{Label: "Sin resultados", Value: decimal(u.Empty), Unit: "%", Hint: decimal(u.AvgResults) + " resultados de media"},
		{Label: "Tiempo p50", Value: ms(u.P50), Unit: "ms", Hint: "p95 " + ms(u.P95) + " ms"},
	}
	if u.Slowest != nil {
		v.Records = append(v.Records, usageRecord{Label: "Más lenta", Query: u.Slowest.Query,
			Value: ms(u.Slowest.Duration) + " ms", Date: fecha(u.Slowest.TS), At: u.Slowest.TS})
	}
	if u.Fastest != nil {
		v.Records = append(v.Records, usageRecord{Label: "Más rápida", Query: u.Fastest.Query,
			Value: ms(u.Fastest.Duration) + " ms", Date: fecha(u.Fastest.TS), At: u.Fastest.TS})
	}
	rows := func(cs []state.Count) []rankRow {
		out := make([]rankRow, len(cs))
		for i, c := range cs {
			out[i] = rankRow{Label: c.Key, Value: miles(c.N)}
		}
		return out
	}
	topRead := make([]rankRow, len(u.TopRead))
	for i, c := range u.TopRead {
		topRead[i] = rankRow{Label: c.Key, Value: miles(c.N)}
		if t, ok := titles[c.Key]; ok {
			topRead[i].Label, topRead[i].Href = t, string(noteHref(ctx, c.Key))
		}
	}
	rw := make([]rankRow, len(u.ReadWrite))
	for i, r := range u.ReadWrite {
		rw[i] = rankRow{Label: r.Source, Value: miles(r.Reads) + " / " + miles(r.Writes)}
	}
	v.Lists = []rankList{
		{Title: "Por fuente", Empty: "Sin búsquedas.", Rows: rows(u.BySource)},
		{Title: "Lo más buscado", Empty: "Sin búsquedas.", Rows: rows(u.TopQueries)},
		{Title: "Sin resultados", Empty: "Todas encontraron algo.", Rows: rows(u.TopEmpty)},
		{Title: "Notas más leídas", Empty: "Sin lecturas.", Rows: topRead},
		{Title: "Consulta / escritura", Empty: "Sin uso.", Rows: rw},
	}
	return v
}

// ms formatea una duración en milisegundos con un decimal (12,3).
func ms(d time.Duration) string {
	return decimal(float64(d.Microseconds()) / 1000)
}

// fecha formatea una fecha corta en español (3 dic 2026).
func fecha(t time.Time) string {
	return fmt.Sprintf("%d %s %d", t.Day(), strings.ToLower(mesesCortos[t.Month()-1]), t.Year())
}
