// Package server is the local HTTP API behind the canvas.
//
// It is meant for one person on their own machine: it only accepts connections
// addressed to a loopback name, and refuses requests other websites make
// through the browser.
package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/prashanth/vishwakarma/internal/codegen"
	"github.com/prashanth/vishwakarma/internal/export"
	"github.com/prashanth/vishwakarma/internal/graph"
	"github.com/prashanth/vishwakarma/internal/hclimport"
	"github.com/prashanth/vishwakarma/internal/infer"
	"github.com/prashanth/vishwakarma/internal/schema"
	"github.com/prashanth/vishwakarma/internal/tfcheck"
	"github.com/prashanth/vishwakarma/internal/tfexec"
)

const maxBody = 32 << 20

// Config sets up a server.
type Config struct {
	Version string
	// ProjectPath is the graph document, which need not exist yet.
	ProjectPath string
	// Dir is where .tf files are written and read. It must exist.
	Dir string
	// Cache holds provider schemas.
	Cache *schema.Cache
	// CheckDir is the terraform validation workspace.
	CheckDir string
	// UI is the built canvas, or nil.
	UI fs.FS
}

type server struct {
	Config
	saving   sync.Mutex // serializes project and export writes
	fetching sync.Mutex // one provider download at a time
}

// New returns the handler for the API and the canvas.
func New(cfg Config) http.Handler {
	s := &server{Config: cfg}
	mux := http.NewServeMux()
	handle := func(pattern string, h func(*http.Request) (any, error)) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			v, err := h(r)
			if err != nil {
				writeError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, v)
		})
	}
	handle("GET /api/status", s.status)
	handle("GET /api/project", s.getProject)
	handle("PUT /api/project", s.putProject)
	handle("POST /api/generate", s.generate)
	handle("POST /api/validate", s.validate)
	handle("POST /api/suggest", s.suggest)
	handle("POST /api/convert", s.convert)
	handle("POST /api/check-raw", s.checkRaw)
	handle("POST /api/diff", s.diff)
	handle("POST /api/export", s.export)
	handle("POST /api/import", s.importDir)
	handle("GET /api/types", s.types)
	handle("GET /api/schema", s.schema)
	handle("GET /api/module", s.module)
	handle("GET /api/schemas", s.schemas)
	mux.HandleFunc("POST /api/schemas/fetch", s.fetchSchema)
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, &httpError{http.StatusNotFound, "there is no such API", nil})
	})
	mux.Handle("/", s.canvas())
	return guard(mux)
}

// guard keeps other websites out. A page elsewhere can make the browser send
// requests here, or point its own domain name at 127.0.0.1.
func guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isLoopback(r.Host) {
			writeError(w, &httpError{http.StatusForbidden, "this server only answers to localhost", nil})
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" {
			if u, err := url.Parse(origin); err != nil || u.Host != r.Host {
				writeError(w, &httpError{http.StatusForbidden, "requests from other websites are not allowed", nil})
				return
			}
		}
		if site := r.Header.Get("Sec-Fetch-Site"); site == "cross-site" && r.Header.Get("Sec-Fetch-Mode") != "navigate" {
			writeError(w, &httpError{http.StatusForbidden, "requests from other websites are not allowed", nil})
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			// Browsers let any page send form and plain-text bodies unasked.
			if ct, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";"); strings.TrimSpace(ct) != "application/json" {
				writeError(w, &httpError{http.StatusUnsupportedMediaType, "the request body must be application/json", nil})
				return
			}
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxBody)
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		// The canvas and the editor position things with inline styles.
		h.Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; frame-ancestors 'none'")
		next.ServeHTTP(w, r)
	})
}

func isLoopback(hostport string) bool {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (s *server) canvas() http.Handler {
	if s.UI == nil {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprintln(w, "The canvas is not part of this build. Run `npm ci && npm run build` in web/, then build again.\nThe API is available under /api/.")
		})
	}
	return http.FileServerFS(s.UI)
}

// httpError is a failure with a status and, optionally, its own body.
type httpError struct {
	status  int
	message string
	body    any
}

func (e *httpError) Error() string { return e.message }

func badRequest(err error) error { return &httpError{http.StatusBadRequest, err.Error(), nil} }

func unprocessable(err error) error {
	return &httpError{http.StatusUnprocessableEntity, err.Error(), nil}
}

func writeError(w http.ResponseWriter, err error) {
	status, body := http.StatusInternalServerError, any(ErrorResponse{Error: err.Error()})
	var he *httpError
	if errors.As(err, &he) {
		status = he.status
		if he.body != nil {
			body = he.body
		}
	}
	writeJSON(w, status, body)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	data, err := json.Marshal(v)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	w.Write(data)
}

