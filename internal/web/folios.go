package web

import (
	"cmp"
	"context"
	"net/http"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/duv0-x/scriba/internal/gitvault"
	"github.com/duv0-x/scriba/internal/index"
)

const (
	foliosMax     = 30  // notas por lista (ADR-018)
	foliosCommits = 300 // commits que mira "editados"
)

// folioItem es una nota de una lista de filtros rápidos (ADR-018).
type folioItem struct {
	treeNode
	Folder, When string
}

// folios sirve el fragmento de una lista plana de notas: ?f=recientes|nuevos|editados.
func (s *kbServer) folios(w http.ResponseWriter, r *http.Request) {
	f := r.URL.Query().Get("f")
	if f != "recientes" && f != "nuevos" && f != "editados" {
		http.Error(w, "filtro desconocido", http.StatusBadRequest)
		return
	}
	refs, err := s.Ix.Refs()
	if err != nil {
		serverError(w, err)
		return
	}
	now := time.Now()
	var items []folioItem
	var empty string
	switch f {
	case "recientes":
		items, empty = s.foliosRecientes(r, refs, now), "No hay notas con fecha."
	case "editados":
		empty = "No hay notas con commits."
		items, err = s.foliosEditados(r, refs, now)
	case "nuevos":
		empty = "No hay notas sin leer."
		items, err = s.foliosNuevos(r, refs, now)
	}
	if err != nil {
		serverError(w, err)
		return
	}
	page(w, r, http.StatusOK, foliosList(items, empty))
}

// newFolio arma el item común: etiqueta con fecha y carpeta ("" en la raíz).
func newFolio(ref index.NoteRef) folioItem {
	return folioItem{
		treeNode: treeNode{Label: datedLabel(ref.Path, ref.Title), Path: ref.Path},
		Folder:   dirOf(ref.Path),
	}
}

// folioDate es la fecha de una nota: la del frontmatter o la del nombre del archivo.
func folioDate(ref index.NoteRef) (time.Time, bool) {
	if t, ok := noteDay(ref.Date); ok {
		return t, true
	}
	return noteDay(dateRe.FindString(path.Base(ref.Path)))
}

// whenDay describe un día: "hoy", la fecha si es un día futuro, o "ayer"/"hace N d".
func whenDay(t, now time.Time) string {
	switch {
	case day(t).Equal(day(now)):
		return "hoy"
	case day(t).After(day(now)):
		return t.Format(time.DateOnly)
	}
	return hace(t, now)
}

// markFolios marca Unread/Writing en los items pasando sus treeNode por markTree.
func (s *kbServer) markFolios(r *http.Request, items []folioItem) {
	nodes := make([]treeNode, len(items))
	for i, it := range items {
		nodes[i] = it.treeNode
	}
	s.markTree(r, nodes)
	for i := range items {
		items[i].treeNode = nodes[i]
	}
}

// foliosRecientes: notas con fecha, la más nueva primero (a igual fecha, path desc).
func (s *kbServer) foliosRecientes(r *http.Request, refs []index.NoteRef, now time.Time) []folioItem {
	type dated struct {
		it folioItem
		t  time.Time
	}
	var ds []dated
	for _, ref := range refs {
		if t, ok := folioDate(ref); ok {
			ds = append(ds, dated{newFolio(ref), t})
		}
	}
	slices.SortFunc(ds, func(a, b dated) int {
		return cmp.Or(b.t.Compare(a.t), strings.Compare(b.it.Path, a.it.Path))
	})
	items := make([]folioItem, 0, min(len(ds), foliosMax))
	for _, d := range ds[:min(len(ds), foliosMax)] {
		d.it.When = whenDay(d.t, now)
		items = append(items, d.it)
	}
	s.markFolios(r, items)
	return items
}

// shortcut: caché global por root+HEAD como gitCache; si un Server necesita la suya, moverla al struct.
var foliosGitCache struct {
	sync.Mutex
	root, head string
	edits      map[string]time.Time
}

