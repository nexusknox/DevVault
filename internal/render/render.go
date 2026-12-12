// Package render parses and executes html/template pages.
package render

import (
	"bytes"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/nexusknox/devvault/internal/authz"
	"github.com/nexusknox/devvault/internal/models"
	"github.com/nexusknox/devvault/internal/validation"
)

// PageData is the value passed to every template.
type PageData struct {
	Title       string
	CurrentUser *models.User
	// Form holds submitted values to re-populate forms after errors.
	Form map[string]string
	// Errors holds per-field validation messages.
	Errors validation.Errors
	// Alert is a general message shown above the page content.
	Alert     string
	AlertKind string // success | danger | info | warning
	// Flash is a one-time message carried across a redirect.
	Flash     string
	FlashKind string // defaults to success
	// CSRFToken must be included in every form that POSTs, using the
	// "csrf" partial.
	CSRFToken string
	// Data is page-specific content.
	Data any
	Year int
}

// Renderer holds one parsed template set per page. Each set contains the
// base layout, all partials and the page itself, so page blocks never collide.
type Renderer struct {
	pages  map[string]*template.Template
	logger *slog.Logger
}

// New parses templates from fsys. Layouts live in layouts/, partials in
// partials/ and pages in pages/. Pages are addressed by file name without
// extension, e.g. "login".
func New(fsys fs.FS, logger *slog.Logger) (*Renderer, error) {
	shared, err := globAll(fsys, "layouts/*.html", "partials/*.html")
	if err != nil {
		return nil, err
	}
	pageFiles, err := fs.Glob(fsys, "pages/*.html")
	if err != nil {
		return nil, err
	}
	if len(pageFiles) == 0 {
		return nil, fmt.Errorf("no page templates found")
	}

	r := &Renderer{pages: map[string]*template.Template{}, logger: logger}
	for _, pf := range pageFiles {
		name := strings.TrimSuffix(path.Base(pf), ".html")
		files := append(append([]string{}, shared...), pf)
		t, err := template.New(name).Funcs(funcs).ParseFS(fsys, files...)
		if err != nil {
			return nil, fmt.Errorf("parse page %s: %w", name, err)
		}
		r.pages[name] = t
	}
	return r, nil
}

func globAll(fsys fs.FS, patterns ...string) ([]string, error) {
	var out []string
	for _, p := range patterns {
		m, err := fs.Glob(fsys, p)
		if err != nil {
			return nil, err
		}
		out = append(out, m...)
	}
	return out, nil
}

// Render executes the named page with the "base" layout. Output is buffered
// so a template error yields a clean 500 instead of a half-written page.
func (r *Renderer) Render(w http.ResponseWriter, status int, page string, data *PageData) {
	t, ok := r.pages[page]
	if !ok {
		r.logger.Error("unknown template", "page", page)
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	if data == nil {
		data = &PageData{}
	}
	if data.Year == 0 {
		data.Year = time.Now().Year()
	}

	var buf bytes.Buffer
	if err := t.ExecuteTemplate(&buf, "base", data); err != nil {
		r.logger.Error("render template", "page", page, "err", err)
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = buf.WriteTo(w)
}

// Has reports whether a page template exists.
func (r *Renderer) Has(page string) bool {
	_, ok := r.pages[page]
	return ok
}

var funcs = template.FuncMap{
	"date": func(t time.Time) string {
		if t.IsZero() {
			return ""
		}
		return t.Format("2 Jan 2006")
	},
	"datetime": func(t *time.Time) string {
		if t == nil || t.IsZero() {
			return "—"
		}
		return t.Format("2 Jan 2006 15:04")
	},
	// can exposes the authorization policy to templates for display
	// decisions only; every route enforces permissions on the server.
	"can": func(u *models.User, perm string) bool {
		return authz.Can(u, authz.Permission(perm))
	},
	"ago": func(t time.Time) string {
		d := time.Since(t)
		switch {
		case d < time.Minute:
			return "just now"
		case d < time.Hour:
			return plural(int(d.Minutes()), "minute") + " ago"
		case d < 24*time.Hour:
			return plural(int(d.Hours()), "hour") + " ago"
		default:
			return plural(int(d.Hours()/24), "day") + " ago"
		}
	},
	"add": func(a, b int) int { return a + b },
	"sub": func(a, b int) int { return a - b },
	// bytes formats a size such as "1.5 KiB".
	"bytes": models.FormatBytes,
	// highlightLang picks the Highlight.js language for a file name.
	"highlightLang": highlightLang,
	// ptr lets templates pass a time.Time to datetime.
	"ptr": func(t time.Time) *time.Time { return &t },
	// dict builds a map from key/value pairs so partials can receive
	// more than one value.
	"dict": func(kv ...any) (map[string]any, error) {
		if len(kv)%2 != 0 {
			return nil, fmt.Errorf("dict: odd number of arguments")
		}
		m := make(map[string]any, len(kv)/2)
		for i := 0; i < len(kv); i += 2 {
			k, ok := kv[i].(string)
			if !ok {
				return nil, fmt.Errorf("dict: key %v is not a string", kv[i])
			}
			m[k] = kv[i+1]
		}
		return m, nil
	},
}

func plural(n int, unit string) string {
	if n == 1 {
		return "1 " + unit
	}
	return fmt.Sprintf("%d %ss", n, unit)
}

// highlightLanguages maps file extensions (and well-known file names
// without one, such as Makefile) to languages in Highlight.js's common
// bundle.
var highlightLanguages = map[string]string{
	"go": "go", "mod": "go", "py": "python", "rb": "ruby", "js": "javascript", "mjs": "javascript",
	"cjs": "javascript", "jsx": "javascript", "ts": "typescript", "tsx": "typescript", "java": "java",
	"kt": "kotlin", "kts": "kotlin", "c": "c", "h": "c", "cc": "cpp", "cpp": "cpp", "hpp": "cpp",
	"cs": "csharp", "rs": "rust", "php": "php", "swift": "swift", "lua": "lua",
	"pl": "perl", "r": "r", "sql": "sql", "sh": "bash", "bash": "bash", "zsh": "bash",
	"html": "xml", "htm": "xml", "xml": "xml", "svg": "xml", "css": "css",
	"scss": "scss", "less": "less", "json": "json", "yml": "yaml", "yaml": "yaml", "toml": "ini",
	"ini": "ini", "cfg": "ini", "md": "markdown", "markdown": "markdown", "diff": "diff",
	"patch": "diff", "graphql": "graphql", "vb": "vbnet", "makefile": "makefile",
}

func highlightLang(name string) string {
	lower := strings.ToLower(name)
	if lang, ok := highlightLanguages[lower]; ok && !strings.Contains(lower, ".") {
		return lang
	}
	if i := strings.LastIndex(lower, "."); i >= 0 {
		if lang, ok := highlightLanguages[lower[i+1:]]; ok {
			return lang
		}
	}
	return "plaintext"
}