func decode(r *http.Request, v any) error {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			return &httpError{http.StatusRequestEntityTooLarge, "the request is too large", nil}
		}
		return badRequest(fmt.Errorf("reading the request: %w", err))
	}
	return nil
}

// project decodes a request and its document, by the same rules as a file.
func (s *server) project(r *http.Request) (*graph.Project, *ProjectRequest, error) {
	var req ProjectRequest
	if err := decode(r, &req); err != nil {
		return nil, nil, err
	}
	p, err := graph.Load(bytes.NewReader(req.Project))
	if err != nil {
		return nil, nil, badRequest(err)
	}
	return p, &req, nil
}

func (s *server) options(p *graph.Project) (codegen.Options, schema.ProjectSchemas, []MissingSchema) {
	schemas, missing := s.Cache.LoadProject(p, s.Dir)
	out := []MissingSchema{}
	for _, m := range missing {
		out = append(out, MissingSchema{Ref: m.Ref, Module: m.Module, Version: m.Version, Error: m.Err.Error(), Fetchable: m.Fetchable()})
	}
	return codegen.Options{Ordering: schemas, Typing: schemas}, schemas, out
}

func (s *server) status(*http.Request) (any, error) {
	_, tfErr := tfexec.Lookup()
	_, projectErr := os.Stat(s.ProjectPath)
	tfFiles, _ := filepath.Glob(filepath.Join(escapeGlob(s.Dir), "*.tf"))
	return StatusResponse{
		Version: s.Version, ProjectPath: s.ProjectPath, Dir: s.Dir, Terraform: tfErr == nil,
		CanImport: errors.Is(projectErr, fs.ErrNotExist) && len(tfFiles) > 0,
	}, nil
}

func escapeGlob(path string) string {
	return strings.NewReplacer("*", `\*`, "?", `\?`, "[", `\[`).Replace(path)
}

