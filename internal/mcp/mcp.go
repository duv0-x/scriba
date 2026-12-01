// Package mcp expone las KBs a los agentes de IA como servidor MCP (streamable HTTP)
// detrás de un token Bearer por agente (ADR-004). Cada token opera solo sobre su KB (ADR-013).
package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/auth"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/duv0-x/scriba/internal/kbs"
	"github.com/duv0-x/scriba/internal/oauth"
	"github.com/duv0-x/scriba/internal/state"
	"github.com/duv0-x/scriba/internal/vault"
	"github.com/duv0-x/scriba/internal/writer"
)

// Recorder registra el uso de la KB (ADR-018); *metrics.Recorder la cumple.
type Recorder interface {
	Search(kb string, q state.Search, burst bool)
	Use(kb, source, tool, path string)
}

// Config son las dependencias del servidor MCP.
type Config struct {
	// KBs resuelve la KB de cada token; una KB que no existe (p. ej. borrada) responde 401.
	KBs interface {
		Get(slug string) (*kbs.KB, bool)
	}
	Agents interface {
		Verify(token string) (name, kb string, ok bool)
	}
	PublicURL string           // base para kb_open y las URLs devueltas
	Now       func() time.Time // nil = time.Now
	Version   string
	Metrics   Recorder // nil = sin métricas
}

const instructions = `Scriba es una base de conocimiento en Markdown (frontmatter YAML) versionada en git, escrita por agentes de IA y leída por personas en un lector web.
Las notas se organizan por tipo en carpetas (journal/, tickets/, plans/, decisions/, runbooks/…) y se enlazan con [[wikilinks]].
Antes de escribir, busca con kb_search (y lee con kb_read) para no duplicar ni contradecir notas existentes.
Cada escritura queda como un commit a tu nombre; para el registro del día usa kb_log_journal.`

type authKey struct{}

// authed es lo que el handler resolvió del token.
type authed struct {
	name string
	kb   *kbs.KB
}

// Claves de TokenInfo.Extra: la base de las URLs de la petición y la KB del token.
const (
	baseKey = "base"
	kbKey   = "kb"
)

// baseURL es la base de las URLs devueltas: PublicURL o, si falta, la deducida de la petición.
func (cfg Config) baseURL(r *http.Request) string { return oauth.BaseURL(cfg.PublicURL, r) }

// Handler devuelve el endpoint MCP: sin un Bearer válido responde 401 sin llegar al SDK.
func Handler(cfg Config) http.Handler {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	cfg.PublicURL = strings.TrimRight(cfg.PublicURL, "/")
	srv := newServer(cfg)
	h := sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return srv },
		// Detrás del túnel de Cloudflare el Host no es localhost; el Bearer ya protege del DNS rebinding.
		// Las sesiones inactivas se cierran para no acumularlas en memoria.
		&sdk.StreamableHTTPOptions{DisableLocalhostProtection: true, SessionTimeout: 30 * time.Minute})
	// El middleware del SDK mete el agente en TokenInfo.UserID: llega a cada tool en
	// req.Extra.TokenInfo y además ata cada sesión MCP al agente que la abrió.
	withInfo := auth.RequireBearerToken(func(ctx context.Context, _ string, r *http.Request) (*auth.TokenInfo, error) {
		a, _ := ctx.Value(authKey{}).(authed)
		// La base y la KB viajan en TokenInfo porque es lo único por petición que llega a las tools
		// (su ctx es el de la sesión, no el de la petición HTTP).
		return &auth.TokenInfo{UserID: a.name, Extra: map[string]any{baseKey: cfg.baseURL(r), kbKey: a.kb}}, nil
	}, &auth.RequireBearerTokenOptions{AllowMissingExpiration: true})(h)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scheme, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
		var a authed
		ok := false
		presented := strings.EqualFold(scheme, "Bearer") && token != ""
		if presented {
			var slug string
			if a.name, slug, ok = cfg.Agents.Verify(strings.TrimSpace(token)); ok {
				a.kb, ok = cfg.KBs.Get(slug)
			}
		}
		if !ok {
			// RFC 9728: el 401 dice dónde descubrir el authorization server (ADR-010).
			challenge := fmt.Sprintf("Bearer resource_metadata=%q", oauth.ResourceMetadataURL(cfg.baseURL(r)))
			if presented {
				challenge += `, error="invalid_token"`
			}
			w.Header().Set("WWW-Authenticate", challenge)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			w.Write([]byte(`{"error":"token inválido"}`))
			return
		}
		withInfo.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), authKey{}, a)))
	})
}

