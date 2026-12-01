package web

import (
	"strings"
	"testing"
)

func TestAccesibilidadVisual(t *testing.T) {
	_, css := get(t, newServer(t), "/static/app.css", nil)
	compact := strings.Join(strings.Fields(css), "")

	canonicalDeclaration := func(declaration string) string {
		declaration = strings.Join(strings.Fields(declaration), "")
		property, value, ok := strings.Cut(declaration, ":")
		if !ok || strings.Contains(value, "var(") {
			return declaration
		}
		for _, keyword := range []string{`CanvasText`, `HighlightText`, `ButtonText`, `GrayText`, `Highlight`, `Canvas`} {
			canonical := strings.ToLower(keyword)
			for offset := 0; offset < len(value); {
				index := strings.Index(strings.ToLower(value[offset:]), canonical)
				if index < 0 {
					break
				}
				index += offset
				value = value[:index] + canonical + value[index+len(keyword):]
				offset = index + len(canonical)
			}
		}
		return property + ":" + value
	}

	requireDeclaration := func(css, selector, declaration string) {
		t.Helper()
		selector = strings.Join(strings.Fields(selector), "")
		expected := canonicalDeclaration(declaration)
		found := false
		for {
			start := strings.Index(css, selector+"{")
			if start < 0 {
				if !found {
					t.Errorf("app.css sin selector %q", selector)
				} else {
					t.Errorf("app.css: %q sin %q", selector, declaration)
				}
				return
			}
			found = true
			rule := css[start+len(selector)+1:]
			end := strings.Index(rule, "}")
			if end < 0 {
				t.Fatalf("regla sin cierre para %q", selector)
			}
			for _, candidate := range strings.Split(rule[:end], ";") {
				if canonicalDeclaration(candidate) == expected {
					return
				}
			}
			css = rule[end+1:]
		}
	}

	themes := []struct {
		selector string
		tokens   [][2]string
	}{
		{`:root`, [][2]string{
			{`--scribe-text`, `#9c4f27`},
			{`--success-text`, `#267340`},
			{`--warning-text`, `#875a12`},
			{`--critical-text`, `#a13832`},
			{`--on-scribe`, `#111417`},
		}},
		{`:root:not([data-theme=light])`, [][2]string{
			{`--scribe-text`, `#e49a73`},
			{`--success-text`, `#72cd8d`},
			{`--warning-text`, `#e0aa54`},
			{`--critical-text`, `#ed8077`},
			{`--on-scribe`, `#111417`},
		}},
		{`:root[data-theme=dark]`, [][2]string{
			{`--scribe-text`, `#e49a73`},
			{`--success-text`, `#72cd8d`},
			{`--warning-text`, `#e0aa54`},
			{`--critical-text`, `#ed8077`},
			{`--on-scribe`, `#111417`},
		}},
	}
	for _, theme := range themes {
		for _, token := range theme.tokens {
			requireDeclaration(compact, theme.selector, token[0]+`:`+token[1])
		}
	}

	for _, rule := range [][2]string{
		{`.pill.ok`, `color:var(--success-text)`},
		{`.pill.wait`, `color:var(--warning-text)`},
		{`.kv .bad`, `color:var(--critical-text)`},
		{`.btn.danger`, `color:var(--critical-text)`},
		{`.alert`, `color:var(--critical-text)`},
		{`.activity .who.agent`, `color:var(--scribe-text)`},
		{`.avatar`, `color:var(--on-scribe)`},
		{`.switch`, `border:1px solid var(--muted)`},
	} {
		requireDeclaration(compact, rule[0], rule[1])
	}

	// hay varios bloques (el editor en línea trae los suyos): se revisan todos juntos
	const media = `@media(forced-colors:active)`
	var forced string
	for rest := compact; ; {
		start := strings.Index(rest, media)
		if start < 0 {
			break
		}
		rest = rest[start+len(media):]
		if len(rest) == 0 || rest[0] != '{' {
			t.Fatalf("app.css: %q sin bloque", media)
		}
		depth, end := 0, -1
		for i := 0; i < len(rest) && end < 0; i++ {
			switch rest[i] {
			case '{':
				depth++
			case '}':
				depth--
				if depth == 0 {
					end = i
				}
			}
		}
		if end < 0 {
			t.Fatalf("app.css: %q sin cierre", media)
		}
		forced += rest[1:end] + "}"
		rest = rest[end:]
	}
	if forced == "" {
		t.Fatalf("app.css sin %q", media)
	}
	for _, rule := range [][2]string{
		{`.switch`, `border:1px solid ButtonText`},
		{`.switch`, `background:Canvas`},
		{`.switch:after`, `background:ButtonText`},
		{`.switch[aria-checked=true]`, `background:Highlight`},
		{`.switch[aria-checked=true]:after`, `background:HighlightText`},
		{`.heat i,.heat-legend i,.dash .legend i`, `border:1px solid CanvasText`},
		{`.heat i[data-l="0"],.heat-legend i[data-l="0"]`, `border-color:GrayText`},
		{`.heat i[data-l="0"],.heat-legend i[data-l="0"]`, `background:Canvas`},
		{`.heat i[data-l="1"],.heat-legend i[data-l="1"]`, `background:Canvas`},
		{`.heat i[data-l="2"],.heat-legend i[data-l="2"]`, `background:GrayText`},
		{`.heat i[data-l="3"],.heat-legend i[data-l="3"]`, `background:CanvasText`},
		{`.heat i[data-l="4"],.heat-legend i[data-l="4"]`, `background:Highlight`},
		{`.tree a.unread:after,.tree a.writing:after`, `border:1px solid CanvasText`},
		{`.tree a.unread:after,.tree a.writing:after`, `background:CanvasText`},
		{`.tree a.writing:after`, `background:Highlight`},
		{`.aside .read-bar,.bar`, `border:1px solid CanvasText`},
		{`.aside .read-bar span,.dash .bar span`, `background:Highlight`},
		{`.aside .read-bar span,.dash .bar span`, `opacity:1`},
		{`.dash .bar span+span`, `border-left:1px solid Canvas`},
	} {
		requireDeclaration(forced, rule[0], rule[1])
	}
	if strings.Contains(compact, `forced-color-adjust:none`) {
		t.Error("app.css no debe impedir los ajustes de Forced Colors")
	}
}
