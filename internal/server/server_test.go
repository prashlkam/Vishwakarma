package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/prashanth/vishwakarma/internal/export"
	"github.com/prashanth/vishwakarma/internal/graph"
	"github.com/prashanth/vishwakarma/internal/infer"
	"github.com/prashanth/vishwakarma/internal/schema"
)

type client struct {
	t   *testing.T
	url string
	dir string
}

func start(t *testing.T) *client {
	t.Helper()
	dir := t.TempDir()
	cache, err := schema.NewCache(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	str := &schema.Type{Kind: schema.TypeString}
	err = cache.Put(&schema.ProviderSchema{
		Source: "hashicorp/fake", Address: schema.DefaultRegistry + "/hashicorp/fake", Version: "1.2.0",
		Provider: &schema.Block{Attributes: []schema.Attribute{{Name: "region", Type: str, Optional: true}}},
		Resources: map[string]*schema.ResourceSchema{
			"fake_net": {Block: &schema.Block{Attributes: []schema.Attribute{
				{Name: "cidr", Type: str, Required: true}, {Name: "id", Type: str, Computed: true}}}},
			"fake_net_rule": {Block: &schema.Block{Attributes: []schema.Attribute{
				{Name: "net_id", Type: str, Required: true}, {Name: "id", Type: str, Computed: true}}}},
		},
		DataSources: map[string]*schema.ResourceSchema{"fake_net": {Block: &schema.Block{}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(New(Config{Version: "test", ProjectPath: filepath.Join(dir, "p.json"), Dir: dir, Cache: cache, CheckDir: t.TempDir()}))
	t.Cleanup(srv.Close)
	return &client{t, srv.URL, dir}
}

// call sends a request and decodes the reply into out, checking the status.
func (c *client) call(method, path string, body any, status int, out any) {
	c.t.Helper()
	var r io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			c.t.Fatal(err)
		}
		r = strings.NewReader(string(data))
	}
	req, _ := http.NewRequest(method, c.url+path, r)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != status {
		c.t.Fatalf("%s %s: status %d, want %d: %s", method, path, resp.StatusCode, status, data)
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			c.t.Fatalf("%s: %v: %s", path, err, data)
		}
	}
}

type body = map[string]any

func project() *graph.Project {
	return &graph.Project{Version: graph.SchemaVersion,
		Providers: []graph.ProviderConfig{{Name: "fake", Source: "hashicorp/fake", Version: "~> 1.0"}},
		Nodes: []graph.Node{
			{ID: "n", Kind: graph.KindResource, Type: "fake_net", Name: "n", Attributes: map[string]graph.Value{"cidr": graph.Str("x")}},
			{ID: "r", Kind: graph.KindResource, Type: "fake_net_rule", Name: "r"},
		}}
}

func TestSaveAndLoad(t *testing.T) {
	c := start(t)
	var got ProjectResponse
	c.call("GET", "/api/project", nil, 200, &got)
	if got.Revision != "" || len(got.Project.Nodes) != 0 {
		t.Errorf("a missing file should open as an empty project: %+v", got)
	}
	// An incomplete project can be saved: the rule has no network yet.
	c.call("PUT", "/api/project", body{"project": project(), "revision": ""}, 200, &got)
	first := got.Revision
	c.call("GET", "/api/project", nil, 200, &got)
	if got.Revision != first || len(got.Project.Nodes) != 2 {
		t.Errorf("loaded something else than was saved: %+v", got)
	}

	// Someone else changes the file, for example by switching branches.
	path := filepath.Join(c.dir, "p.json")
	if err := os.WriteFile(path, []byte(`{"version":2,"terraform":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	c.call("PUT", "/api/project", body{"project": project(), "revision": first}, 409, nil)
	if data, _ := os.ReadFile(path); len(data) > 40 {
		t.Error("a conflicting save overwrote the file")
	}

	// A file that is no longer a project can still be replaced on purpose.
	if err := os.WriteFile(path, []byte("<<<<<<< HEAD\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c.call("GET", "/api/project", nil, 422, nil)
	var conflict ConflictResponse
	c.call("PUT", "/api/project", body{"project": project(), "revision": first}, 409, &conflict)
	c.call("PUT", "/api/project", body{"project": project(), "revision": conflict.Revision}, 200, nil)
	c.call("GET", "/api/project", nil, 200, nil)
	c.call("PUT", "/api/project", body{"project": body{"version": 2, "bogus": 1}}, 400, nil)
}

func TestGenerateValidateSuggest(t *testing.T) {
	c := start(t)
	p := project()
	var gen GenerateResponse
	c.call("POST", "/api/generate", body{"project": p}, 200, &gen)
	if len(gen.Files) != 2 || gen.Nodes["n"].File != "main.tf" || len(gen.Problems) != 0 {
		t.Errorf("generate: %+v", gen)
	}

	var val ValidateResponse
	c.call("POST", "/api/validate", body{"project": p}, 200, &val)
	if val.Valid || len(val.Diagnostics) != 1 || val.Diagnostics[0].NodeID != "r" || val.Diagnostics[0].Field != "net_id" {
		t.Errorf("validate: %+v", val)
	}

	var sug infer.Result
	c.call("POST", "/api/suggest", body{"project": p, "source": "n", "target": "r"}, 200, &sug)
	if len(sug.Suggestions) != 1 || sug.Suggestions[0].SourceAttr != "net_id" {
		t.Fatalf("suggest: %+v", sug)
	}
	s := sug.Suggestions[0]
	p.Edges = []graph.Edge{{ID: "e", Source: s.Source, Target: s.Target, Kind: graph.EdgeAttribute, SourceAttr: s.SourceAttr, TargetAttr: s.TargetAttr}}
	c.call("POST", "/api/validate", body{"project": p}, 200, &val)
	if !val.Valid {
		t.Errorf("accepting the suggestion should fix the problem: %+v", val)
	}

	// A broken graph is an answer, not a failure.
	p.Nodes[1].Name = "not valid"
	c.call("POST", "/api/generate", body{"project": p}, 200, &gen)
	if len(gen.Problems) != 1 || gen.Problems[0].NodeID != "r" {
		t.Errorf("problems: %+v", gen.Problems)
	}

	p = project()
	p.Nodes[1].Mode, p.Nodes[1].Raw = graph.ModeRaw, "a = = 1"
	c.call("POST", "/api/generate", body{"project": p}, 200, &gen)
	if len(gen.Problems) != 1 || gen.Problems[0].NodeID != "r" {
		t.Errorf("a syntax error should name its node: %+v", gen.Problems)
	}

	p = project()
	p.Providers[0].Version = "~> 2.0"
	c.call("POST", "/api/generate", body{"project": p}, 200, &gen)
	if len(gen.Missing) != 1 || !gen.Missing[0].Fetchable || gen.Missing[0].Ref != "hashicorp/fake@~> 2.0" {
		t.Errorf("missing: %+v", gen.Missing)
	}
}

func TestExportAndImport(t *testing.T) {
	c := start(t)
	p := project()
	var res ExportResponse
	c.call("POST", "/api/diff", body{"project": p}, 200, &res)
	if res.Written || len(res.Changes) != 2 {
		t.Errorf("diff: %+v", res)
	}
	c.call("POST", "/api/export", body{"project": p}, 200, &res)
	main := filepath.Join(c.dir, "main.tf")
	if err := os.WriteFile(main, []byte("# mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c.call("POST", "/api/export", body{"project": p}, 409, &res)
	var edited export.Change
	for _, ch := range res.Changes {
		if ch.NeedsConfirm {
			edited = ch
		}
	}
	if edited.Name != "main.tf" || !strings.Contains(edited.Diff, "-# mine") {
		t.Fatalf("conflict: %+v", res)
	}
	c.call("POST", "/api/export", body{"project": p, "confirmed": body{"main.tf": edited.DiskHash}}, 200, &res)

	var imp ImportResponse
	c.call("POST", "/api/import", body{}, 200, &imp)
	if len(imp.Project.Nodes) != 2 {
		t.Errorf("import: %+v", imp)
	}
	if _, err := os.Stat(filepath.Join(c.dir, "p.json")); err == nil {
		t.Error("import saved the project without being asked")
	}

	var status StatusResponse
	c.call("GET", "/api/status", nil, 200, &status)
	if !status.CanImport {
		t.Error("there is Terraform and no project, so import should be offered")
	}
}

func TestConvertAndCheckRaw(t *testing.T) {
	c := start(t)
	var res ProjectResponse
	c.call("POST", "/api/convert", body{"project": project(), "node": "n", "mode": "raw"}, 200, &res)
	if res.Project.Nodes[0].Raw != `cidr = "x"` {
		t.Errorf("raw = %q", res.Project.Nodes[0].Raw)
	}
	res.Project.Nodes[0].Raw = "cidr = 1 # why"
	c.call("POST", "/api/convert", body{"project": res.Project, "node": "n", "mode": "form"}, 422, nil)

	var raw CheckRawResponse
	c.call("POST", "/api/check-raw", body{"raw": "a = "}, 200, &raw)
	if len(raw.Errors) == 0 {
		t.Error("syntax error not reported")
	}
}

func TestSchemas(t *testing.T) {
	c := start(t)
	var types TypesResponse
	c.call("GET", "/api/types?provider=hashicorp/fake&version=~%3E+1.0&q=net", nil, 200, &types)
	if types.Total != 3 || types.Types[0].Type != "fake_net" || types.Types[2].Type != "fake_net_rule" {
		t.Errorf("exact matches should come first: %+v", types)
	}
	var one SchemaResponse
	c.call("GET", "/api/schema?provider=hashicorp/fake&kind=resource&type=fake_net", nil, 200, &one)
	if len(one.Settable) != 1 || one.Settable[0] != "cidr" {
		t.Errorf("schema: %+v", one)
	}
	c.call("GET", "/api/schema?provider=hashicorp/fake&kind=provider", nil, 200, &one)
	if len(one.Settable) != 1 || one.Settable[0] != "region" {
		t.Errorf("provider schema: %+v", one)
	}
	c.call("GET", "/api/schema?provider=hashicorp/fake&kind=resource&type=nope", nil, 404, nil)
	c.call("GET", "/api/types?provider=hashicorp/other", nil, 404, nil)
	var all SchemasResponse
	c.call("GET", "/api/schemas", nil, 200, &all)
	if len(all.Schemas) != 1 {
		t.Errorf("schemas: %+v", all)
	}
	c.call("GET", "/api/nope", nil, 404, nil)
}

func TestModules(t *testing.T) {
	c := start(t)
	var got SchemaResponse
	c.call("GET", "/api/module?source=./net", nil, 422, nil) // nothing there, and nothing to fetch
	if err := os.Mkdir(filepath.Join(c.dir, "net"), 0o755); err != nil {
		t.Fatal(err)
	}
	src := "variable \"x\" {}\noutput \"y\" {\n  value = 1\n}\n"
	if err := os.WriteFile(filepath.Join(c.dir, "net", "main.tf"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	c.call("GET", "/api/module?source=./net", nil, 200, &got)
	if strings.Join(got.Settable, " ") != "providers x" || len(got.Outputs) != 1 || got.Outputs[0].Name != "y" {
		t.Errorf("module: %+v", got)
	}
	c.call("GET", "/api/module?source=acme/net/aws&version=~%3E+1.0", nil, 404, nil)

	p := &graph.Project{Version: graph.SchemaVersion, Nodes: []graph.Node{
		{ID: "a", Kind: graph.KindModule, Name: "a", Source: "./net"},
		{ID: "b", Kind: graph.KindModule, Name: "b", Source: "acme/net/aws", Version: "~> 1.0"},
	}}
	var res ValidateResponse
	c.call("POST", "/api/validate", body{"project": p}, 200, &res)
	if len(res.Diagnostics) != 1 || res.Diagnostics[0].NodeID != "a" || res.Diagnostics[0].Field != "x" {
		t.Errorf("diagnostics: %+v", res.Diagnostics)
	}
	if len(res.Missing) != 1 || res.Missing[0].Module != "acme/net/aws" || res.Missing[0].Version != "~> 1.0" || !res.Missing[0].Fetchable {
		t.Errorf("missing: %+v", res.Missing)
	}
}

// Any website can make a browser send requests to localhost. None may succeed.
func TestOtherWebsitesAreRefused(t *testing.T) {
	c := start(t)
	host := strings.TrimPrefix(c.url, "http://")
	cases := []struct {
		name   string
		method string
		host   string
		header map[string]string
		status int
	}{
		{"same origin", "POST", "", map[string]string{"Origin": c.url, "Content-Type": "application/json"}, 200},
		{"other origin", "POST", "", map[string]string{"Origin": "https://evil.example", "Content-Type": "application/json"}, 403},
		{"other port", "POST", "", map[string]string{"Origin": "http://127.0.0.1:1", "Content-Type": "application/json"}, 403},
		{"opaque origin", "POST", "", map[string]string{"Origin": "null", "Content-Type": "application/json"}, 403},
		{"rebound name", "GET", "evil.example", nil, 403},
		{"rebound name with port", "GET", "evil.example:" + host[strings.Index(host, ":")+1:], nil, 403},
		{"form post", "POST", "", map[string]string{"Content-Type": "text/plain"}, 415},
		{"cross-site read", "GET", "", map[string]string{"Sec-Fetch-Site": "cross-site", "Sec-Fetch-Mode": "no-cors"}, 403},
	}
	for _, tc := range cases {
		path := "/api/status"
		if tc.method == "POST" {
			path = "/api/check-raw"
		}
		req, _ := http.NewRequest(tc.method, c.url+path, strings.NewReader(`{"raw":""}`))
		if tc.host != "" {
			req.Host = tc.host
		}
		for k, v := range tc.header {
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != tc.status {
			t.Errorf("%s: status %d, want %d", tc.name, resp.StatusCode, tc.status)
		}
	}
}