// agentOf saca el nombre del agente de la petición MCP.
func agentOf(req *sdk.CallToolRequest) (string, error) {
	if req.Extra == nil || req.Extra.TokenInfo == nil || req.Extra.TokenInfo.UserID == "" {
		return "", errors.New("petición sin agente autenticado")
	}
	return req.Extra.TokenInfo.UserID, nil
}

// clientOf devuelve el nombre del cliente MCP (clientInfo del initialize), o "".
func clientOf(req *sdk.CallToolRequest) string {
	if req.Session == nil {
		return ""
	}
	p := req.Session.InitializeParams()
	if p == nil || p.ClientInfo == nil {
		return ""
	}
	return p.ClientInfo.Name
}

// kbOf saca la KB que el handler resolvió para el token de la petición.
func kbOf(req *sdk.CallToolRequest) (*kbs.KB, error) {
	if req.Extra != nil && req.Extra.TokenInfo != nil {
		if k, ok := req.Extra.TokenInfo.Extra[kbKey].(*kbs.KB); ok && k != nil {
			return k, nil
		}
	}
	return nil, errors.New("petición sin KB resuelta")
}

// Entradas y salidas de las tools (el SDK infiere el jsonschema; sin omitempty = obligatorio).
type (
	searchIn struct {
		Query string `json:"query" jsonschema:"texto a buscar; varios términos se combinan con AND y cada uno cuenta como prefijo"`
		Limit int    `json:"limit,omitempty" jsonschema:"máximo de resultados (1 a 50, por defecto 10)"`
	}
	searchHit struct {
		Path    string `json:"path"`
		Title   string `json:"title"`
		Snippet string `json:"snippet"`
	}
	searchOut struct {
		Hits []searchHit `json:"hits"`
	}
	pathIn struct {
		Path string `json:"path" jsonschema:"ruta de la nota relativa a la raíz del vault, con '/' y terminada en .md (p. ej. decisions/personal/adr-001.md)"`
	}
	readOut struct {
		Path      string   `json:"path"`
		Title     string   `json:"title"`
		Type      string   `json:"type"`
		Date      string   `json:"date"`
		Tags      []string `json:"tags"`
		Content   string   `json:"content"`
		Backlinks []string `json:"backlinks"`
	}
	listIn struct {
		Folder string `json:"folder,omitempty" jsonschema:"carpeta relativa a la raíz (p. ej. decisions o tickets/personal); vacía = todo el vault"`
	}
	listNote struct {
		Path  string `json:"path"`
		Title string `json:"title"`
		Type  string `json:"type"`
		Date  string `json:"date"`
	}
	listOut struct {
		Notes     []listNote `json:"notes"`
		Truncated bool       `json:"truncated"`
	}
	ref struct {
		Path  string `json:"path"`
		Title string `json:"title"`
	}
	backlinksOut struct {
		Backlinks []ref `json:"backlinks"`
	}
	writeIn struct {
		Path    string `json:"path" jsonschema:"ruta de la nota relativa a la raíz, terminada en .md; sin segmentos ocultos ni _templates"`
		Content string `json:"content" jsonschema:"contenido completo de la nota en Markdown, con su frontmatter YAML; máximo 1 MB"`
		Message string `json:"message,omitempty" jsonschema:"mensaje del commit (opcional)"`
	}
	appendIn struct {
		Path    string `json:"path" jsonschema:"ruta de la nota relativa a la raíz, terminada en .md; se crea si no existe"`
		Content string `json:"content" jsonschema:"Markdown que se añade al final, separado por una línea en blanco"`
	}
	journalIn struct {
		Title string `json:"title" jsonschema:"título de la sección (una línea); queda como '## título'"`
		Body  string `json:"body" jsonschema:"cuerpo de la sección en Markdown"`
	}
	deleteIn struct {
		Path    string `json:"path" jsonschema:"ruta de la nota relativa a la raíz, terminada en .md; no se pueden borrar README.md, _templates ni carpetas"`
		Message string `json:"message,omitempty" jsonschema:"mensaje del commit (opcional)"`
	}
	deleteOut struct {
		Path            string `json:"path"`
		Commit          string `json:"commit"`
		BrokenBacklinks []ref  `json:"broken_backlinks"`
	}
	writeOut struct {
		Path    string `json:"path"`
		URL     string `json:"url"`
		Commit  string `json:"commit"`
		Created bool   `json:"created"`
	}
	openOut struct {
		URL string `json:"url"`
	}
)

