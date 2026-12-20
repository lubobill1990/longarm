package hub

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"longarm/internal/pki"
	pb "longarm/proto/longarm/v1"
)

const (
	reviewUser     = "appreview"
	reviewName     = "reviewer@example.com"
	reviewPassword = "a long review password"
)

func reviewConfig() ReviewConfig {
	return ReviewConfig{User: reviewUser, Username: reviewName, PasswordHash: hashPassword(reviewPassword)}
}

// reviewSignIn posts the review form; it returns the answer.
func (w *web) reviewSignIn(name, password string) (int, string, string) {
	w.t.Helper()
	_, page := w.nav("/auth/review")
	resp, body := w.do("POST", "/auth/review", strings.NewReader(url.Values{"token": {field(w.t, tokenRE, page)},
		"username": {name}, "password": {password}}.Encode()),
		map[string]string{"Origin": w.base, "Sec-Fetch-Site": "same-origin", "Content-Type": "application/x-www-form-urlencoded"})
	return resp.StatusCode, resp.Header.Get("Location"), body
}

func TestReviewConfig(t *testing.T) {
	ok := reviewConfig()
	for _, tt := range []struct {
		name string
		mut  func(*ReviewConfig)
		err  string
	}{
		{"off", func(c *ReviewConfig) { *c = ReviewConfig{} }, ""},
		{"on", func(*ReviewConfig) {}, ""},
		{"no user", func(c *ReviewConfig) { c.User = "" }, "user is required"},
		{"bad user", func(c *ReviewConfig) { c.User = "App Review" }, "invalid user"},
		{"no username", func(c *ReviewConfig) { c.Username = "" }, "username is required"},
		{"username with a space", func(c *ReviewConfig) { c.Username = "app review" }, "username is required"},
		{"plain password", func(c *ReviewConfig) { c.PasswordHash = reviewPassword }, "password_hash"},
		{"no hash", func(c *ReviewConfig) { c.PasswordHash = "" }, "password_hash"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := ok
			tt.mut(&c)
			err := c.applyDefaults()
			if (err == nil) != (tt.err == "") || err != nil && !strings.Contains(err.Error(), tt.err) {
				t.Fatalf("err %v, want %q", err, tt.err)
			}
		})
	}
}

