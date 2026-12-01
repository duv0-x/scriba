package writer

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/duv0-x/scriba/internal/gitvault"
	"github.com/duv0-x/scriba/internal/index"
	"github.com/duv0-x/scriba/internal/notediff"
	"github.com/duv0-x/scriba/internal/state"
	"github.com/duv0-x/scriba/internal/vault"
)

type fakeAct struct {
	mu      sync.Mutex
	actions []string
	rows    []state.Activity
}

func (f *fakeAct) AddActivity(a state.Activity) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.actions = append(f.actions, a.Agent+" "+a.Action+" "+a.Path)
	f.rows = append(f.rows, a)
	return nil
}

type env struct {
	w      *Writer
	root   string
	ix     *index.Index
	act    *fakeAct
	pushes atomic.Int32
}

func setup(t *testing.T, withGit bool) *env {
	t.Helper()
	root := t.TempDir()
	if withGit {
		if err := gitvault.Init(root); err != nil {
			t.Fatal(err)
		}
	}
	v, err := vault.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	ix, err := index.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ix.Close() })
	e := &env{root: root, ix: ix, act: &fakeAct{}}
	e.w = New(Config{V: v, Ix: ix, Act: e.act, Loc: time.UTC, Push: func() { e.pushes.Add(1) }})
	return e
}

func gitOut(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// setupIdle es setup(t, true) con WebIdle corto para los commits web diferidos.
func setupIdle(t *testing.T, idle time.Duration) *env {
	t.Helper()
	root := t.TempDir()
	if err := gitvault.Init(root); err != nil {
		t.Fatal(err)
	}
	v, err := vault.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	ix, err := index.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ix.Close() })
	e := &env{root: root, ix: ix, act: &fakeAct{}}
	e.w = New(Config{V: v, Ix: ix, Act: e.act, Loc: time.UTC, Push: func() { e.pushes.Add(1) }, WebIdle: idle})
	return e
}

// waitFor sondea cond cada 20 ms hasta 5 s y falla si no se cumple.
func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("la condición no se cumplió en 5 s")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func read(t *testing.T, root, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, rel))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestWriteCreaYReemplaza(t *testing.T) {
	e := setup(t, true)
	res, err := e.w.Write("claude", "", "notas/zanahoria.md", "# Zanahoria\n\nTexto sobre hortalizas", "")
	if err != nil {
		t.Fatal(err)
	}
	if !res.Created || res.Commit == "" || res.Path != "notas/zanahoria.md" {
		t.Fatalf("res=%+v", res)
	}
	if got := read(t, e.root, "notas/zanahoria.md"); got != "# Zanahoria\n\nTexto sobre hortalizas\n" {
		t.Fatalf("contenido: %q", got)
	}
	if info, _ := os.Stat(filepath.Join(e.root, "notas/zanahoria.md")); info.Mode().Perm() != 0o644 {
		t.Fatalf("permisos: %v", info.Mode())
	}
	if got := gitOut(t, e.root, "log", "-1", "--format=%an|%s"); got != "claude via Scriba|claude: crea notas/zanahoria.md" {
		t.Fatalf("log: %q", got)
	}
	hits, err := e.ix.Search("hortalizas", 10)
	if err != nil || len(hits) != 1 || hits[0].Path != "notas/zanahoria.md" {
		t.Fatalf("search: %v %v", hits, err)
	}

	res, err = e.w.Write("claude", "", "notas/zanahoria.md", "# Zanahoria\n\notro texto\n\n\n", "mensaje propio")
	if err != nil || res.Created || res.Commit == "" {
		t.Fatalf("reemplazo: %+v %v", res, err)
	}
	if got := read(t, e.root, "notas/zanahoria.md"); got != "# Zanahoria\n\notro texto\n" {
		t.Fatalf("contenido: %q", got)
	}
	if got := gitOut(t, e.root, "log", "-1", "--format=%s"); got != "mensaje propio" {
		t.Fatalf("mensaje: %q", got)
	}
	if hits, _ := e.ix.Search("hortalizas", 10); len(hits) != 0 {
		t.Fatalf("el índice conserva el texto viejo: %v", hits)
	}
	if n := e.pushes.Load(); n != 2 {
		t.Fatalf("pushes=%d", n)
	}

	// Mismo contenido: sin commit y sin push.
	res, err = e.w.Write("claude", "", "notas/zanahoria.md", "# Zanahoria\n\notro texto\n", "")
	if err != nil || res.Commit != "" {
		t.Fatalf("sin cambios: %+v %v", res, err)
	}
	if n := e.pushes.Load(); n != 2 {
		t.Fatalf("push sin commit: %d", n)
	}
	want := []string{"claude create notas/zanahoria.md", "claude write notas/zanahoria.md", "claude write notas/zanahoria.md"}
	if fmt.Sprint(e.act.actions) != fmt.Sprint(want) {
		t.Fatalf("actividad: %v", e.act.actions)
	}
}

