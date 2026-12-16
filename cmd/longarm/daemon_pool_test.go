package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// The tray's rename and labels (POST /v1/workers/{name}/rename, /labels):
// a request that can't succeed is refused before the hub is asked.
func TestWorkerEditHTTPValidates(t *testing.T) {
	d := &daemon{}
	mux := http.NewServeMux()
	d.poolGateway(mux)
	hs := httptest.NewServer(mux)
	defer hs.Close()
	for _, c := range []struct{ path, body string }{
		{"/v1/workers/w1/rename", `{}`},
		{"/v1/workers/w1/rename", `{"new_name": ""}`},
		{"/v1/workers/w1/rename", `not json`},
		{"/v1/workers/w1/labels", `{"labels": {"bad key": "x"}}`},
		{"/v1/workers/w1/labels", `{"labels": {"pool": "a b"}}`},
	} {
		var e map[string]any
		if code := call(t, "POST", hs.URL+c.path, c.body, &e); code != http.StatusBadRequest || e["error"] == "" {
			t.Errorf("%s %s: %d %v, want 400 with an error", c.path, c.body, code, e)
		}
	}
}
