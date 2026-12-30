package hostsfile

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestConfigValidate(t *testing.T) {
	good := func() *Config {
		c := CreateConfig()
		c.Path = "/zones/example.hosts"
		c.Addresses = []string{"100.64.0.1", "fd7a::1", "100.64.0.1"}
		return c
	}
	s, err := good().validate()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(s.addresses, []string{"100.64.0.1", "fd7a::1"}) {
		t.Errorf("addresses = %v", s.addresses)
	}
	if s.settlePolls != 3 || s.apiURL != defaultAPIURL {
		t.Errorf("defaults: settlePolls=%d apiURL=%s", s.settlePolls, s.apiURL)
	}

	bad := map[string]func(c *Config){
		"no path":       func(c *Config) { c.Path = "" },
		"relative path": func(c *Config) { c.Path = "zones/x.hosts" },
		"no addresses":  func(c *Config) { c.Addresses = nil },
		"bad address":   func(c *Config) { c.Addresses = []string{"example.com"} },
		"short poll":    func(c *Config) { c.PollInterval = "1s" },
		"bad poll":      func(c *Config) { c.PollInterval = "often" },
		"bad settle":    func(c *Config) { c.SettlePolls = -1 },
		"bad api url":   func(c *Config) { c.TraefikAPI.URL = "127.0.0.1:8080/api" },
	}
	for name, mutate := range bad {
		c := good()
		mutate(c)
		if _, err := c.validate(); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestCollectNames(t *testing.T) {
	c := CreateConfig()
	c.Path = "/x.hosts"
	c.Addresses = []string{"10.0.0.1"}
	c.EntryPoints = []string{"internal"}
	c.Domains = []string{"example.com"}
	c.Exclude = []string{"secret.example.com", "*.dev.example.com"}
	s, err := c.validate()
	if err != nil {
		t.Fatal(err)
	}
	routers := []router{
		{Rule: "Host(`b.example.com`)", Provider: "docker", Status: "enabled", EntryPoints: []string{"internal", "external"}},
		{Rule: "Host(`a.example.com`) || Host(`B.example.com`)", Provider: "file", Status: "enabled", EntryPoints: []string{"internal"}},
		{Rule: "Host(`public.example.com`)", Provider: "docker", Status: "enabled", EntryPoints: []string{"external"}},
		{Rule: "Host(`other.example.net`)", Provider: "docker", Status: "enabled", EntryPoints: []string{"internal"}},
		{Rule: "Host(`secret.example.com`)", Provider: "docker", Status: "enabled", EntryPoints: []string{"internal"}},
		{Rule: "Host(`x.dev.example.com`)", Provider: "docker", Status: "enabled", EntryPoints: []string{"internal"}},
		{Rule: "Host(`broken.example.com`)", Provider: "docker", Status: "disabled", EntryPoints: []string{"internal"}},
		{Rule: "Host(`*.example.com`)", Provider: "docker", Status: "enabled", EntryPoints: []string{"internal"}},
		{Rule: "PathPrefix(`/api`)", Provider: "internal", Status: "enabled", EntryPoints: []string{"internal"}},
	}
	got := collectNames(routers, s)
	want := []string{"a.example.com", "b.example.com"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("names = %v, want %v", got, want)
	}

	c.Providers = []string{"file"}
	s, _ = c.validate()
	if got := collectNames(routers, s); !reflect.DeepEqual(got, []string{"a.example.com", "b.example.com"}) {
		t.Errorf("provider filter: names = %v", got)
	}
}

func TestGlobMatch(t *testing.T) {
	tests := []struct {
		pattern, s string
		want       bool
	}{
		{"a.example.com", "a.example.com", true},
		{"a.example.com", "b.example.com", false},
		{"*.example.com", "a.example.com", true},
		{"*.example.com", "a.b.example.com", true},
		{"*.example.com", "example.com", false},
		{"dev-*", "dev-api.example.com", true},
		{"a*b*c", "axxbyyc", true},
		{"a*b*c", "axxcyyb", false},
	}
	for _, tt := range tests {
		if got := globMatch(tt.pattern, tt.s); got != tt.want {
			t.Errorf("globMatch(%q, %q) = %t", tt.pattern, tt.s, got)
		}
	}
}

func TestNextNames(t *testing.T) {
	cur := []string{"a.example.com", "b.example.com"}
	if got := nextNames(cur, []string{"b.example.com", "c.example.com"}, false); !reflect.DeepEqual(got, []string{"a.example.com", "b.example.com", "c.example.com"}) {
		t.Errorf("unsettled: %v", got)
	}
	if got := nextNames(cur, []string{"b.example.com", "c.example.com"}, true); !reflect.DeepEqual(got, []string{"b.example.com", "c.example.com"}) {
		t.Errorf("settled: %v", got)
	}
	if got := nextNames(cur, nil, true); !reflect.DeepEqual(got, cur) {
		t.Errorf("empty list must keep the file: %v", got)
	}
}

func TestRenderAndParse(t *testing.T) {
	out := render("hosts", []string{"a.example.com", "b.example.com"}, []string{"10.0.0.1", "fd00::1"})
	want := "# Written by the Traefik hostsfile plugin (hosts). Changes are overwritten.\n" +
		"10.0.0.1 a.example.com\nfd00::1 a.example.com\n10.0.0.1 b.example.com\nfd00::1 b.example.com\n"
	if out != want {
		t.Errorf("render:\n%s", out)
	}
	if got := parseNames(out); !reflect.DeepEqual(got, []string{"a.example.com", "b.example.com"}) {
		t.Errorf("parse = %v", got)
	}
	if got := parseNames("10.0.0.1 x.example.com y.example.com # comment\n\n# 10.0.0.2 z.example.com\n"); !reflect.DeepEqual(got, []string{"x.example.com", "y.example.com"}) {
		t.Errorf("parse other file = %v", got)
	}
}

func TestWriteFileAtomic(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "x.hosts")
	if err := writeFileAtomic(path, "one\n"); err != nil {
		t.Fatal(err)
	}
	if err := writeFileAtomic(path, "two\n"); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil || string(b) != "two\n" {
		t.Fatalf("content = %q, %v", b, err)
	}
	fi, err := os.Stat(path)
	if err != nil || fi.Mode().Perm() != 0o644 {
		t.Errorf("mode = %v, %v", fi.Mode().Perm(), err)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Errorf("leftover temp files: %d entries", len(entries))
	}
}

// fakeAPI serves /api/http/routers from a list the test can change, in pages
// of two to exercise pagination.
type fakeAPI struct {
	mu      sync.Mutex
	routers []router
	fail    bool
}

func (f *fakeAPI) set(routers []router, fail bool) {
	f.mu.Lock()
	f.routers = routers
	f.fail = fail
	f.mu.Unlock()
}

func (f *fakeAPI) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail || r.URL.Path != "/api/http/routers" {
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
		return
	}
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	if page < 1 {
		page = 1
	}
	start, end := (page-1)*2, page*2
	if start > len(f.routers) {
		start = len(f.routers)
	}
	if end >= len(f.routers) {
		end = len(f.routers)
	} else {
		w.Header().Set("X-Next-Page", strconv.Itoa(page+1))
	}
	_ = json.NewEncoder(w).Encode(f.routers[start:end])
}