// lastEdits devuelve, por archivo, la fecha del commit más reciente que lo tocó
// (de los foliosCommits más nuevos; Log los da más nuevo primero).
func lastEdits(ctx context.Context, root string) (map[string]time.Time, error) {
	head, _ := gitvault.Head(root) // sin repo o sin commits: "" (Log devuelve vacío)
	foliosGitCache.Lock()
	defer foliosGitCache.Unlock()
	if foliosGitCache.root == root && foliosGitCache.head == head {
		return foliosGitCache.edits, nil
	}
	commits, err := gitvault.Log(ctx, root, time.Time{}, foliosCommits)
	if err != nil {
		return nil, err
	}
	edits := map[string]time.Time{}
	for _, c := range commits {
		for _, f := range c.Files {
			if _, ok := edits[f]; !ok {
				edits[f] = c.At
			}
		}
	}
	foliosGitCache.root, foliosGitCache.head, foliosGitCache.edits = root, head, edits
	return edits, nil
}

// foliosEditados: notas con commit, por el último commit que las tocó (más nuevo primero).
func (s *kbServer) foliosEditados(r *http.Request, refs []index.NoteRef, now time.Time) ([]folioItem, error) {
	edits, err := lastEdits(r.Context(), s.V.Root)
	if err != nil {
		return nil, err
	}
	type edited struct {
		it folioItem
		t  time.Time
	}
	var es []edited
	for _, ref := range refs {
		if t, ok := edits[ref.Path]; ok {
			es = append(es, edited{newFolio(ref), t})
		}
	}
	slices.SortFunc(es, func(a, b edited) int {
		return cmp.Or(b.t.Compare(a.t), strings.Compare(a.it.Path, b.it.Path))
	})
	items := make([]folioItem, 0, min(len(es), foliosMax))
	for _, e := range es[:min(len(es), foliosMax)] {
		e.it.When = hace(e.t, now)
		items = append(items, e.it)
	}
	s.markFolios(r, items)
	return items, nil
}

// foliosNuevos: las notas sin leer del usuario; primero las que tienen commit
// (más nuevo primero), luego por fecha de la nota y por path.
func (s *kbServer) foliosNuevos(r *http.Request, refs []index.NoteRef, now time.Time) ([]folioItem, error) {
	nodes := make([]treeNode, 0, len(refs))
	byPath := make(map[string]index.NoteRef, len(refs))
	for _, ref := range refs {
		nodes = append(nodes, treeNode{Label: datedLabel(ref.Path, ref.Title), Path: ref.Path})
		byPath[ref.Path] = ref
	}
	s.markTree(r, nodes)
	edits, err := lastEdits(r.Context(), s.V.Root)
	if err != nil {
		return nil, err
	}
	type nuevo struct {
		it     folioItem
		commit time.Time // cero si la nota no tiene commit
		fecha  time.Time // fecha de la nota (cero si no tiene)
	}
	var ns []nuevo
	for _, n := range nodes {
		if !n.Unread {
			continue
		}
		nn := nuevo{it: folioItem{treeNode: n, Folder: dirOf(n.Path)}}
		if t, ok := edits[n.Path]; ok {
			nn.commit = t
			nn.it.When = hace(t, now)
		} else if t, ok := folioDate(byPath[n.Path]); ok {
			nn.fecha = t
			nn.it.When = whenDay(t, now)
		}
		ns = append(ns, nn)
	}
	slices.SortFunc(ns, func(a, b nuevo) int {
		if ac, bc := !a.commit.IsZero(), !b.commit.IsZero(); ac != bc {
			if ac {
				return -1
			}
			return 1
		}
		return cmp.Or(b.commit.Compare(a.commit), b.fecha.Compare(a.fecha), strings.Compare(a.it.Path, b.it.Path))
	})
	items := make([]folioItem, 0, min(len(ns), foliosMax))
	for _, n := range ns[:min(len(ns), foliosMax)] {
		items = append(items, n.it)
	}
	return items, nil
}

// folioMeta es la línea secundaria: "carpeta · cuándo", con lo que haya.
func folioMeta(it folioItem) string {
	switch {
	case it.Folder != "" && it.When != "":
		return it.Folder + " · " + it.When
	case it.When != "":
		return it.When
	default:
		return it.Folder
	}
}
