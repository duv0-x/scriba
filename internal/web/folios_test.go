package web

import (
	"fmt"
	"net/http"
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
)

type foliosEnv struct {
	srv  *Server
	h    http.Handler
	root string
}

func newFoliosServer(t *testing.T, withState, withGit bool) *foliosEnv {
	t.Helper()
	e := &foliosEnv{root: t.TempDir()}
	if withGit {
		if err := gitvault.Init(e.root); err != nil {
			t.Fatal(err)
		}
	}
	return e
}

func (e *foliosEnv) write(t *testing.T, p, s string) {
	t.Helper()
	abs := filepath.Join(e.root, p)
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(abs, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (e *foliosEnv) commit(t *testing.T, msg string, paths ...string) {
	t.Helper()
	if _, _, err := gitvault.CommitPaths(e.root, "test", msg, paths...); err != nil {
		t.Fatal(err)
	}
}

// open abre vault, índice y handler sobre los archivos ya escritos en root.
func (e *foliosEnv) open(t *testing.T, withState bool) {
	t.Helper()
	v, err := vault.Open(e.root)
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
	e.srv = &Server{KBs: oneKB(&kbs.KB{V: v, Ix: ix})}
	if withState {
		st, err := state.Open(filepath.Join(t.TempDir(), "state.db"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = st.Close() })
		e.srv.State = st
	}
	e.h = e.srv.Handler()
}

func (e *foliosEnv) rebuild(t *testing.T) {
	t.Helper()
	kb := e.srv.KBs.Default()
	if err := kb.Ix.Rebuild(kb.V); err != nil {
		t.Fatal(err)
	}
}

func TestFoliosRecientes(t *testing.T) {
	e := newFoliosServer(t, false, false)
	e.write(t, "notes/uno.md", "---\ndate: 2026-11-10\n---\n# Uno\n")
	e.write(t, "notes/dos.md", "---\ndate: 2026-11-12\n---\n# Dos\n")
	e.write(t, "plans/2026-11-02-x.md", "# X\n")
	e.write(t, "notes/sinfecha.md", "# Sin fecha\n")
	e.open(t, false)

	res, body := get(t, e.h, "/k/principal/folios?f=recientes", nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", res.StatusCode)
	}
	iDos := strings.Index(body, `data-path="notes/dos.md"`)
	iUno := strings.Index(body, `data-path="notes/uno.md"`)
	iX := strings.Index(body, `data-path="plans/2026-11-02-x.md"`)
	if iDos < 0 || iUno < 0 || iX < 0 {
		t.Fatalf("faltan notas en la lista\n%s", body)
	}
	if !(iDos < iUno && iUno < iX) {
		t.Errorf("orden: dos(%d) < uno(%d) < x(%d)", iDos, iUno, iX)
	}
	if strings.Contains(body, "sinfecha.md") {
		t.Error("una nota sin fecha no debe salir en recientes")
	}
	if !strings.Contains(body, `class="meta"`) || !strings.Contains(body, "plans · ") {
		t.Error("falta la meta con la carpeta")
	}
}

func TestFoliosEditados(t *testing.T) {
	e := newFoliosServer(t, false, true)
	e.write(t, "a.md", "# A\n")
	e.commit(t, "crea a", "a.md")
	time.Sleep(1100 * time.Millisecond) // los commits se ordenan por fecha con resolución de 1 s
	e.write(t, "b.md", "# B\n")
	e.write(t, "c.md", "# C\n")
	e.commit(t, "crea b", "b.md")
	e.open(t, false)

	_, body := get(t, e.h, "/k/principal/folios?f=editados", nil)
	iB := strings.Index(body, `data-path="b.md"`)
	iA := strings.Index(body, `data-path="a.md"`)
	if iB < 0 || iA < 0 || iB >= iA {
		t.Errorf("orden: b(%d) antes que a(%d)\n%s", iB, iA, body)
	}
	if strings.Contains(body, `data-path="c.md"`) {
		t.Error("una nota sin commit no debe salir en editados")
	}

	sin := newFoliosServer(t, false, false)
	sin.write(t, "a.md", "# A\n")
	sin.open(t, false)
	_, body = get(t, sin.h, "/k/principal/folios?f=editados", nil)
	if !strings.Contains(body, "No hay notas con commits.") {
		t.Errorf("sin repo git quiero el mensaje de vacío\n%s", body)
	}
}

func TestFoliosNuevos(t *testing.T) {
	e := newFoliosServer(t, false, false)
	e.write(t, "notes/a.md", "# A\n\nPrimer párrafo.\n")
	e.write(t, "notes/b.md", "# B\n\nOtra nota.\n")
	e.open(t, true)

	// Primera vista: fija el baseline y registra la lectura de a.md.
	get(t, e.h, "/k/principal/n/notes/a.md", nil)
	abs := filepath.Join(e.root, "notes/a.md")
	if err := os.WriteFile(abs, []byte("# A\n\nPrimer párrafo.\n\nBloque nuevo.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	e.rebuild(t)

	res, body := get(t, e.h, "/k/principal/folios?f=nuevos", nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", res.StatusCode)
	}
	if !strings.Contains(body, `data-path="notes/a.md"`) || !strings.Contains(body, `class="unread"`) {
		t.Errorf("a.md (leída y modificada) debe salir sin leer\n%s", body)
	}
	if strings.Contains(body, `data-path="notes/b.md"`) {
		t.Error("b.md (anterior al baseline) no debe salir en nuevos")
	}
}

func TestFoliosLimite(t *testing.T) {
	e := newFoliosServer(t, false, false)
	for i := range 35 {
		e.write(t, fmt.Sprintf("notes/n%02d.md", i), "---\ndate: 2026-11-15\n---\n# N\n")
	}
	e.open(t, false)

	_, body := get(t, e.h, "/k/principal/folios?f=recientes", nil)
	if n := strings.Count(body, "<li>"); n != foliosMax {
		t.Fatalf("<li> = %d, quiero %d", n, foliosMax)
	}
}

func TestFoliosFiltroDesconocido(t *testing.T) {
	e := newFoliosServer(t, false, false)
	e.write(t, "a.md", "# A\n")
	e.open(t, false)

	res, _ := get(t, e.h, "/k/principal/folios?f=x", nil)
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d", res.StatusCode)
	}
}

func TestWhenDay(t *testing.T) {
	now := time.Date(2026, 12, 1, 15, 0, 0, 0, time.Local)
	cases := []struct {
		name string
		t    time.Time
		want string
	}{
		{"hoy", time.Date(2026, 12, 1, 9, 0, 0, 0, time.Local), "hoy"},
		{"ayer", now.AddDate(0, 0, -1), "ayer"},
		{"futuro", now.AddDate(0, 0, 3), "2026-12-04"},
		{"hace 3 días", now.AddDate(0, 0, -3), "hace 3 d"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := whenDay(c.t, now); got != c.want {
				t.Errorf("whenDay = %q, quiero %q", got, c.want)
			}
		})
	}
}