func revision(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func (s *server) getProject(*http.Request) (any, error) {
	data, err := os.ReadFile(s.ProjectPath)
	if errors.Is(err, fs.ErrNotExist) {
		return ProjectResponse{Project: &graph.Project{Version: graph.SchemaVersion}}, nil
	}
	if err != nil {
		return nil, err
	}
	p, err := graph.Load(bytes.NewReader(data))
	if err != nil {
		return nil, unprocessable(fmt.Errorf("%s: %w", s.ProjectPath, err))
	}
	return ProjectResponse{Project: p, Revision: revision(data)}, nil
}

// putProject saves the document. It may be incomplete, since work in progress
// has to be saved too, but not if the file changed since it was loaded.
func (s *server) putProject(r *http.Request) (any, error) {
	p, req, err := s.project(r)
	if err != nil {
		return nil, err
	}
	s.saving.Lock()
	defer s.saving.Unlock()

	current := ""
	if data, err := os.ReadFile(s.ProjectPath); err == nil {
		current = revision(data)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if current != req.Revision {
		// The file may not even be readable as a project any more, so say which
		// revision it is at: that is what replacing it has to be based on.
		message := "the project file was changed by something else since it was opened"
		return nil, &httpError{http.StatusConflict, message, ConflictResponse{Error: message, Revision: current}}
	}

	var buf bytes.Buffer
	if err := p.Save(&buf); err != nil {
		return nil, err
	}
	if err := writeFileAtomic(s.ProjectPath, buf.Bytes()); err != nil {
		return nil, err
	}
	return ProjectResponse{Project: p, Revision: revision(buf.Bytes())}, nil
}

func writeFileAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".vishwakarma-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // does nothing once renamed
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// problemsOf turns whatever kept a project from generating into diagnostics.
func problemsOf(err error) []Diagnostic {
	out := []Diagnostic{}
	for _, e := range codegen.Problems(err) {
		out = append(out, Diagnostic{NodeID: e.NodeID, EdgeID: e.EdgeID, Field: e.Field, Severity: tfcheck.SeverityError, Message: e.Message})
	}
	return out
}

func (s *server) generate(r *http.Request) (any, error) {
	p, _, err := s.project(r)
	if err != nil {
		return nil, err
	}
	opts, _, missing := s.options(p)
	out := GenerateResponse{Files: []OutputFile{}, Nodes: map[string]codegen.Span{}, Warnings: []codegen.Warning{},
		References: codegen.References(p), Missing: missing, Problems: []Diagnostic{}}
	result, err := codegen.Generate(p, opts)
	if err != nil {
		out.Problems = problemsOf(err)
		return out, nil
	}
	for _, f := range result.Files {
		out.Files = append(out.Files, OutputFile{Name: f.Name, Content: string(f.Content)})
	}
	out.Nodes = result.SourceMap.Nodes
	out.Warnings = append(out.Warnings, result.Warnings...)
	return out, nil
}

func (s *server) validate(r *http.Request) (any, error) {
	p, req, err := s.project(r)
	if err != nil {
		return nil, err
	}
	opts, schemas, missing := s.options(p)
	out := ValidateResponse{Diagnostics: []Diagnostic{}, Missing: missing}
	if err := p.Validate(); err != nil {
		out.Diagnostics = problemsOf(err)
		return out, nil
	}
	if !req.Terraform {
		if errs := schemas.Validate(p); len(errs) > 0 {
			out.Diagnostics = problemsOf(errs)
		}
	}
	if _, err := codegen.Generate(p, opts); err != nil {
		out.Diagnostics = append(out.Diagnostics, problemsOf(err)...)
	}
	if req.Terraform && len(out.Diagnostics) == 0 {
		checker := &tfcheck.Checker{Dir: s.CheckDir}
		found, err := checker.Check(r.Context(), p, opts, s.Dir)
		if err != nil {
			return nil, unprocessable(err)
		}
		for _, d := range found {
			out.Diagnostics = append(out.Diagnostics, Diagnostic{NodeID: d.NodeID, Severity: d.Severity,
				Message: d.Summary, Detail: d.Detail, File: d.File, Line: d.Line})
		}
	}
	out.Valid = true
	for _, d := range out.Diagnostics {
		out.Valid = out.Valid && d.Severity != tfcheck.SeverityError
	}
	return out, nil
}

func (s *server) suggest(r *http.Request) (any, error) {
	p, req, err := s.project(r)
	if err != nil {
		return nil, err
	}
	_, schemas, _ := s.options(p)
	return infer.Between(p, schemas, req.Source, req.Target), nil
}

func (s *server) convert(r *http.Request) (any, error) {
	p, req, err := s.project(r)
	if err != nil {
		return nil, err
	}
	opts, _, _ := s.options(p)
	convert := hclimport.ToForm
	if req.Mode == graph.ModeRaw {
		convert = hclimport.ToRaw
	}
	out, err := convert(p, req.Node, opts)
	if err != nil {
		return nil, unprocessable(err)
	}
	return ProjectResponse{Project: out, Revision: req.Revision}, nil
}

func (s *server) checkRaw(r *http.Request) (any, error) {
	var req CheckRawRequest
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	return CheckRawResponse{Errors: hclimport.CheckRaw(req.Raw)}, nil
}

func (s *server) generated(r *http.Request) ([]codegen.File, *ProjectRequest, error) {
	p, req, err := s.project(r)
	if err != nil {
		return nil, nil, err
	}
	opts, _, _ := s.options(p)
	result, err := codegen.Generate(p, opts)
	if err != nil {
		return nil, nil, unprocessable(err)
	}
	return result.Files, req, nil
}

func (s *server) diff(r *http.Request) (any, error) {
	files, _, err := s.generated(r)
	if err != nil {
		return nil, err
	}
	changes, err := export.Plan(s.Dir, files)
	if err != nil {
		return nil, err
	}
	return ExportResponse{Changes: changes}, nil
}

func (s *server) export(r *http.Request) (any, error) {
	files, req, err := s.generated(r)
	if err != nil {
		return nil, err
	}
	s.saving.Lock()
	defer s.saving.Unlock()
	changes, err := export.Apply(s.Dir, files, export.Options{Confirmed: req.Confirmed})
	var confirm *export.ConfirmError
	if errors.As(err, &confirm) {
		return nil, &httpError{http.StatusConflict, err.Error(), ExportResponse{Changes: changes}}
	}
	if err != nil {
		return nil, err
	}
	return ExportResponse{Written: true, Changes: changes}, nil
}

func (s *server) importDir(r *http.Request) (any, error) {
	s.saving.Lock()
	defer s.saving.Unlock()
	res, err := hclimport.Dir(s.Dir, func(p *graph.Project) codegen.Options {
		opts, _, _ := s.options(p)
		return opts
	})
	if err != nil {
		return nil, unprocessable(err)
	}
	if err := export.RecordImported(s.Dir, res.Contents); err != nil {
		return nil, err
	}
	return ImportResponse{Project: res.Project, Notes: res.Notes}, nil
}

func (s *server) provider(r *http.Request) (*schema.ProviderSchema, error) {
	q := r.URL.Query()
	ps, err := s.Cache.FindMatching(q.Get("provider"), q.Get("version"))
	if errors.Is(err, schema.ErrNotCached) {
		return nil, &httpError{http.StatusNotFound, err.Error(), nil}
	}
	if err != nil {
		return nil, badRequest(err)
	}
	return ps, nil
}

const paletteLimit = 80

func (s *server) types(r *http.Request) (any, error) {
	ps, err := s.provider(r)
	if err != nil {
		return nil, err
	}
	words := strings.Fields(strings.ToLower(strings.ReplaceAll(r.URL.Query().Get("q"), "_", " ")))
	type ranked struct {
		TypeSummary
		rank int
	}
	var found []ranked
	add := func(kind graph.NodeKind, names []string) {
		for _, name := range names {
			matches := true
			for _, w := range words {
				matches = matches && strings.Contains(name, w)
			}
			if !matches {
				continue
			}
			_, noun, _ := strings.Cut(name, "_")
			// The type itself first, then what starts with it, then the rest.
			rank, q := 2, strings.TrimPrefix(strings.Join(words, "_"), ps.LocalName()+"_")
			if noun == q {
				rank = 0
			} else if strings.HasPrefix(noun, q) {
				rank = 1
			}
			found = append(found, ranked{TypeSummary{kind, name}, rank})
		}
	}
	add(graph.KindResource, ps.ResourceTypes())
	add(graph.KindData, ps.DataSourceTypes())
	sort.SliceStable(found, func(i, j int) bool { return found[i].rank < found[j].rank })

	out := TypesResponse{Version: ps.Version, Total: len(found), Types: []TypeSummary{}}
	for _, f := range found[:min(len(found), paletteLimit)] {
		out.Types = append(out.Types, f.TypeSummary)
	}
	return out, nil
}

func (s *server) schema(r *http.Request) (any, error) {
	ps, err := s.provider(r)
	if err != nil {
		return nil, err
	}
	q := r.URL.Query()
	block, ok := ps.BlockFor(graph.NodeKind(q.Get("kind")), q.Get("type"))
	if q.Get("kind") == "provider" {
		block, ok = ps.Provider, true // the provider's own configuration
	}
	if !ok || block == nil {
		return nil, &httpError{http.StatusNotFound, fmt.Sprintf("%s %s has no %s %q", ps.Source, ps.Version, q.Get("kind"), q.Get("type")), nil}
	}
	out := SchemaResponse{Block: block, Settable: []string{}}
	for _, a := range block.SettableAttributes() {
		out.Settable = append(out.Settable, a.Name)
	}
	return out, nil
}

// module describes a module like a type: its inputs are the arguments, and its
// outputs are listed separately.
func (s *server) module(r *http.Request) (any, error) {
	q := r.URL.Query()
	m, err := s.Cache.Module(q.Get("source"), q.Get("version"), s.Dir)
	if errors.Is(err, schema.ErrNotCached) {
		return nil, &httpError{http.StatusNotFound, err.Error(), nil}
	}
	if err != nil {
		return nil, unprocessable(err)
	}
	out := SchemaResponse{Block: m.Inputs, Settable: []string{}, Outputs: m.Outputs, Version: m.Version}
	for _, a := range m.Settable() {
		out.Settable = append(out.Settable, a.Name)
	}
	return out, nil
}

func (s *server) schemas(*http.Request) (any, error) {
	list, err := s.Cache.List()
	if err != nil {
		return nil, err
	}
	return SchemasResponse{Schemas: append([]schema.Metadata{}, list...)}, nil
}

// fetchSchema downloads the schema of a provider or module, streaming progress as one JSON
// object per line. Closing the connection cancels it.
func (s *server) fetchSchema(w http.ResponseWriter, r *http.Request) {
	var req FetchRequest
	if err := decode(r, &req); err != nil {
		writeError(w, err)
		return
	}
	if !s.fetching.TryLock() {
		writeError(w, &httpError{http.StatusConflict, "another schema is being fetched", nil})
		return
	}
	defer s.fetching.Unlock()

	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-store")
	enc, rc := json.NewEncoder(w), http.NewResponseController(w)
	var mu sync.Mutex
	send := func(e FetchEvent) {
		mu.Lock()
		defer mu.Unlock()
		enc.Encode(e)
		rc.Flush()
	}
	f := &schema.Fetcher{Cache: s.Cache, Log: func(line string) { send(FetchEvent{Log: line}) }}
	if req.Module != "" {
		m, err := f.FetchModule(r.Context(), req.Module, req.Version)
		if err != nil {
			send(FetchEvent{Error: err.Error()})
			return
		}
		send(FetchEvent{Done: m.Source, Version: m.Version})
		return
	}
	ps, err := f.Fetch(r.Context(), req.Ref, schema.FetchOptions{})
	if err != nil {
		send(FetchEvent{Error: err.Error()})
		return
	}
	send(FetchEvent{Done: ps.Source, Version: ps.Version})
}

// Serve runs the handler until ctx ends.
func Serve(ctx context.Context, l net.Listener, h http.Handler) error {
	srv := &http.Server{Handler: h, BaseContext: func(net.Listener) context.Context { return ctx }}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(l) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		// Requests see the same context end, so terraform is stopped with them.
		return srv.Shutdown(context.Background())
	}
}
