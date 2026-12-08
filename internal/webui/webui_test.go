package webui

import (
	"io"
	"net/http/httptest"
	"strings"
	"testing"
)

// The index at / and at client routes: the built UI, or without one the
// placeholder saying how to build it.
func TestHandlerIndex(t *testing.T) {
	want := `id="root"`
	if !Built() {
		want = "go run ./build web"
	}
	h := Handler("/api/")
	for _, p := range []string{"/", "/nodes", "/jobs/x"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", p, nil))
		b, _ := io.ReadAll(w.Result().Body)
		if w.Code != 200 || !strings.Contains(string(b), want) || w.Header().Get("Content-Type") != "text/html; charset=utf-8" {
			t.Fatalf("GET %s: %d %q, want %q in it", p, w.Code, b, want)
		}
	}
	for _, p := range []string{"/api/x", "/missing.js"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", p, nil))
		if w.Code != 404 {
			t.Fatalf("GET %s: %d, want 404", p, w.Code)
		}
	}
}