func TestAppend(t *testing.T) {
	e := setup(t, true)
	res, err := e.w.Append("a", "", "nueva.md", "uno")
	if err != nil || !res.Created {
		t.Fatalf("%+v %v", res, err)
	}
	if _, err := e.w.Append("a", "", "nueva.md", "dos\n"); err != nil {
		t.Fatal(err)
	}
	if got := read(t, e.root, "nueva.md"); got != "uno\n\ndos\n" {
		t.Fatalf("contenido: %q", got)
	}
	if got := gitOut(t, e.root, "rev-list", "--count", "HEAD"); got != "2" {
		t.Fatalf("commits: %s", got)
	}
}

func TestLogJournal(t *testing.T) {
	e := setup(t, true)
	bogota := time.FixedZone("COT", -5*3600)
	e.w.cfg.Loc = bogota
	// 02:00 UTC del 17 = 21:00 del 16 en Bogotá.
	now := time.Date(2026, 11, 17, 2, 0, 0, 0, time.UTC)
	if _, err := e.w.LogJournal("a", "", "Primera", "cuerpo uno", now); err != nil {
		t.Fatal(err)
	}
	res, err := e.w.LogJournal("b", "", "Segunda", "cuerpo dos", now.Add(time.Minute))
	if err != nil || res.Created || res.Path != "journal/2026-11-16.md" {
		t.Fatalf("%+v %v", res, err)
	}
	want := "---\ndate: 2026-11-16\ntype: journal\n---\n\n# 2026-11-16\n\n## Primera\n\ncuerpo uno\n\n## Segunda\n\ncuerpo dos\n"
	if got := read(t, e.root, "journal/2026-11-16.md"); got != want {
		t.Fatalf("journal:\n%q\nesperado:\n%q", got, want)
	}
	if _, err := e.w.LogJournal("a", "", "con\nsalto", "x", now); err == nil {
		t.Fatal("título con salto de línea aceptado")
	}
}

func TestRutasInvalidas(t *testing.T) {
	e := setup(t, true)
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(e.root, "fuga")); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"../x.md", ".git/config.md", "a/.oculto/b.md", "_templates/t.md", "_TEMPLATES/x.md", "a/Node_Modules/b.md", "x.txt",
		`a\b.md`, "", "/abs.md", "a//b.md", "./a.md", "fuga/x.md", strings.Repeat("a", 256) + ".md"} {
		if _, err := e.w.Write("a", "", p, "x", ""); !errors.Is(err, ErrInvalidPath) {
			t.Errorf("%q: err=%v", p, err)
		}
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Fatalf("se escribió fuera del vault: %v", entries)
	}
}

func TestContenidoInvalido(t *testing.T) {
	e := setup(t, true)
	if _, err := e.w.Write("a", "", "x.md", strings.Repeat("a", MaxBytes+1), ""); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("grande: %v", err)
	}
	if _, err := e.w.Write("a", "", "x.md", "a\xffb", ""); err == nil {
		t.Fatal("UTF-8 inválido aceptado")
	}
	// Append que haría crecer la nota por encima del máximo.
	if _, err := e.w.Write("a", "", "y.md", strings.Repeat("a", MaxBytes-10), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := e.w.Append("a", "", "y.md", strings.Repeat("b", 100)); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("append grande: %v", err)
	}
	if _, err := os.Stat(filepath.Join(e.root, "x.md")); !os.IsNotExist(err) {
		t.Fatal("x.md no debería existir")
	}
}

func TestConcurrente(t *testing.T) {
	e := setup(t, true)
	var wg sync.WaitGroup
	errs := make(chan error, 20)
	for i := range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			body := strings.Repeat(fmt.Sprintf("línea %d\n", i), 200)
			if _, err := e.w.Write(fmt.Sprintf("ag%d", i), "", fmt.Sprintf("c/n%d.md", i), body, ""); err != nil {
				errs <- err
			}
			if _, err := e.w.Append("ag", "", "c/comun.md", fmt.Sprintf("parte %d", i)); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	for i := range 10 {
		if got := read(t, e.root, fmt.Sprintf("c/n%d.md", i)); got != strings.Repeat(fmt.Sprintf("línea %d\n", i), 200) {
			t.Errorf("n%d corrupta", i)
		}
	}
	if got := strings.Count(read(t, e.root, "c/comun.md"), "parte "); got != 10 {
		t.Errorf("comun.md tiene %d partes", got)
	}
	if got := gitOut(t, e.root, "status", "--porcelain"); got != "" {
		t.Errorf("quedan cambios sin commit: %q", got)
	}
}

