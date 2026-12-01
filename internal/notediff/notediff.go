// Package notediff resume el cambio entre dos versiones de una nota Markdown (ADR-015).
package notediff

import (
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

// MaxValue es el largo máximo (en runas) de un valor de frontmatter que se guarda en el resumen.
const MaxValue = 40

// Summary resume el cambio de una nota: líneas, secciones ## y campos del frontmatter.
type Summary struct {
	Added    int       `json:"add"`
	Removed  int       `json:"del"`
	Sections []Section `json:"sec,omitempty"`
	Fields   []Field   `json:"fm,omitempty"`
}

// Section es una sección "## título" nueva (New) o modificada.
type Section struct {
	Title string `json:"t"`
	New   bool   `json:"new,omitempty"`
}

// Field es un campo del frontmatter: Op "+" (añadido), "-" (quitado) o "~" (cambiado).
// Old y New van solo si los valores presentes caben en MaxValue runas.
type Field struct {
	Key string `json:"k"`
	Op  string `json:"op"`
	Old string `json:"old,omitempty"`
	New string `json:"new,omitempty"`
}

// Compute resume el cambio de old a new. old vacío = nota nueva.
func Compute(old, new string) Summary {
	var s Summary
	s.Added, s.Removed = lineDiff(old, new)
	oldFM, oldBody := splitFrontmatter(old)
	newFM, newBody := splitFrontmatter(new)
	s.Fields = fieldDiff(oldFM, newFM)
	s.Sections = sectionDiff(oldBody, newBody)
	return s
}

// lines parte s en líneas; una cadena vacía tiene cero líneas.
func lines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}

// shortcut: multiconjunto de líneas, no LCS (una línea movida no cuenta); pasar a un diff real si el resumen engaña.
func lineDiff(old, new string) (added, removed int) {
	count := map[string]int{}
	for _, l := range lines(old) {
		count[l]++
	}
	for _, l := range lines(new) {
		if count[l] > 0 {
			count[l]--
		} else {
			added++
		}
	}
	for _, n := range count {
		removed += n
	}
	return added, removed
}

// splitFrontmatter separa el frontmatter YAML del cuerpo. El frontmatter existe si el
// texto empieza por "---\n" y hay una línea posterior que es exactamente "---".
// Sin frontmatter, fm es "" y el cuerpo es todo el texto.
func splitFrontmatter(s string) (fm, body string) {
	if !strings.HasPrefix(s, "---\n") {
		return "", s
	}
	rest := strings.Split(s[len("---\n"):], "\n")
	for i, l := range rest {
		if l == "---" {
			return strings.Join(rest[:i], "\n"), strings.Join(rest[i+1:], "\n")
		}
	}
	return "", s
}

// fieldDiff compara los campos del frontmatter de old y new. Si cualquiera de los dos
// no decodifica como YAML, devuelve nil (no adivinamos).
func fieldDiff(oldFM, newFM string) []Field {
	oldMap, errOld := decodeFM(oldFM)
	newMap, errNew := decodeFM(newFM)
	if errOld != nil || errNew != nil {
		return nil
	}
	keys := map[string]bool{}
	for k := range oldMap {
		keys[k] = true
	}
	for k := range newMap {
		keys[k] = true
	}
	sorted := make([]string, 0, len(keys))
	for k := range keys {
		sorted = append(sorted, k)
	}
	sort.Strings(sorted)

	var out []Field
	for _, k := range sorted {
		o, inOld := oldMap[k]
		n, inNew := newMap[k]
		f := Field{Key: k}
		switch {
		case inOld && !inNew:
			f.Op = "-"
			if v := valueText(o); cabe(v) {
				f.Old = v
			}
		case !inOld && inNew:
			f.Op = "+"
			if v := valueText(n); cabe(v) {
				f.New = v
			}
		default:
			ov, nv := valueText(o), valueText(n)
			if ov == nv {
				continue
			}
			f.Op = "~"
			// Old y New van solo si todos los valores presentes caben en MaxValue.
			if cabe(ov) && cabe(nv) {
				f.Old, f.New = ov, nv
			}
		}
		out = append(out, f)
	}
	return out
}