// TestReviewSignIn: [auth.review]'s user exists from the start; its sign-in
// approves /link codes as that user (never as an admin, never an admin
// worker), and opens nothing else.
func TestReviewSignIn(t *testing.T) {
	g := newFakeIdP(t)
	h := newIdPHub(t, func(a *AuthConfig) { a.Google, a.Review = g.config(googleClient), reviewConfig() })
	h.mu.Lock()
	known := h.tenants[reviewUser] != nil
	h.mu.Unlock()
	if !known {
		t.Fatal("the review user was not created at start")
	}
	ec := enrollClient(t, h)

	// The sign-in pages offer it: the chooser (shown for one provider too).
	if _, body := newWeb(t, h).nav("/auth/login?next=/link"); !strings.Contains(body, `href="/auth/review"`) || !strings.Contains(body, "Google") {
		t.Fatalf("chooser: %s", body)
	}

	rv := newWeb(t, h)
	for _, bad := range [][2]string{{reviewName, "wrong password!"}, {"someone@example.com", reviewPassword}, {strings.ToUpper(reviewName), reviewPassword}} {
		if code, _, body := rv.reviewSignIn(bad[0], bad[1]); code != http.StatusUnauthorized || !strings.Contains(body, "Wrong user name or password") {
			t.Fatalf("%v: %d %s", bad, code, body)
		}
	}
	// a cross-site post, and a post without the form's cookie, are refused
	if code, _ := rv.post("/auth/review", url.Values{"username": {reviewName}, "password": {reviewPassword}},
		map[string]string{"Origin": "https://evil.example", "Sec-Fetch-Site": "cross-site"}); code != http.StatusForbidden {
		t.Fatalf("cross-site: %d", code)
	}
	if code, _ := newWeb(t, h).post("/auth/review", url.Values{"token": {h.linkFormToken("x", "review", "")},
		"username": {reviewName}, "password": {reviewPassword}}, nil); code != http.StatusForbidden {
		t.Fatalf("no form cookie: %d", code)
	}
	if code, loc, body := rv.reviewSignIn(reviewName, reviewPassword); code != http.StatusSeeOther || loc != "/link" {
		t.Fatalf("sign-in: %d %s %s", code, loc, body)
	}

	// Nothing of the panel: /api, /status.
	for _, p := range []string{"/api/me", "/api/nodes", "/api/jobs"} {
		if resp, _ := rv.nav(p); resp.StatusCode != http.StatusForbidden {
			t.Fatalf("%s with a review session: %d", p, resp.StatusCode)
		}
	}
	if _, body := rv.nav("/status"); !strings.Contains(body, `action="/login"`) {
		t.Fatalf("/status with a review session: %s", body)
	}
	if code, _ := rv.post("/api/logout", nil, map[string]string{"Content-Type": "application/json"}); code != http.StatusForbidden {
		t.Fatalf("/api/logout: %d", code)
	}

	// A client device: the review user's, not an admin's.
	d, err := startLink(t, ec, linkClient, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	code, confirm := rv.lookup(d.st.UserCode)
	if code != 200 || strings.Contains(confirm, "administrator") {
		t.Fatalf("confirmation: %d %s", code, confirm)
	}
	if c, body := rv.decide(confirm, "approve"); c != 200 || !strings.Contains(body, "signed in as "+reviewUser+" (client)") {
		t.Fatalf("approve: %d %s", c, body)
	}
	if r := poll(t, h, ec, d); r.State != linkApproved {
		t.Fatalf("poll: %v", r)
	} else if id, _ := identityOf(t, r); id.User != reviewUser || id.Role != pki.RoleClient {
		t.Fatalf("identity: %v", id)
	}
	rows, _ := h.store.Audit("", "hub", time.Time{}, 50)
	var whos []string
	for _, row := range rows {
		if row.Method == "link/approve" || row.Method == "review/panel-login" {
			whos = append(whos, row.Method+"="+row.Who)
		}
	}
	if w := strings.Join(whos, " "); !strings.Contains(w, "link/approve=review/"+reviewName) || !strings.Contains(w, "review/panel-login=review/"+reviewName) {
		t.Fatalf("audit: %s", w)
	}

	// An admin worker: refused.
	da, err := startLink(t, ec, linkAdmin, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if code, body := rv.lookup(da.st.UserCode); code != http.StatusForbidden || !strings.Contains(body, "link an admin worker") {
		t.Fatalf("admin worker: %d %s", code, body)
	}
	h.pair.mu.Lock()
	l := h.pair.byCode[strings.ReplaceAll(da.st.UserCode, "-", "")]
	h.pair.mu.Unlock()
	if _, err := h.approveLink(&linkApprover{login: reviewLoginPrefix + reviewName, user: reviewUser, review: true}, l); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("approving an admin worker: %v", err)
	}

	// A disabled review user approves nothing.
	if _, err := h.PutUser("test", &pb.PutUserRequest{Name: reviewUser, SetDisabled: true, Disabled: true}); err != nil {
		t.Fatal(err)
	}
	d2, err := startLink(t, ec, linkWorker, "rw", nil)
	if err != nil {
		t.Fatal(err)
	}
	_, confirm = rv.lookup(d2.st.UserCode)
	if c, body := rv.decide(confirm, "approve"); c != http.StatusConflict || !strings.Contains(body, "disabled or unknown") {
		t.Fatalf("disabled: %d %s", c, body)
	}
}

func TestReviewRateLimit(t *testing.T) {
	h := newIdPHub(t, func(a *AuthConfig) { a.Review = reviewConfig() })
	// per user name: other addresses' guesses count too
	h.loginLimit = newGuessLimiter(0.0001, 3)
	for range 3 {
		h.loginLimit.allow("review/" + reviewName)
	}
	rv := newWeb(t, h)
	if code, _, body := rv.reviewSignIn(reviewName, reviewPassword); code != http.StatusTooManyRequests {
		t.Fatalf("user name limit: %d %s", code, body)
	}
	// per address
	h.loginLimit = newGuessLimiter(0.0001, 2)
	codes := []int{}
	for range 3 {
		code, _, _ := rv.reviewSignIn("nobody", "wrong password!")
		codes = append(codes, code)
	}
	if codes[0] != http.StatusUnauthorized || codes[2] != http.StatusTooManyRequests {
		t.Fatalf("address limit: %v", codes)
	}
	// no identity provider: the /link page offers the review sign-in
	if _, body := newWeb(t, h).nav("/link"); !strings.Contains(body, `href="/auth/review"`) {
		t.Fatalf("/link: %s", body)
	}
}

// TestReviewOff: without [auth.review] there is no such sign-in.
func TestReviewOff(t *testing.T) {
	g := newFakeIdP(t)
	h := newIdPHub(t, func(a *AuthConfig) { a.Google, a.Microsoft = g.config(googleClient), g.config(msaClient) })
	w := newWeb(t, h)
	if resp, _ := w.nav("/auth/review"); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("GET /auth/review: %d", resp.StatusCode)
	}
	if code, _ := w.post("/auth/review", url.Values{"username": {"x"}, "password": {"y"}}, nil); code != http.StatusNotFound {
		t.Fatalf("POST /auth/review: %d", code)
	}
	if _, body := w.nav("/auth/login?next=/link"); !strings.Contains(body, "Google") || strings.Contains(body, "/auth/review") {
		t.Fatalf("chooser: %s", body)
	}
	// one provider and no review sign-in: straight to it, as before
	h1 := newIdPHub(t, func(a *AuthConfig) { a.Google = g.config(googleClient) })
	if resp, _ := newWeb(t, h1).nav("/auth/login?next=/link"); resp.StatusCode != http.StatusFound {
		t.Fatalf("one provider: %d", resp.StatusCode)
	}
	// a session login named like a review one is no approver without the config
	if a := h.reviewApprover(&http.Request{}, reviewLoginPrefix+reviewName, "x"); a != nil {
		t.Fatalf("approver: %v", a)
	}
}
