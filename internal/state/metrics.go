package state

import (
	"database/sql"
	"errors"
	"math"
	"sort"
	"strings"
	"time"
)

// Search es una búsqueda registrada (ADR-018).
type Search struct {
	TS       time.Time     `json:"ts"`
	Source   string        `json:"source"` // "mcp:<agente>" o "web"
	Query    string        `json:"query"`
	Results  int           `json:"results"`
	Duration time.Duration `json:"duration_ns"`
	Paths    []string      `json:"paths"`  // rutas de los resultados, en orden; se guardan unidas por "\n"
	Opened   string        `json:"opened"` // ruta abierta después; "" = ninguna
}

// Count es una clave con su conteo (consulta, fuente o ruta).
type Count struct {
	Key string `json:"key"`
	N   int    `json:"n"`
}

// ReadWrite es la proporción de consulta frente a escritura de una fuente.
type ReadWrite struct {
	Source string `json:"source"`
	Reads  int    `json:"reads"`
	Writes int    `json:"writes"`
}

// Usage son las métricas agregadas del panel "Uso de la base".
type Usage struct {
	Today      int           `json:"today"`
	Week       int           `json:"week"`
	Month      int           `json:"month"`
	BySource   []Count       `json:"by_source"`
	Useful     float64       `json:"useful_pct"`
	Empty      float64       `json:"empty_pct"`
	AvgResults float64       `json:"avg_results"`
	P50        time.Duration `json:"p50_ns"`
	P95        time.Duration `json:"p95_ns"`
	Slowest    *Search       `json:"slowest"`
	Fastest    *Search       `json:"fastest"`
	TopQueries []Count       `json:"top_queries"`
	TopEmpty   []Count       `json:"top_empty"`
	TopRead    []Count       `json:"top_read"`
	ReadWrite  []ReadWrite   `json:"read_write"`
}

// Daily es un conteo diario agregado tras la retención.
type Daily struct {
	Day    string `json:"day"` // AAAA-MM-DD (UTC)
	Source string `json:"source"`
	Metric string `json:"metric"` // nombre de la tool, "search", "search_empty" o "search_useful"
	N      int    `json:"n"`
}

// WriteTools son las tools que escriben; el resto de usos cuenta como consulta.
var WriteTools = []string{"kb_write", "kb_append", "kb_log_journal", "kb_delete"}

func isWriteTool(tool string) bool {
	for _, t := range WriteTools {
		if t == tool {
			return true
		}
	}
	return false
}

// splitPaths deshace el join con "\n"; vacío devuelve []string{} (no nil).
func splitPaths(p string) []string {
	if p == "" {
		return []string{}
	}
	return strings.Split(p, "\n")
}

func scanSearch(row *sql.Row) (*Search, error) {
	var q Search
	var ts, dur int64
	var paths string
	err := row.Scan(&ts, &q.Source, &q.Query, &q.Results, &dur, &paths, &q.Opened)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	q.TS = time.Unix(0, ts)
	q.Duration = time.Duration(dur) * time.Microsecond
	q.Paths = splitPaths(paths)
	return &q, nil
}

func scanSearches(rows *sql.Rows) ([]Search, error) {
	out := []Search{}
	for rows.Next() {
		var q Search
		var ts, dur int64
		var paths string
		if err := rows.Scan(&ts, &q.Source, &q.Query, &q.Results, &dur, &paths, &q.Opened); err != nil {
			return nil, err
		}
		q.TS = time.Unix(0, ts)
		q.Duration = time.Duration(dur) * time.Microsecond
		q.Paths = splitPaths(paths)
		out = append(out, q)
	}
	return out, rows.Err()
}

