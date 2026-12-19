package sites

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseCaddyConfigWithObjectHeaders(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "caddy-headers-object.json"))
	if err != nil {
		t.Fatal(err)
	}
	list, warnings, err := ParseCaddyConfig(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 0 {
		t.Fatalf("unexpected warnings: %v", warnings)
	}
	if len(list) != 2 {
		t.Fatalf("expected 2 sites, got %d: %+v", len(list), list)
	}
	byHost := map[string]Site{}
	for _, site := range list {
		byHost[site.Hostname] = site
	}
	app := byHost["app.example.com"]
	if app.Kind != "reverse_proxy" {
		t.Fatalf("expected reverse_proxy, got %+v", app)
	}
	if len(app.Upstreams) != 1 || app.Upstreams[0] != "127.0.0.1:8080" {
		t.Fatalf("unexpected upstreams: %v", app.Upstreams)
	}
	legacy := byHost["legacy.example.com"]
	if legacy.Kind != "redirect" {
		t.Fatalf("expected redirect, got %+v", legacy)
	}
}
