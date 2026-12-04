package hub

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

const githubClient = "Ov23liAbCdEfGhIjKlMn"

// fakeGitHubOAuth is GitHub's OAuth app endpoints and REST API: a code gives an
// access token, the token an account and its e-mail addresses.
type fakeGitHubOAuth struct {
	t   *testing.T
	srv *httptest.Server

	mu       sync.Mutex
	codes    map[string]string // code -> access token
	accounts map[string]githubAccount
	forms    []url.Values
	headers  []http.Header // API requests
}

type githubAccount struct {
	id     int64
	emails []map[string]any
}

func newFakeGitHubOAuth(t *testing.T) *fakeGitHubOAuth {
	t.Helper()
	f := &fakeGitHubOAuth{t: t, codes: map[string]string{}, accounts: map[string]githubAccount{}}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /login/oauth/access_token", func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		f.mu.Lock()
		f.forms = append(f.forms, r.PostForm)
		tok, ok := f.codes[r.PostForm.Get("code")]
		delete(f.codes, r.PostForm.Get("code"))
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if !ok { // GitHub: 200 with an error
			json.NewEncoder(w).Encode(map[string]any{"error": "bad_verification_code", "error_description": "secret stuff"})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"access_token": tok, "token_type": "bearer", "scope": "read:user,user:email"})
	})
	api := func(w http.ResponseWriter, r *http.Request) (githubAccount, bool) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.headers = append(f.headers, r.Header.Clone())
		a, ok := f.accounts[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
		if !ok || r.Header.Get("User-Agent") == "" {
			w.WriteHeader(http.StatusUnauthorized)
		}
		return a, ok
	}
	mux.HandleFunc("GET /api/user", func(w http.ResponseWriter, r *http.Request) {
		if a, ok := api(w, r); ok {
			json.NewEncoder(w).Encode(map[string]any{"id": a.id, "login": "someone"})
		}
	})
	mux.HandleFunc("GET /api/user/emails", func(w http.ResponseWriter, r *http.Request) {
		if a, ok := api(w, r); ok {
			json.NewEncoder(w).Encode(a.emails)
		}
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeGitHubOAuth) config() IdPConfig {
	secret := filepath.Join(f.t.TempDir(), "secret")
	os.WriteFile(secret, []byte("gh-s3cret\n"), 0o600)
	return IdPConfig{ClientID: githubClient, ClientSecretFile: secret, AuthURL: f.srv.URL + "/authorize",
		TokenURL: f.srv.URL + "/login/oauth/access_token", APIURL: f.srv.URL + "/api/"}
}

// TestIdPGitHub: GitHub signs in through its OAuth app flow - no ID token,
// no nonce; the access token reads the account (its numeric ID is the
// subject) and its primary verified e-mail address; the allowed list
// applies; GitHub's "200 with an error" for a bad code is an error.
func TestIdPGitHub(t *testing.T) {
	gh := newFakeGitHubOAuth(t)
	h := newIdPHub(t, func(a *AuthConfig) {
		a.GitHub = gh.config()
		a.GitHub.Allowed = []string{"*@example.com", "sub:4242"}
	})
	base := "http://" + h.Addr("http")
	if code, body := plainGet(t, base+"/auth/info"); code != 200 || !strings.Contains(body, `"id": "github"`) || !strings.Contains(body, `"label": "GitHub"`) {
		t.Fatalf("/auth/info: %d %s", code, body)
	}

	w := newWeb(t, h)
	q := w.idpStart(idpGitHub, "/jobs")
	if q.Get("client_id") != githubClient || q.Get("redirect_uri") != base+"/auth/callback/github" || q.Get("scope") != "read:user user:email" ||
		q.Get("nonce") != "" || q.Get("code_challenge_method") != "S256" || q.Get("state") == "" {
		t.Fatalf("github authorize: %v", q)
	}
	gh.codes["c1"] = "tok-alice"
	gh.accounts["tok-alice"] = githubAccount{id: 1001, emails: []map[string]any{
		{"email": "alice@users.noreply.github.com", "primary": false, "verified": true},
		{"email": "Alice@Example.com", "primary": true, "verified": true},
	}}
	if code, body := w.idpCallback(idpGitHub, q, "c1"); code != 200 || !strings.Contains(body, "Signed in as alice") || !strings.Contains(body, "url=/jobs") {
		t.Fatalf("github callback: %d %s", code, body)
	}
	form := gh.forms[len(gh.forms)-1]
	sum := sha256.Sum256([]byte(form.Get("code_verifier")))
	if form.Get("client_secret") != "gh-s3cret" || form.Get("client_id") != githubClient || base64.RawURLEncoding.EncodeToString(sum[:]) != q.Get("code_challenge") ||
		form.Get("redirect_uri") != base+"/auth/callback/github" {
		t.Fatalf("github token request: %v", form)
	}
	if hd := gh.headers[len(gh.headers)-1]; hd.Get("Authorization") != "Bearer tok-alice" || hd.Get("Accept") != "application/vnd.github+json" {
		t.Fatalf("github API request: %v", hd)
	}
	h.mu.Lock()
	alice := h.tenants["alice"]
	h.mu.Unlock()
	if alice == nil || alice.u.Upn != "alice@example.com" || alice.u.CreatedBy != "github" {
		t.Fatalf("alice: %+v", alice)
	}

	// An unverified primary address doesn't count: outside allowed.
	w2 := newWeb(t, h)
	q = w2.idpStart(idpGitHub, "/")
	gh.codes["c2"] = "tok-eve"
	gh.accounts["tok-eve"] = githubAccount{id: 2002, emails: []map[string]any{{"email": "eve@example.com", "primary": true, "verified": false}}}
	if code, body := w2.idpCallback(idpGitHub, q, "c2"); code != http.StatusForbidden || !strings.Contains(body, "may not sign in") {
		t.Fatalf("unverified address: %d %s", code, body)
	}
	// Allowed by subject, without any address: named after the provider.
	w3 := newWeb(t, h)
	q = w3.idpStart(idpGitHub, "/")
	gh.codes["c3"] = "tok-bot"
	gh.accounts["tok-bot"] = githubAccount{id: 4242}
	if code, body := w3.idpCallback(idpGitHub, q, "c3"); code != 200 || !strings.Contains(body, "Signed in as github") {
		t.Fatalf("by subject: %d %s", code, body)
	}
	// A bad code: GitHub's 200 with an error is refused, its description never shown.
	w4 := newWeb(t, h)
	q = w4.idpStart(idpGitHub, "/")
	if code, body := w4.idpCallback(idpGitHub, q, "unknown"); code != http.StatusBadGateway || !strings.Contains(body, "bad_verification_code") || strings.Contains(body, "secret stuff") {
		t.Fatalf("bad code: %d %s", code, body)
	}
	// A token the API refuses.
	w5 := newWeb(t, h)
	q = w5.idpStart(idpGitHub, "/")
	gh.codes["c5"] = "tok-revoked"
	if code, body := w5.idpCallback(idpGitHub, q, "c5"); code != http.StatusBadGateway || !strings.Contains(body, "could not read your GitHub account") {
		t.Fatalf("refused token: %d %s", code, body)
	}
	// The same account again (another address now): the same user.
	w6 := newWeb(t, h)
	q = w6.idpStart(idpGitHub, "/")
	gh.codes["c6"] = "tok-alice2"
	gh.accounts["tok-alice2"] = githubAccount{id: 1001, emails: []map[string]any{{"email": "alice.new@example.com", "primary": true, "verified": true}}}
	if code, body := w6.idpCallback(idpGitHub, q, "c6"); code != 200 || !strings.Contains(body, "Signed in as alice.") {
		t.Fatalf("github again: %d %s", code, body)
	}
	if id := identityFromKey("github:1001"); id.provider != idpGitHub || id.oid != "1001" {
		t.Fatalf("identityFromKey: %+v", id)
	}
}

func TestIdPGitHubConfig(t *testing.T) {
	secret := filepath.Join(t.TempDir(), "s")
	os.WriteFile(secret, []byte("x"), 0o600)
	for _, c := range []struct {
		name string
		cfg  AuthConfig
		ok   bool
	}{
		{"github", AuthConfig{GitHub: IdPConfig{ClientID: githubClient, ClientSecretFile: secret}}, true},
		{"github without a secret", AuthConfig{GitHub: IdPConfig{ClientID: githubClient}}, false},
		{"github enterprise", AuthConfig{GitHub: IdPConfig{ClientID: githubClient, ClientSecretFile: secret, APIURL: "https://ghe.example.com/api/v3"}}, true},
		{"plain http api", AuthConfig{GitHub: IdPConfig{ClientID: githubClient, ClientSecretFile: secret, APIURL: "http://ghe.example.com/api/v3"}}, false},
	} {
		if err := c.cfg.applyDefaults(); (err == nil) != c.ok {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}