// LogSearch registra una búsqueda. Con burst > 0 fusiona ráfagas: si la búsqueda más
// reciente del mismo kb y source no se abrió y está dentro de la ventana, la actualiza.
func (s *Store) LogSearch(kb string, q Search, burst time.Duration) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if burst > 0 {
		var id int64
		err := tx.QueryRow(`SELECT id FROM searches WHERE kb = ? AND source = ? AND opened = '' AND ts >= ?
			ORDER BY ts DESC, id DESC LIMIT 1`, kb, q.Source, q.TS.Add(-burst).UnixNano()).Scan(&id)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err == nil {
			if _, err := tx.Exec(`UPDATE searches SET ts = ?, query = ?, results = ?, duration_us = ?, paths = ? WHERE id = ?`,
				q.TS.UnixNano(), q.Query, q.Results, q.Duration.Microseconds(), strings.Join(q.Paths, "\n"), id); err != nil {
				return err
			}
			return tx.Commit()
		}
	}
	if _, err := tx.Exec(`INSERT INTO searches(kb, ts, source, query, results, duration_us, paths) VALUES(?, ?, ?, ?, ?, ?, ?)`,
		kb, q.TS.UnixNano(), q.Source, q.Query, q.Results, q.Duration.Microseconds(), strings.Join(q.Paths, "\n")); err != nil {
		return err
	}
	return tx.Commit()
}

