package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// checkWeb passes a Vite build only: index.html there, not empty, loading
// files from assets/ that exist.
func TestCheckWeb(t *testing.T) {
	index := `<!doctype html>
<link rel="icon" href="/favicon.png">
<link rel="preconnect" href="https://fonts.example.com">
<script type="module" crossorigin src="/assets/index-a1.js"></script>
<link rel="stylesheet" href="./assets/index-b2.css?v=1">
<div id="root"></div>`
	files := map[string]string{"index.html": index, "favicon.png": "png", "assets/index-a1.js": "js", "assets/index-b2.css": "css", placeholder: "placeholder"}
	for _, c := range []struct {
		name    string
		drop    string            // a file of the build missing
		replace map[string]string // files replaced
		err     string            // "" = passes
	}{
		{name: "built"},
		{name: "empty dist", replace: map[string]string{}, err: "no index.html"},
		{name: "only the placeholder", replace: map[string]string{placeholder: "placeholder"}, err: "no index.html"},
		{name: "empty index.html", replace: map[string]string{"index.html": " \n"}, err: "empty"},
		{name: "no assets", replace: map[string]string{"index.html": `<html><p>hello</p></html>`}, err: "loads nothing from assets/"},
		{name: "script missing", drop: "assets/index-a1.js", err: "/assets/index-a1.js, which is missing"},
		{name: "stylesheet missing", drop: "assets/index-b2.css", err: "./assets/index-b2.css?v=1, which is missing"},
		{name: "favicon missing", drop: "favicon.png", err: "/favicon.png, which is missing"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			fs := files
			if c.replace != nil {
				fs = c.replace
			}
			for name, s := range fs {
				if name == c.drop {
					continue
				}
				p := filepath.Join(dir, filepath.FromSlash(name))
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			err := checkWeb(dir)
			switch {
			case c.err == "" && err != nil:
				t.Fatalf("checkWeb: %v, want ok", err)
			case c.err != "" && (err == nil || !strings.Contains(err.Error(), c.err)):
				t.Fatalf("checkWeb: %v, want an error with %q", err, c.err)
			}
		})
	}
}