const maxList = 500

func newServer(cfg Config) *sdk.Server {
	s := sdk.NewServer(&sdk.Implementation{Name: "scriba", Version: cfg.Version},
		&sdk.ServerOptions{Instructions: instructions})

	// Registra el uso de cada tool (excepto kb_search, que va como búsqueda).
	if cfg.Metrics != nil {
		s.AddReceivingMiddleware(func(next sdk.MethodHandler) sdk.MethodHandler {
			return func(ctx context.Context, method string, req sdk.Request) (sdk.Result, error) {
				if method != "tools/call" {
					return next(ctx, method, req)
				}
				result, err := next(ctx, method, req)
				res, okRes := result.(*sdk.CallToolResult)
				if err != nil || !okRes || res.IsError {
					return result, err
				}
				ctr, okReq := req.(*sdk.CallToolRequest)
				if !okReq {
					return result, err
				}
				name := ctr.Params.Name
				if name == "kb_search" {
					return result, err
				}
				agent, errA := agentOf(ctr)
				k, errK := kbOf(ctr)
				if errA != nil || errK != nil {
					return result, err
				}
				var p string
				if name == "kb_read" {
					var args struct {
						Path string `json:"path"`
					}
					if json.Unmarshal(ctr.Params.Arguments, &args) == nil && args.Path != "" {
						p = path.Clean(args.Path)
					}
				}
				cfg.Metrics.Use(k.Slug, "mcp:"+agent, name, p)
				return result, err
			}
		})
	}

	searchSchema, err := jsonschema.For[searchIn](nil)
	if err != nil {
		panic(err)
	}
	lim := searchSchema.Properties["limit"]
	lim.Minimum, lim.Maximum, lim.Default = new(1.0), new(50.0), json.RawMessage("10")
	sdk.AddTool(s, &sdk.Tool{Name: "kb_search", InputSchema: searchSchema,
		Description: "Búsqueda de texto completo en la base de conocimiento. Devuelve las notas más relevantes con su ruta, título y un fragmento. Úsala antes de escribir para no duplicar notas."},
		func(_ context.Context, req *sdk.CallToolRequest, in searchIn) (*sdk.CallToolResult, searchOut, error) {
			k, err := kbOf(req)
			if err != nil {
				return nil, searchOut{}, err
			}
			if in.Limit == 0 {
				in.Limit = 10
			}
			start := time.Now()
			hits, err := k.Ix.Search(in.Query, in.Limit)
			d := time.Since(start)
			if err != nil {
				return nil, searchOut{}, err
			}
			out := searchOut{Hits: make([]searchHit, len(hits))}
			paths := make([]string, len(hits))
			for i, h := range hits {
				out.Hits[i] = searchHit{h.Path, h.Title, plain(h.Snippet)}
				paths[i] = h.Path
			}
			if cfg.Metrics != nil {
				if agent, err := agentOf(req); err == nil {
					cfg.Metrics.Search(k.Slug, state.Search{TS: start, Source: "mcp:" + agent,
						Query: in.Query, Results: len(hits), Duration: d, Paths: paths}, false)
				}
			}
			return nil, out, nil
		})

	sdk.AddTool(s, &sdk.Tool{Name: "kb_read",
		Description: "Lee una nota completa (frontmatter incluido) con sus metadatos (título, tipo, fecha, tags) y las rutas de las notas que la enlazan. También lee las plantillas de solo lectura: _templates/ticket.md, adr.md, runbook.md y postmortem.md."},
		func(_ context.Context, req *sdk.CallToolRequest, in pathIn) (*sdk.CallToolResult, readOut, error) {
			k, err := kbOf(req)
			if err != nil {
				return nil, readOut{}, err
			}
			if name, ok := strings.CutPrefix(in.Path, "_templates/"); ok {
				c, err := k.V.Template(name)
				if err != nil {
					return nil, readOut{}, humanErr(in.Path, err)
				}
				return nil, readOut{Path: in.Path, Content: c, Tags: []string{}, Backlinks: []string{}}, nil
			}
			abs, err := noteAbs(k.V, in.Path)
			if err != nil {
				return nil, readOut{}, err
			}
			data, err := os.ReadFile(abs)
			if err != nil {
				return nil, readOut{}, humanErr(in.Path, err)
			}
			n, err := k.V.Read(in.Path)
			if err != nil {
				return nil, readOut{}, humanErr(in.Path, err)
			}
			bl, err := k.Ix.Backlinks(n.Path)
			if err != nil {
				return nil, readOut{}, err
			}
			out := readOut{Path: n.Path, Title: n.Title, Type: n.Type, Date: n.Date, Tags: n.Tags,
				Content: string(data), Backlinks: make([]string, len(bl))}
			if out.Tags == nil {
				out.Tags = []string{}
			}
			for i, b := range bl {
				out.Backlinks[i] = b.Path
			}
			return nil, out, nil
		})

	sdk.AddTool(s, &sdk.Tool{Name: "kb_list",
		Description: "Lista las notas (ruta, título, tipo, fecha) de una carpeta y sus subcarpetas, ordenadas por ruta; sin carpeta lista todo el vault. Máximo 500."},
		func(_ context.Context, req *sdk.CallToolRequest, in listIn) (*sdk.CallToolResult, listOut, error) {
			k, err := kbOf(req)
			if err != nil {
				return nil, listOut{}, err
			}
			refs, err := k.Ix.Refs()
			if err != nil {
				return nil, listOut{}, err
			}
			prefix := strings.Trim(in.Folder, "/")
			if prefix != "" {
				prefix += "/"
			}
			out := listOut{Notes: []listNote{}}
			for _, r := range refs {
				if !strings.HasPrefix(r.Path, prefix) {
					continue
				}
				if len(out.Notes) == maxList {
					out.Truncated = true
					break
				}
				out.Notes = append(out.Notes, listNote{r.Path, r.Title, r.Type, r.Date})
			}
			return nil, out, nil
		})

	sdk.AddTool(s, &sdk.Tool{Name: "kb_backlinks",
		Description: "Devuelve las notas (ruta y título) que enlazan con [[wikilink]] a la nota indicada."},
		func(_ context.Context, req *sdk.CallToolRequest, in pathIn) (*sdk.CallToolResult, backlinksOut, error) {
			k, err := kbOf(req)
			if err != nil {
				return nil, backlinksOut{}, err
			}
			bl, err := k.Ix.Backlinks(in.Path)
			if err != nil {
				return nil, backlinksOut{}, err
			}
			out := backlinksOut{Backlinks: make([]ref, len(bl))}
			for i, b := range bl {
				out.Backlinks[i] = ref{b.Path, b.Title}
			}
			return nil, out, nil
		})

	sdk.AddTool(s, &sdk.Tool{Name: "kb_write",
		Description: "Crea o reemplaza por completo una nota con el contenido dado (incluye el frontmatter YAML) y hace un commit a tu nombre. Devuelve la URL de la nota. Para añadir sin reescribir usa kb_append."},
		func(_ context.Context, req *sdk.CallToolRequest, in writeIn) (*sdk.CallToolResult, writeOut, error) {
			agent, err := agentOf(req)
			if err != nil {
				return nil, writeOut{}, err
			}
			k, err := kbOf(req)
			if err != nil {
				return nil, writeOut{}, err
			}
			res, err := k.W.Write(agent, clientOf(req), in.Path, in.Content, in.Message)
			return writeResult(req, k.Slug, in.Path, res, err)
		})

	sdk.AddTool(s, &sdk.Tool{Name: "kb_append",
		Description: "Añade Markdown al final de una nota (separado por una línea en blanco), creándola si no existe, y hace un commit a tu nombre."},
		func(_ context.Context, req *sdk.CallToolRequest, in appendIn) (*sdk.CallToolResult, writeOut, error) {
			agent, err := agentOf(req)
			if err != nil {
				return nil, writeOut{}, err
			}
			k, err := kbOf(req)
			if err != nil {
				return nil, writeOut{}, err
			}
			res, err := k.W.Append(agent, clientOf(req), in.Path, in.Content)
			return writeResult(req, k.Slug, in.Path, res, err)
		})

	sdk.AddTool(s, &sdk.Tool{Name: "kb_log_journal",
		Description: "Registra una entrada en el journal del día (journal/AAAA-MM-DD.md): añade una sección '## título' con el cuerpo, creando la nota del día si no existe."},
		func(_ context.Context, req *sdk.CallToolRequest, in journalIn) (*sdk.CallToolResult, writeOut, error) {
			agent, err := agentOf(req)
			if err != nil {
				return nil, writeOut{}, err
			}
			k, err := kbOf(req)
			if err != nil {
				return nil, writeOut{}, err
			}
			res, err := k.W.LogJournal(agent, clientOf(req), in.Title, in.Body, cfg.Now())
			return writeResult(req, k.Slug, res.Path, res, err)
		})

	sdk.AddTool(s, &sdk.Tool{Name: "kb_delete",
		Description: "Borra una nota y hace un commit a tu nombre (el historial de git la conserva). Devuelve en broken_backlinks las notas que la enlazaban: sus links quedan rotos y no se reescriben; decide tú si corregirlas. No borra README.md, _templates ni carpetas."},
		func(_ context.Context, req *sdk.CallToolRequest, in deleteIn) (*sdk.CallToolResult, deleteOut, error) {
			agent, err := agentOf(req)
			if err != nil {
				return nil, deleteOut{}, err
			}
			k, err := kbOf(req)
			if err != nil {
				return nil, deleteOut{}, err
			}
			res, bl, err := k.W.Delete(agent, clientOf(req), in.Path, in.Message)
			if err != nil {
				return nil, deleteOut{}, humanErr(in.Path, err)
			}
			out := deleteOut{Path: res.Path, Commit: res.Commit, BrokenBacklinks: make([]ref, len(bl))}
			for i, b := range bl {
				out.BrokenBacklinks[i] = ref{b.Path, b.Title}
			}
			return nil, out, nil
		})

	sdk.AddTool(s, &sdk.Tool{Name: "kb_open",
		Description: "Devuelve la URL del lector web de Scriba para una nota existente, para que la persona la abra en su navegador."},
		func(_ context.Context, req *sdk.CallToolRequest, in pathIn) (*sdk.CallToolResult, openOut, error) {
			k, err := kbOf(req)
			if err != nil {
				return nil, openOut{}, err
			}
			if _, err := noteAbs(k.V, in.Path); err != nil {
				return nil, openOut{}, err
			}
			return nil, openOut{URL: noteURL(req, k.Slug, in.Path)}, nil
		})
	return s
}