// TestOnChangeLlevaHash comprueba que OnChange y Result traen el SHA-256 de lo que quedó en disco.
func TestOnChangeLlevaHash(t *testing.T) {
	root := t.TempDir()
	v, err := vault.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	ix, err := index.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ix.Close() })
	var gotPath, gotAgent, gotHash string
	w := New(Config{V: v, Ix: ix, Loc: time.UTC, OnChange: func(path, agent, hash string) {
		gotPath, gotAgent, gotHash = path, agent, hash
	}})
	res, err := w.Write("claude", "", "a.md", "hola", "")
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("hola\n")) // lo que queda en disco
	want := hex.EncodeToString(sum[:])
	if gotHash != want || gotPath != "a.md" || gotAgent != "claude" {
		t.Fatalf("OnChange = %q %q %q, quiero %q %q %q", gotPath, gotAgent, gotHash, "a.md", "claude", want)
	}
	if res.Hash != want {
		t.Fatalf("res.Hash = %q, quiero %q", res.Hash, want)
	}
}

func TestSinGit(t *testing.T) {
	e := setup(t, false)
	res, err := e.w.Write("a", "", "x.md", "hola mundo", "")
	if err != nil || res.Commit != "" || !res.Created {
		t.Fatalf("%+v %v", res, err)
	}
	if n := e.pushes.Load(); n != 0 {
		t.Fatalf("push sin git: %d", n)
	}
	if hits, _ := e.ix.Search("mundo", 10); len(hits) != 1 {
		t.Fatalf("no indexada: %v", hits)
	}
	if _, err := os.Stat(filepath.Join(e.root, ".git")); !os.IsNotExist(err) {
		t.Fatal("no debería inicializar git")
	}
}

type failAct struct{}

func (failAct) AddActivity(state.Activity) error { return errors.New("db caída") }

func TestActividadFallidaNoEsError(t *testing.T) {
	e := setup(t, true)
	e.w.cfg.Act = failAct{}
	res, err := e.w.Write("a", "", "x.md", "hola", "")
	if err != nil || res.Commit == "" {
		t.Fatalf("%+v %v", res, err)
	}
	// Índice cerrado: Upsert falla, pero la nota ya está escrita y commiteada.
	e.ix.Close()
	if res, err := e.w.Write("a", "", "y.md", "chao", ""); err != nil || res.Commit == "" {
		t.Fatalf("con índice caído: %+v %v", res, err)
	}
}