// LogUse registra el uso de una tool. Si path != "" y tool es kb_read o web_open,
// marca como abierta la búsqueda más reciente (mismo kb y source, sin abrir, dentro
// de la ventana useful) que devolvió esa ruta.
func (s *Store) LogUse(kb, source, tool, path string, ts time.Time, useful time.Duration) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec("INSERT INTO uses(kb, ts, source, tool, path) VALUES(?, ?, ?, ?, ?)",
		kb, ts.UnixNano(), source, tool, path); err != nil {
		return err
	}
	if path != "" && (tool == "kb_read" || tool == "web_open") {
		if _, err := tx.Exec(`UPDATE searches SET opened = ? WHERE id = (
			SELECT id FROM searches WHERE kb = ? AND source = ? AND opened = '' AND ts >= ? AND ts <= ?
			AND instr(char(10) || paths || char(10), char(10) || ? || char(10)) > 0
			ORDER BY ts DESC, id DESC LIMIT 1)`,
			path, kb, source, ts.Add(-useful).UnixNano(), ts.UnixNano(), path); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Usage agrega las métricas del panel "Uso de la base" de una KB. today es la
// medianoche local de hoy. Ventanas: hoy, hoy-6 días y hoy-29 días (el resto).
func (s *Store) Usage(kb string, today time.Time) (Usage, error) {
	u := Usage{BySource: []Count{}, TopQueries: []Count{}, TopEmpty: []Count{}, TopRead: []Count{}, ReadWrite: []ReadWrite{}}
	month := today.AddDate(0, 0, -29).UnixNano()
	week := today.AddDate(0, 0, -6).UnixNano()

	count := func(since int64) (int, error) {
		var n int
		err := s.db.QueryRow("SELECT count(*) FROM searches WHERE kb = ? AND ts >= ?", kb, since).Scan(&n)
		return n, err
	}
	var err error
	if u.Today, err = count(today.UnixNano()); err != nil {
		return u, err
	}
	if u.Week, err = count(week); err != nil {
		return u, err
	}
	if u.Month, err = count(month); err != nil {
		return u, err
	}

	var useful, empty int
	var avg float64
	if err := s.db.QueryRow(`SELECT COALESCE(SUM(opened <> ''), 0), COALESCE(SUM(results = 0), 0), COALESCE(AVG(results), 0)
		FROM searches WHERE kb = ? AND ts >= ?`, kb, month).Scan(&useful, &empty, &avg); err != nil {
		return u, err
	}
	if u.Month > 0 {
		m := float64(u.Month)
		u.Useful = 100 * float64(useful) / m
		u.Empty = 100 * float64(empty) / m
		u.AvgResults = avg
	}

	// Percentil nearest-rank sobre duration_us del mes, sin traer todas las filas.
	perc := func(p float64) (time.Duration, error) {
		if u.Month == 0 {
			return 0, nil
		}
		rank := max(int(math.Ceil(p*float64(u.Month))), 1)
		var us int64
		err := s.db.QueryRow(`SELECT duration_us FROM searches WHERE kb = ? AND ts >= ?
			ORDER BY duration_us LIMIT 1 OFFSET ?`, kb, month, rank-1).Scan(&us)
		if errors.Is(err, sql.ErrNoRows) {
			return 0, nil
		}
		if err != nil {
			return 0, err
		}
		return time.Duration(us) * time.Microsecond, nil
	}
	if u.P50, err = perc(0.50); err != nil {
		return u, err
	}
	if u.P95, err = perc(0.95); err != nil {
		return u, err
	}

	// Slowest y Fastest usan todo el detalle guardado de la KB, sin ventana.
	if u.Slowest, err = scanSearch(s.db.QueryRow(`SELECT ts, source, query, results, duration_us, paths, opened
		FROM searches WHERE kb = ? ORDER BY duration_us DESC, ts DESC LIMIT 1`, kb)); err != nil {
		return u, err
	}
	if u.Fastest, err = scanSearch(s.db.QueryRow(`SELECT ts, source, query, results, duration_us, paths, opened
		FROM searches WHERE kb = ? AND results > 0 ORDER BY duration_us, ts DESC LIMIT 1`, kb)); err != nil {
		return u, err
	}

	top := func(extra string) ([]Count, error) {
		rows, err := s.db.Query(`SELECT lower(trim(query)), count(*) FROM searches WHERE kb = ? AND ts >= ? `+extra+`
			GROUP BY lower(trim(query)) ORDER BY count(*) DESC, max(ts) DESC LIMIT 10`, kb, month)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		out := []Count{}
		for rows.Next() {
			var c Count
			if err := rows.Scan(&c.Key, &c.N); err != nil {
				return nil, err
			}
			out = append(out, c)
		}
		return out, rows.Err()
	}
	if u.TopQueries, err = top(""); err != nil {
		return u, err
	}
	if u.TopEmpty, err = top("AND results = 0"); err != nil {
		return u, err
	}

	rows, err := s.db.Query(`SELECT source, count(*) FROM searches WHERE kb = ? AND ts >= ?
		GROUP BY source ORDER BY count(*) DESC, source`, kb, month)
	if err != nil {
		return u, err
	}
	for rows.Next() {
		var c Count
		if err := rows.Scan(&c.Key, &c.N); err != nil {
			rows.Close()
			return u, err
		}
		u.BySource = append(u.BySource, c)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return u, err
	}
	rows.Close()

	rows, err = s.db.Query(`SELECT path, count(*) FROM uses WHERE kb = ? AND ts >= ?
		AND tool IN ('kb_read', 'web_open') AND path <> ''
		GROUP BY path ORDER BY count(*) DESC, path LIMIT 10`, kb, month)
	if err != nil {
		return u, err
	}
	for rows.Next() {
		var c Count
		if err := rows.Scan(&c.Key, &c.N); err != nil {
			rows.Close()
			return u, err
		}
		u.TopRead = append(u.TopRead, c)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return u, err
	}
	rows.Close()

	// ReadWrite por source: usos (WriteTools → Writes, el resto → Reads) más
	// búsquedas (cada una suma 1 a Reads de su source).
	type rw struct{ reads, writes int }
	m := map[string]*rw{}
	get := func(src string) *rw {
		if m[src] == nil {
			m[src] = &rw{}
		}
		return m[src]
	}
	rows, err = s.db.Query("SELECT source, tool, count(*) FROM uses WHERE kb = ? AND ts >= ? GROUP BY source, tool", kb, month)
	if err != nil {
		return u, err
	}
	for rows.Next() {
		var src, tool string
		var n int
		if err := rows.Scan(&src, &tool, &n); err != nil {
			rows.Close()
			return u, err
		}
		if isWriteTool(tool) {
			get(src).writes += n
		} else {
			get(src).reads += n
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return u, err
	}
	rows.Close()
	rows, err = s.db.Query("SELECT source, count(*) FROM searches WHERE kb = ? AND ts >= ? GROUP BY source", kb, month)
	if err != nil {
		return u, err
	}
	for rows.Next() {
		var src string
		var n int
		if err := rows.Scan(&src, &n); err != nil {
			rows.Close()
			return u, err
		}
		get(src).reads += n
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return u, err
	}
	rows.Close()
	for src, v := range m {
		u.ReadWrite = append(u.ReadWrite, ReadWrite{Source: src, Reads: v.reads, Writes: v.writes})
	}
	sort.Slice(u.ReadWrite, func(i, j int) bool {
		a, b := u.ReadWrite[i], u.ReadWrite[j]
		if a.Reads+a.Writes != b.Reads+b.Writes {
			return a.Reads+a.Writes > b.Reads+b.Writes
		}
		return a.Source < b.Source
	})
	return u, nil
}

// Searches devuelve las búsquedas de una KB desde since (incluida), la más reciente
// primero, hasta limit.
func (s *Store) Searches(kb string, since time.Time, limit int) ([]Search, error) {
	rows, err := s.db.Query(`SELECT ts, source, query, results, duration_us, paths, opened
		FROM searches WHERE kb = ? AND ts >= ? ORDER BY ts DESC, id DESC LIMIT ?`, kb, since.UnixNano(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanSearches(rows)
}

// MetricsDaily devuelve los conteos diarios agregados de una KB (tras la retención).
func (s *Store) MetricsDaily(kb string) ([]Daily, error) {
	rows, err := s.db.Query("SELECT day, source, metric, n FROM metrics_daily WHERE kb = ? ORDER BY day, source, metric", kb)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Daily{}
	for rows.Next() {
		var d Daily
		if err := rows.Scan(&d.Day, &d.Source, &d.Metric, &d.N); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// PurgeMetrics agrega en metrics_daily las filas anteriores a before (de uses con
// metric = tool; de searches con metric search, search_empty y search_useful) y las
// borra del detalle, todo en una transacción.
func (s *Store) PurgeMetrics(before time.Time) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	b := before.UnixNano()
	const day = "strftime('%Y-%m-%d', ts / 1000000000, 'unixepoch')"
	const upsert = " ON CONFLICT(kb, day, source, metric) DO UPDATE SET n = n + excluded.n"
	aggs := []string{
		`INSERT INTO metrics_daily(kb, day, source, metric, n)
			SELECT kb, ` + day + `, source, tool, count(*) FROM uses WHERE ts < ?
			GROUP BY kb, ` + day + `, source, tool` + upsert,
		`INSERT INTO metrics_daily(kb, day, source, metric, n)
			SELECT kb, ` + day + `, source, 'search', count(*) FROM searches WHERE ts < ?
			GROUP BY kb, ` + day + `, source` + upsert,
		`INSERT INTO metrics_daily(kb, day, source, metric, n)
			SELECT kb, ` + day + `, source, 'search_empty', count(*) FROM searches WHERE ts < ? AND results = 0
			GROUP BY kb, ` + day + `, source` + upsert,
		`INSERT INTO metrics_daily(kb, day, source, metric, n)
			SELECT kb, ` + day + `, source, 'search_useful', count(*) FROM searches WHERE ts < ? AND opened <> ''
			GROUP BY kb, ` + day + `, source` + upsert,
	}
	for _, q := range aggs {
		if _, err := tx.Exec(q, b); err != nil {
			return err
		}
	}
	if _, err := tx.Exec("DELETE FROM uses WHERE ts < ?", b); err != nil {
		return err
	}
	if _, err := tx.Exec("DELETE FROM searches WHERE ts < ?", b); err != nil {
		return err
	}
	return tx.Commit()
}