// noteAbs valida que path sea una nota .md existente dentro del vault y devuelve su ruta absoluta.
func noteAbs(v *vault.Vault, p string) (string, error) {
	if !strings.HasSuffix(p, ".md") {
		return "", fmt.Errorf("la ruta %q no es una nota: debe terminar en .md", p)
	}
	abs, err := v.Abs(p)
	if err != nil {
		return "", humanErr(p, err)
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", humanErr(p, err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("la ruta %q no es una nota", p)
	}
	return abs, nil
}

// noteURL arma la URL canónica del lector (<base>/k/{kb}/n/<path>) con la base que Handler dejó en la petición.
func noteURL(req *sdk.CallToolRequest, kb, p string) string {
	segs := strings.Split(p, "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	var base string
	if req.Extra != nil && req.Extra.TokenInfo != nil {
		base, _ = req.Extra.TokenInfo.Extra[baseKey].(string)
	}
	return base + "/k/" + url.PathEscape(kb) + "/n/" + strings.Join(segs, "/")
}

func writeResult(req *sdk.CallToolRequest, kb, p string, res writer.Result, err error) (*sdk.CallToolResult, writeOut, error) {
	if err != nil {
		return nil, writeOut{}, humanErr(p, err)
	}
	return nil, writeOut{Path: res.Path, URL: noteURL(req, kb, res.Path), Commit: res.Commit, Created: res.Created}, nil
}

// humanErr traduce los errores de validación a un mensaje en español para el agente;
// el SDK lo devuelve como resultado con IsError, no como error de protocolo.
func humanErr(p string, err error) error {
	switch {
	case errors.Is(err, writer.ErrInvalidPath), errors.Is(err, vault.ErrOutside):
		return fmt.Errorf("ruta no permitida (%v). Usa una ruta relativa a la raíz del vault, con '/', terminada en .md, sin '..', segmentos ocultos ni _templates", err)
	case errors.Is(err, writer.ErrTooLarge):
		return fmt.Errorf("contenido demasiado grande: el máximo es %d bytes", writer.MaxBytes)
	case errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("la nota %q no existe; búscala con kb_search o kb_list", p)
	}
	return err
}

var unmark = strings.NewReplacer("<mark>", "", "</mark>", "")

// plain pasa el snippet de index.Search (HTML escapado con <mark>) a texto plano.
func plain(s string) string { return html.UnescapeString(unmark.Replace(s)) }