func hostRouter(host string) router {
	return router{Rule: "Host(`" + host + "`)", Provider: "docker", Status: "enabled", EntryPoints: []string{"internal"}}
}

func TestProviderTick(t *testing.T) {
	api := &fakeAPI{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { api.serve(w, r) }))
	t.Cleanup(func() { srv.Close() })

	path := filepath.Join(t.TempDir(), "example.hosts")
	c := CreateConfig()
	c.Path = path
	c.Addresses = []string{"10.0.0.1"}
	c.SettlePolls = 2
	c.TraefikAPI.URL = srv.URL + "/api"
	p, err := New(context.Background(), c, "hosts")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	names := func() []string {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return parseNames(string(b))
	}
	tick := func() {
		if err := p.tick(ctx); err != nil {
			t.Fatal(err)
		}
	}

	api.set([]router{hostRouter("a.example.com"), hostRouter("b.example.com"), hostRouter("c.example.com")}, false)
	tick()
	if got := names(); !reflect.DeepEqual(got, []string{"a.example.com", "b.example.com", "c.example.com"}) {
		t.Fatalf("first write (all pages): %v", got)
	}

	// A removal waits for the list to settle; an addition doesn't.
	api.set([]router{hostRouter("a.example.com"), hostRouter("d.example.com")}, false)
	tick()
	if got := names(); !reflect.DeepEqual(got, []string{"a.example.com", "b.example.com", "c.example.com", "d.example.com"}) {
		t.Fatalf("unsettled: %v", got)
	}
	tick()
	if got := names(); !reflect.DeepEqual(got, []string{"a.example.com", "d.example.com"}) {
		t.Fatalf("settled: %v", got)
	}

	// An API failure leaves the file alone, and so does an empty list.
	api.set(nil, true)
	if err := p.tick(ctx); err == nil {
		t.Fatal("expected an API error")
	}
	api.set(nil, false)
	tick()
	tick()
	if got := names(); !reflect.DeepEqual(got, []string{"a.example.com", "d.example.com"}) {
		t.Fatalf("after failure and empty list: %v", got)
	}

	// Dry run doesn't write.
	p.settings.dryRun = true
	api.set([]router{hostRouter("e.example.com")}, false)
	tick()
	if got := names(); !reflect.DeepEqual(got, []string{"a.example.com", "d.example.com"}) {
		t.Fatalf("dry run wrote: %v", got)
	}
}

func TestProviderLifecycle(t *testing.T) {
	api := &fakeAPI{}
	api.set([]router{hostRouter("a.example.com")}, false)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { api.serve(w, r) }))
	t.Cleanup(func() { srv.Close() })

	path := filepath.Join(t.TempDir(), "example.hosts")
	c := CreateConfig()
	c.Path = path
	c.Addresses = []string{"10.0.0.1"}
	c.PollInterval = "2s"
	c.TraefikAPI.URL = srv.URL + "/api"
	p, err := New(context.Background(), c, "hosts")
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Init(); err != nil {
		t.Fatal(err)
	}
	if err := p.Provide(make(chan json.Marshaler, 1)); err != nil {
		t.Fatal(err)
	}
	// The first poll runs at once.
	for i := 0; i < 100; i++ {
		if b, err := os.ReadFile(path); err == nil && strings.Contains(string(b), "a.example.com") {
			break
		}
		sleep(context.Background(), 20*time.Millisecond)
	}
	if err := p.Stop(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(b), "10.0.0.1 a.example.com") {
		t.Fatalf("file = %q, %v", b, err)
	}
}