// TestPusherConcurrente comprueba que el writer y el Pusher comparten el lock de git:
// sin él, add/commit y pull --rebase chocan en .git/index.lock.
func TestPusherConcurrente(t *testing.T) {
	tmp := t.TempDir()
	bare := filepath.Join(tmp, "remote.git")
	gitOut(t, tmp, "-c", "init.defaultBranch=main", "init", "--bare", "-q", bare)
	root := filepath.Join(tmp, "vault")
	if err := gitvault.Clone(t.Context(), bare, root, gitvault.Cred{}); err != nil {
		t.Fatal(err)
	}
	v, err := vault.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	ix, err := index.Open(filepath.Join(tmp, "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer ix.Close()

	var gitMu sync.Mutex
	var mu sync.Mutex
	var pushErrs []error
	p := gitvault.NewPusher(root, func() (gitvault.Cred, bool) { return gitvault.Cred{}, true }, 50*time.Millisecond,
		func(_ string, err error) {
			if err != nil {
				mu.Lock()
				pushErrs = append(pushErrs, err)
				mu.Unlock()
			}
		})
	p.Lock = &gitMu
	defer p.Close()
	w := New(Config{V: v, Ix: ix, GitMu: &gitMu, Push: p.Trigger})

	var wg sync.WaitGroup
	errs := make(chan error, 20)
	for i := range 20 {
		wg.Go(func() {
			if _, err := w.Write("ag", "", fmt.Sprintf("n%d.md", i), fmt.Sprintf("nota %d", i), ""); err != nil {
				errs <- err
			}
			time.Sleep(time.Duration(i%5) * 20 * time.Millisecond)
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	p.Trigger()
	deadline := time.Now().Add(15 * time.Second)
	for {
		out, _ := exec.Command("git", "--git-dir="+bare, "rev-list", "--count", "--all").CombinedOutput()
		if strings.TrimSpace(string(out)) == "20" {
			break
		}
		if time.Now().After(deadline) {
			mu.Lock()
			t.Fatalf("el bare no tiene los 20 commits: %s; push: %v", out, pushErrs)
		}
		time.Sleep(50 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, err := range pushErrs {
		t.Errorf("push: %v", err)
	}
}

func TestWriteIfUnchanged(t *testing.T) {
	e := setup(t, true)
	w, root := e.w, e.root
	if _, err := w.Write("claude", "", "notas/a.md", "uno", ""); err != nil {
		t.Fatal(err)
	}
	cur, _ := os.ReadFile(filepath.Join(root, "notas/a.md"))
	sum := sha256.Sum256(cur)
	base := hex.EncodeToString(sum[:])
	// Un agente escribe después de que el editor leyó la nota: el guardado del editor debe fallar.
	if _, err := w.Write("claude", "", "notas/a.md", "dos", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := w.WriteIfUnchanged("web", "notas/a.md", "editado", "", base); !errors.Is(err, ErrConflict) {
		t.Fatalf("esperaba ErrConflict, fue %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(root, "notas/a.md")); !strings.Contains(string(got), "dos") {
		t.Fatalf("se pisó el cambio del agente: %q", got)
	}
	cur, _ = os.ReadFile(filepath.Join(root, "notas/a.md"))
	sum = sha256.Sum256(cur)
	if _, err := w.WriteIfUnchanged("web", "notas/a.md", "editado", "", hex.EncodeToString(sum[:])); err != nil {
		t.Fatalf("con el hash vigente debía escribir: %v", err)
	}
}

// TestAutosaveAgrupa: dos guardados web seguidos de la misma ruta se commitean
// como uno solo tras WebIdle, con autor y mensaje web.
func TestAutosaveAgrupa(t *testing.T) {
	e := setupIdle(t, 300*time.Millisecond)
	base, err := e.w.Write("claude", "", "a.md", "base", "")
	if err != nil {
		t.Fatal(err)
	}
	res1, err := e.w.Autosave("a.md", "web uno", base.Hash)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.w.Autosave("a.md", "web dos", res1.Hash); err != nil {
		t.Fatal(err)
	}
	if got := gitOut(t, e.root, "rev-list", "--count", "HEAD"); got != "1" {
		t.Fatalf("commits antes de WebIdle: %s", got)
	}
	if got := read(t, e.root, "a.md"); got != "web dos\n" {
		t.Fatalf("contenido: %q", got)
	}
	waitFor(t, func() bool { return gitOut(t, e.root, "rev-list", "--count", "HEAD") == "2" })
	if got := gitOut(t, e.root, "log", "-1", "--format=%an|%s"); got != "web via Scriba|web: actualiza a.md" {
		t.Fatalf("log: %q", got)
	}
	if got := gitOut(t, e.root, "status", "--porcelain"); got != "" {
		t.Fatalf("status: %q", got)
	}
	if n := e.pushes.Load(); n != 2 { // el Write de la base y el commit diferido
		t.Fatalf("pushes=%d", n)
	}
}

func TestAutosaveConflicto(t *testing.T) {
	e := setupIdle(t, time.Hour)
	if _, err := e.w.Write("claude", "", "a.md", "base", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := e.w.Autosave("a.md", "web", "hash-que-no-es"); !errors.Is(err, ErrConflict) {
		t.Fatalf("esperaba ErrConflict, fue %v", err)
	}
}

// TestAgenteTrasAutosaveMismaRuta: una escritura de agente sobre una ruta con commit
// web pendiente hace antes ese commit, y la historia queda web → agente.
func TestAgenteTrasAutosaveMismaRuta(t *testing.T) {
	e := setupIdle(t, time.Hour)
	base, err := e.w.Write("claude", "", "a.md", "base", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.w.Autosave("a.md", "web", base.Hash); err != nil {
		t.Fatal(err)
	}
	if _, err := e.w.Write("claude", "", "a.md", "agente", ""); err != nil {
		t.Fatal(err)
	}
	if got := gitOut(t, e.root, "log", "-2", "--format=%s"); got != "claude: actualiza a.md\nweb: actualiza a.md" {
		t.Fatalf("log: %q", got)
	}
	if got := gitOut(t, e.root, "show", "HEAD~1:a.md"); got != "web" {
		t.Fatalf("HEAD~1:a.md: %q", got)
	}
}

// TestAgenteNoSeLlevaOtraRuta: el commit de un agente solo toca su ruta; el cambio
// web pendiente de otra ruta sigue sin commit hasta Flush.
func TestAgenteNoSeLlevaOtraRuta(t *testing.T) {
	e := setupIdle(t, time.Hour)
	ra, err := e.w.Write("claude", "", "a.md", "a", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.w.Write("claude", "", "b.md", "b", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := e.w.Autosave("a.md", "web", ra.Hash); err != nil {
		t.Fatal(err)
	}
	if _, err := e.w.Write("claude", "", "b.md", "b2", ""); err != nil {
		t.Fatal(err)
	}
	if got := gitOut(t, e.root, "show", "--name-only", "--format=", "HEAD"); got != "b.md" {
		t.Fatalf("archivos de HEAD: %q", got)
	}
	if got := gitOut(t, e.root, "status", "--porcelain"); !strings.Contains(got, "a.md") {
		t.Fatalf("status sin a.md: %q", got)
	}
	if err := e.w.Flush("a.md"); err != nil {
		t.Fatal(err)
	}
	if got := gitOut(t, e.root, "status", "--porcelain"); got != "" {
		t.Fatalf("status tras Flush: %q", got)
	}
	if got := gitOut(t, e.root, "log", "-1", "--format=%s"); got != "web: actualiza a.md" {
		t.Fatalf("log: %q", got)
	}
}

// TestCloseHaceLosPendientes: Close commitea lo diferido; después Autosave es inmediato.
func TestCloseHaceLosPendientes(t *testing.T) {
	e := setupIdle(t, time.Hour)
	ra, err := e.w.Write("claude", "", "a.md", "a", "")
	if err != nil {
		t.Fatal(err)
	}
	rb, err := e.w.Write("claude", "", "b.md", "b", "")
	if err != nil {
		t.Fatal(err)
	}
	ra, err = e.w.Autosave("a.md", "web a", ra.Hash)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.w.Autosave("b.md", "web b", rb.Hash); err != nil {
		t.Fatal(err)
	}
	if err := e.w.Close(); err != nil {
		t.Fatal(err)
	}
	if got := gitOut(t, e.root, "status", "--porcelain"); got != "" {
		t.Fatalf("status: %q", got)
	}
	if got := gitOut(t, e.root, "log", "-2", "--format=%s"); got != "web: actualiza b.md\nweb: actualiza a.md" {
		t.Fatalf("log: %q", got)
	}
	// Tras Close, Autosave commitea al momento.
	res, err := e.w.Autosave("a.md", "otra", ra.Hash)
	if err != nil || res.Commit == "" {
		t.Fatalf("Autosave tras Close: %+v %v", res, err)
	}
	if err := e.w.Close(); err != nil {
		t.Fatalf("Close idempotente: %v", err)
	}
}

// TestSweep: al abrir la KB se commitean como web las rutas que quedaron sin commit.
func TestSweep(t *testing.T) {
	e := setup(t, true)
	if _, err := e.w.Write("claude", "", "a.md", "a", ""); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.root, "a.md"), []byte("modificado\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.root, "b.md"), []byte("nueva\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := e.w.Sweep(); err != nil {
		t.Fatal(err)
	}
	if got := gitOut(t, e.root, "status", "--porcelain"); got != "" {
		t.Fatalf("status: %q", got)
	}
	if got := gitOut(t, e.root, "log", "-1", "--format=%an|%s"); got != "web via Scriba|web: actualiza 2 rutas pendientes" {
		t.Fatalf("log: %q", got)
	}
	// Sin cambios: nil y sin commit nuevo.
	if err := e.w.Sweep(); err != nil {
		t.Fatal(err)
	}
	if got := gitOut(t, e.root, "rev-list", "--count", "HEAD"); got != "2" {
		t.Fatalf("commits: %s", got)
	}
}

// TestAutosaveActividadUnaVez: los guardados diferidos no registran actividad por
// guardado; se registra una sola vez al hacer el commit (Flush).
func TestAutosaveActividadUnaVez(t *testing.T) {
	e := setupIdle(t, time.Hour)
	base, err := e.w.Write("claude", "", "a.md", "base", "")
	if err != nil {
		t.Fatal(err)
	}
	webWrites := func() int {
		n := 0
		for _, a := range e.act.actions {
			if a == "web write a.md" {
				n++
			}
		}
		return n
	}
	res1, err := e.w.Autosave("a.md", "uno", base.Hash)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.w.Autosave("a.md", "dos", res1.Hash); err != nil {
		t.Fatal(err)
	}
	if n := webWrites(); n != 0 {
		t.Fatalf("actividad de guardados diferidos: %d", n)
	}
	if err := e.w.Flush("a.md"); err != nil {
		t.Fatal(err)
	}
	if n := webWrites(); n != 1 {
		t.Fatalf("actividad tras Flush: %d", n)
	}
}

// TestFlushPendingHeld: con el lock del repo ya tomado (como hace el Pusher antes del
// pull), hace todos los commits web pendientes sin tocar closed.
func TestFlushPendingHeld(t *testing.T) {
	e := setupIdle(t, time.Hour)
	ra, err := e.w.Write("claude", "", "a.md", "a", "")
	if err != nil {
		t.Fatal(err)
	}
	rb, err := e.w.Write("claude", "", "b.md", "b", "")
	if err != nil {
		t.Fatal(err)
	}
	resa, err := e.w.Autosave("a.md", "web a", ra.Hash)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.w.Autosave("b.md", "web b", rb.Hash); err != nil {
		t.Fatal(err)
	}
	e.w.mu.Lock()
	err = e.w.FlushPendingHeld()
	e.w.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if got := gitOut(t, e.root, "status", "--porcelain"); got != "" {
		t.Fatalf("status: %q", got)
	}
	if got := gitOut(t, e.root, "rev-list", "--count", "HEAD"); got != "4" {
		t.Fatalf("commits: %s", got)
	}
	// No toca closed: Autosave sigue difiriendo.
	if res, err := e.w.Autosave("a.md", "otra", resa.Hash); err != nil || res.Commit != "" {
		t.Fatalf("Autosave tras FlushPendingHeld: %+v %v", res, err)
	}
}

// decodeSummary decodifica el resumen JSON de una fila de actividad.
func decodeSummary(t *testing.T, row state.Activity) notediff.Summary {
	t.Helper()
	var s notediff.Summary
	if err := json.Unmarshal([]byte(row.Summary), &s); err != nil {
		t.Fatalf("resumen no decodifica: %q: %v", row.Summary, err)
	}
	return s
}

// TestActividadConResumen: cada escritura registra acción, cliente, mensaje (solo el
// explícito) y el resumen +N −M del cambio.
func TestActividadConResumen(t *testing.T) {
	e := setup(t, true)
	if _, err := e.w.Write("claude", "test-client", "notas/x.md", "uno\ndos\ntres", ""); err != nil {
		t.Fatal(err)
	}
	row := e.act.rows[0]
	if row.Action != "create" || row.Client != "test-client" || row.Message != "" || row.Agent != "claude" || row.Path != "notas/x.md" {
		t.Fatalf("fila create: %+v", row)
	}
	if s := decodeSummary(t, row); s.Added != 3 || s.Removed != 0 {
		t.Fatalf("resumen create: %+v", s)
	}

	if _, err := e.w.Write("claude", "test-client", "notas/x.md", "uno\nDOS\ntres", "m"); err != nil {
		t.Fatal(err)
	}
	row = e.act.rows[1]
	if row.Action != "write" || row.Message != "m" || row.Client != "test-client" {
		t.Fatalf("fila write: %+v", row)
	}
	if s := decodeSummary(t, row); s.Added != 1 || s.Removed != 1 {
		t.Fatalf("resumen write: %+v", s)
	}

	// Sin mensaje explícito, la fila no lleva el automático del commit.
	if _, err := e.w.Write("claude", "test-client", "notas/x.md", "uno\nDOS\ntres\ncuatro", ""); err != nil {
		t.Fatal(err)
	}
	if got := e.act.rows[2].Message; got != "" {
		t.Fatalf("mensaje automático en la actividad: %q", got)
	}
}

// TestActividadAppend: el resumen de un append lista la sección ## añadida.
func TestActividadAppend(t *testing.T) {
	e := setup(t, true)
	if _, err := e.w.Write("claude", "", "notas/x.md", "# Nota\n\nbase", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := e.w.Append("claude", "", "notas/x.md", "## Nueva\n\ncontenido"); err != nil {
		t.Fatal(err)
	}
	row := e.act.rows[1]
	if row.Action != "append" {
		t.Fatalf("fila: %+v", row)
	}
	s := decodeSummary(t, row)
	if len(s.Sections) != 1 || s.Sections[0] != (notediff.Section{Title: "Nueva", New: true}) {
		t.Fatalf("secciones: %+v", s.Sections)
	}
}

// TestActividadJournal: el resumen de un journal lista la sección nueva; en un día que
// ya existe no lista la cabecera "# fecha" ni las secciones previas.
func TestActividadJournal(t *testing.T) {
	e := setup(t, true)
	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	if _, err := e.w.LogJournal("claude", "", "Título", "cuerpo", now); err != nil {
		t.Fatal(err)
	}
	row := e.act.rows[0]
	if row.Action != "journal" {
		t.Fatalf("fila: %+v", row)
	}
	s := decodeSummary(t, row)
	if len(s.Sections) != 1 || s.Sections[0] != (notediff.Section{Title: "Título", New: true}) {
		t.Fatalf("secciones: %+v", s.Sections)
	}
	// La cabecera que genera el writer no cuenta como cambio: solo "## Título", la línea en blanco y el cuerpo.
	if s.Fields != nil || s.Added != 4 || s.Removed != 0 {
		t.Fatalf("resumen de la primera entrada: %+v", s)
	}

	if _, err := e.w.LogJournal("claude", "", "Otra", "más", now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	s = decodeSummary(t, e.act.rows[1])
	if len(s.Sections) != 1 || s.Sections[0] != (notediff.Section{Title: "Otra", New: true}) {
		t.Fatalf("secciones de la segunda entrada: %+v", s.Sections)
	}
}

// TestActividadAutosaveAgrupado: dos autosaves y un flush dejan una sola fila web cuyo
// resumen compara el contenido anterior al primer autosave con el final.
func TestActividadAutosaveAgrupado(t *testing.T) {
	e := setupIdle(t, time.Hour)
	base, err := e.w.Write("claude", "", "a.md", "línea base", "")
	if err != nil {
		t.Fatal(err)
	}
	res1, err := e.w.Autosave("a.md", "línea base\nweb uno", base.Hash)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.w.Autosave("a.md", "línea base\nweb uno\nweb dos", res1.Hash); err != nil {
		t.Fatal(err)
	}
	if err := e.w.Flush("a.md"); err != nil {
		t.Fatal(err)
	}
	var webs []state.Activity
	for _, a := range e.act.rows {
		if a.Agent == WebAgent {
			webs = append(webs, a)
		}
	}
	if len(webs) != 1 || webs[0].Action != "write" || webs[0].Path != "a.md" {
		t.Fatalf("filas web: %+v", webs)
	}
	if s := decodeSummary(t, webs[0]); s.Added != 2 || s.Removed != 0 {
		t.Fatalf("resumen web: %+v", s)
	}
}

// TestDelete: borra a.md enlazada desde b.md; queda fuera de disco e índice, con
// commit del agente y los backlinks rotos como resultado.
func TestDelete(t *testing.T) {
	e := setup(t, true)
	if _, err := e.w.Write("claude", "", "a.md", "# A\n\ncontenido único de a", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := e.w.Write("claude", "", "b.md", "# B\n\nenlaza [[a]]", ""); err != nil {
		t.Fatal(err)
	}
	res, bl, err := e.w.Delete("claude", "claude-code", "a.md", "")
	if err != nil {
		t.Fatal(err)
	}
	if res.Path != "a.md" || res.Commit == "" {
		t.Fatalf("res=%+v", res)
	}
	if _, err := os.Stat(filepath.Join(e.root, "a.md")); !os.IsNotExist(err) {
		t.Fatalf("a.md sigue en disco: %v", err)
	}
	if got := gitOut(t, e.root, "log", "-1", "--format=%an|%s"); got != "claude via Scriba|claude: borra a.md" {
		t.Fatalf("log: %q", got)
	}
	if n := e.pushes.Load(); n != 3 { // los dos Write y el Delete
		t.Fatalf("pushes=%d", n)
	}
	if len(bl) != 1 || bl[0].Path != "b.md" {
		t.Fatalf("backlinks: %+v", bl)
	}
	refs, err := e.ix.Refs()
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range refs {
		if r.Path == "a.md" {
			t.Fatal("el índice conserva a.md")
		}
	}
}

// TestDeleteMensajeExplicito: el mensaje propio se usa en el commit tal cual.
func TestDeleteMensajeExplicito(t *testing.T) {
	e := setup(t, true)
	if _, err := e.w.Write("claude", "", "a.md", "a", ""); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.w.Delete("claude", "", "a.md", "mensaje propio"); err != nil {
		t.Fatal(err)
	}
	if got := gitOut(t, e.root, "log", "-1", "--format=%s"); got != "mensaje propio" {
		t.Fatalf("mensaje: %q", got)
	}
}

// TestDeleteInexistente: borrar una nota que no existe devuelve fs.ErrNotExist.
func TestDeleteInexistente(t *testing.T) {
	e := setup(t, true)
	if _, _, err := e.w.Delete("a", "", "no.md", ""); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("err=%v", err)
	}
}

// TestDeleteRutasInvalidas: el README de la raíz (con cualquier capitalización),
// las rutas prohibidas de siempre y los directorios no se borran.
func TestDeleteRutasInvalidas(t *testing.T) {
	e := setup(t, true)
	if err := os.Mkdir(filepath.Join(e.root, "dir.md"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"README.md", "readme.md", "_templates/x.md", "../x.md", "dir.md"} {
		if _, _, err := e.w.Delete("a", "", p, ""); !errors.Is(err, ErrInvalidPath) {
			t.Errorf("%q: err=%v", p, err)
		}
	}
	if _, err := os.Stat(filepath.Join(e.root, "dir.md")); err != nil {
		t.Fatalf("dir.md borrado: %v", err)
	}
}

// TestDeleteActividadYOnDelete: el borrado registra su fila de actividad con resumen
// (todo el contenido como eliminado) y dispara OnDelete con path y agent.
func TestDeleteActividadYOnDelete(t *testing.T) {
	e := setup(t, true)
	var gotPath, gotAgent string
	e.w.cfg.OnDelete = func(path, agent string) { gotPath, gotAgent = path, agent }
	if _, err := e.w.Write("claude", "", "a.md", "uno\ndos", ""); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.w.Delete("claude", "claude-code", "a.md", "motivo"); err != nil {
		t.Fatal(err)
	}
	if gotPath != "a.md" || gotAgent != "claude" {
		t.Fatalf("OnDelete = %q %q", gotPath, gotAgent)
	}
	row := e.act.rows[len(e.act.rows)-1]
	if row.Action != "delete" || row.Agent != "claude" || row.Client != "claude-code" || row.Path != "a.md" || row.Message != "motivo" {
		t.Fatalf("fila: %+v", row)
	}
	if row.Summary == "" {
		t.Fatal("resumen vacío")
	}
	if s := decodeSummary(t, row); s.Added != 0 || s.Removed != 2 {
		t.Fatalf("resumen delete: %+v", s)
	}
}

// TestDeleteSinGit: sin repo git el borrado funciona y no hay commit ni push.
func TestDeleteSinGit(t *testing.T) {
	e := setup(t, false)
	if _, err := e.w.Write("a", "", "x.md", "hola mundo", ""); err != nil {
		t.Fatal(err)
	}
	res, _, err := e.w.Delete("a", "", "x.md", "")
	if err != nil || res.Commit != "" {
		t.Fatalf("%+v %v", res, err)
	}
	if _, err := os.Stat(filepath.Join(e.root, "x.md")); !os.IsNotExist(err) {
		t.Fatalf("x.md sigue en disco: %v", err)
	}
	if n := e.pushes.Load(); n != 0 {
		t.Fatalf("push sin git: %d", n)
	}
}

// TestDeleteCommitFallidoRegistraActividad: si el commit falla tras borrar el archivo,
// Delete devuelve el error pero la nota ya está fuera y su fila de actividad ya quedó
// (el aviso de OnDelete ya la marcó: el Publisher descartaría una fila posterior).
func TestDeleteCommitFallidoRegistraActividad(t *testing.T) {
	e := setup(t, true)
	if _, err := e.w.Write("claude", "", "a.md", "contenido", ""); err != nil {
		t.Fatal(err)
	}
	lock := filepath.Join(e.root, ".git", "index.lock")
	if err := os.WriteFile(lock, []byte{}, 0o644); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(lock)
	if _, _, err := e.w.Delete("claude", "", "a.md", ""); err == nil {
		t.Fatal("Delete con index.lock debía fallar")
	}
	if _, err := os.Stat(filepath.Join(e.root, "a.md")); !os.IsNotExist(err) {
		t.Fatalf("a.md sigue en disco: %v", err)
	}
	row := e.act.rows[len(e.act.rows)-1]
	if row.Action != "delete" || row.Path != "a.md" || row.Agent != "claude" {
		t.Fatalf("fila: %+v", row)
	}
}
