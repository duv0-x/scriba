package notediff

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestNotaNueva(t *testing.T) {
	nueva := "---\ntitle: Hola\ntags: [a, b]\n---\n# T\n\n## A\ntexto\n"
	s := Compute("", nueva)
	if want := len(lines(nueva)); s.Added != want || s.Removed != 0 {
		t.Errorf("líneas: got +%d -%d, want +%d -0", s.Added, s.Removed, want)
	}
	wantSecs := []Section{{Title: "A", New: true}}
	if !reflect.DeepEqual(s.Sections, wantSecs) {
		t.Errorf("secciones: got %+v, want %+v", s.Sections, wantSecs)
	}
	wantFields := []Field{
		{Key: "tags", Op: "+", New: "[a, b]"},
		{Key: "title", Op: "+", New: "Hola"},
	}
	if !reflect.DeepEqual(s.Fields, wantFields) {
		t.Errorf("campos: got %+v, want %+v", s.Fields, wantFields)
	}
}

func TestEdicionDeUnaLinea(t *testing.T) {
	s := Compute("a\nb\nc\n", "a\nB\nc\n")
	if s.Added != 1 || s.Removed != 1 {
		t.Errorf("got +%d -%d, want +1 -1", s.Added, s.Removed)
	}
	if s.Sections != nil || s.Fields != nil {
		t.Errorf("got secciones %+v campos %+v, want ambos nil", s.Sections, s.Fields)
	}
}

func TestFrontmatter(t *testing.T) {
	nota := func(fm string) string { return "---\n" + fm + "\n---\ncuerpo\n" }
	largo := strings.Repeat("a", MaxValue+1)
	tests := []struct {
		name string
		old  string
		new  string
		want []Field
	}{
		{
			name: "campo cambiado",
			old:  nota(`title: "Journal 2026-07-30"`),
			new:  nota(`title: "2026-07-30"`),
			want: []Field{{Key: "title", Op: "~", Old: "Journal 2026-07-30", New: "2026-07-30"}},
		},
		{
			name: "campo añadido",
			old:  nota("title: x"),
			new:  nota("title: x\ntags: [a]"),
			want: []Field{{Key: "tags", Op: "+", New: "[a]"}},
		},
		{
			name: "campo quitado",
			old:  nota("title: x\ntags: [a]"),
			new:  nota("title: x"),
			want: []Field{{Key: "tags", Op: "-", Old: "[a]"}},
		},
		{
			name: "valor largo sin Old ni New",
			old:  nota("title: " + largo),
			new:  nota("title: corto"),
			want: []Field{{Key: "title", Op: "~"}},
		},
		{
			name: "fecha como texto",
			old:  nota("title: x"),
			new:  nota("title: x\ndate: 2026-07-30"),
			want: []Field{{Key: "date", Op: "+", New: "2026-07-30"}},
		},
		{
			name: "secuencia inline",
			old:  nota("title: x"),
			new:  nota("title: x\ntags: [a, b]"),
			want: []Field{{Key: "tags", Op: "+", New: "[a, b]"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Compute(tt.old, tt.new).Fields
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestSecciones(t *testing.T) {
	old := "# T\n\n## A\nviejo\n\n## C\nigual\n"
	new := "# T\n\n## A\nnuevo\n\n## C\nigual\n\n## B\nnuevo b\n"
	want := []Section{{Title: "A"}, {Title: "B", New: true}}
	if got := Compute(old, new).Sections; !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestHeadingEnBloqueDeCodigoNoCuenta(t *testing.T) {
	new := "## A\n```\n## X\n```\ntexto\n"
	want := []Section{{Title: "A", New: true}}
	if got := Compute("", new).Sections; !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestTitulosRepetidos(t *testing.T) {
	old := "## Nota\na"
	new := "## Nota\na\n## Nota\nb"
	want := []Section{{Title: "Nota", New: true}}
	if got := Compute(old, new).Sections; !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestYAMLInvalido(t *testing.T) {
	old := "---\ntitle: [sin cerrar\n---\ncuerpo\n"
	new := "---\ntitle: Hola\n---\ncuerpo\n"
	if got := Compute(old, new).Fields; got != nil {
		t.Errorf("got %+v, want nil", got)
	}
	if got := Compute(new, old).Fields; got != nil {
		t.Errorf("got %+v, want nil", got)
	}
}

func TestJSONVacio(t *testing.T) {
	b, err := json.Marshal(Compute("", ""))
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != `{"add":0,"del":0}` {
		t.Errorf("got %s", b)
	}
}