// decodeFM decodifica el frontmatter en un mapa de nodos YAML.
func decodeFM(fm string) (map[string]yaml.Node, error) {
	m := map[string]yaml.Node{}
	if fm == "" {
		return m, nil
	}
	if err := yaml.Unmarshal([]byte(fm), &m); err != nil {
		return nil, err
	}
	return m, nil
}

// valueText da el valor de un nodo como texto: los escalares tal cual (una fecha queda
// "2026-07-30", no un time.Time), las secuencias de escalares como "[a, b]" y cualquier
// otro nodo como YAML en una línea.
func valueText(n yaml.Node) string {
	switch n.Kind {
	case yaml.ScalarNode:
		return n.Value
	case yaml.SequenceNode:
		vals := make([]string, 0, len(n.Content))
		for _, c := range n.Content {
			if c.Kind != yaml.ScalarNode {
				return marshalText(n)
			}
			vals = append(vals, c.Value)
		}
		return "[" + strings.Join(vals, ", ") + "]"
	default:
		return marshalText(n)
	}
}

// marshalText serializa un nodo a YAML en una sola línea.
func marshalText(n yaml.Node) string {
	b, err := yaml.Marshal(&n)
	if err != nil {
		return ""
	}
	return strings.ReplaceAll(strings.TrimSpace(string(b)), "\n", " ")
}

// cabe dice si un valor entra en el resumen (MaxValue runas).
func cabe(v string) bool {
	return utf8.RuneCountInString(v) <= MaxValue
}

// seccion es una sección "## título" con su contenido (líneas hasta el siguiente
// heading "## " o "# ", sin incluir el heading).
type seccion struct {
	title   string
	content string
}

// parseSections extrae las secciones del cuerpo en orden de aparición. Las claves del
// mapa distinguen títulos repetidos: la n-ésima aparición (n≥2) es título+"\x00"+n.
// Dentro de un bloque de código (``` o ~~~) nada es heading.
func parseSections(body string) ([]string, map[string]seccion) {
	var order []string
	secs := map[string]seccion{}
	seen := map[string]int{}
	var cur string
	var buf []string
	inCode := false

	close := func() {
		if cur != "" {
			s := secs[cur]
			s.content = strings.Join(buf, "\n")
			secs[cur] = s
		}
		cur = ""
		buf = nil
	}

	for _, l := range strings.Split(body, "\n") {
		if t := strings.TrimLeft(l, " "); strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") {
			inCode = !inCode
		}
		if !inCode && strings.HasPrefix(l, "## ") {
			close()
			title := strings.TrimSpace(l[3:])
			seen[title]++
			key := title
			if seen[title] >= 2 {
				key = title + "\x00" + strconv.Itoa(seen[title])
			}
			cur = key
			order = append(order, key)
			secs[key] = seccion{title: title}
			continue
		}
		if !inCode && strings.HasPrefix(l, "# ") {
			close()
			continue
		}
		if cur != "" {
			buf = append(buf, l)
		}
	}
	close()
	return order, secs
}

// sectionDiff lista, en el orden en que aparecen en new, las secciones nuevas o con
// contenido distinto. Las secciones que solo están en old no se listan.
func sectionDiff(oldBody, newBody string) []Section {
	_, oldSecs := parseSections(oldBody)
	newOrder, newSecs := parseSections(newBody)
	var out []Section
	for _, key := range newOrder {
		n := newSecs[key]
		o, ok := oldSecs[key]
		if !ok {
			out = append(out, Section{Title: n.title, New: true})
		} else if o.content != n.content {
			out = append(out, Section{Title: n.title})
		}
	}
	return out
}
