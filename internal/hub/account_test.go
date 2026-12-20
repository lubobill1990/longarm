package hub

import (
	"encoding/base64"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"longarm/internal/hub/store"
)

// sessHash is the hash of w's session cookie.
func (w *web) sessHash() string {
	w.t.Helper()
	u, _ := url.Parse(w.base)
	for _, c := range w.c.Jar.Cookies(u) {
		if c.Name == sessionCookie {
			return sessionHash(c.Value)
		}
	}
	w.t.Fatal("no session")
	return ""
}

// setCookie puts a cookie into w's jar.
func (w *web) setCookie(name, value string) {
	u, _ := url.Parse(w.base)
	w.c.Jar.SetCookies(u, []*http.Cookie{{Name: name, Value: value, Path: "/"}})
}

// TestAccountDelete: a fresh identity provider's sign-in deletes its own
// account - devices revoked, sign-in mapping and sessions gone; anything
// else is refused or sent to sign in again.
func TestAccountDelete(t *testing.T) {
	g := newFakeIdP(t)
	h := newIdPHub(t, func(a *AuthConfig) {
		a.Google = g.config(googleClient)
		a.Google.Admins = []string{"bob@example.com"}
		a.Review = reviewConfig()
	})
	h.cfg.Site = SiteConfig{Operator: "Example Ltd", ContactEmail: "privacy@example.com"}
	ec := enrollClient(t, h)

	// Not signed in: to the sign-in page, which says whom to ask otherwise.
	alice := newWeb(t, h)
	if resp, _ := alice.nav(accountDeletePath); resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != "/auth/login?next=/account/delete" {
		t.Fatalf("not signed in: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	if _, body := alice.nav("/auth/login?next=/account/delete"); !strings.Contains(body, "Example Ltd") || !strings.Contains(body, "mailto:privacy@example.com") {
		t.Fatalf("chooser: %s", body)
	}

	// alice links a device, then opens the page.
	alice.googleSignIn(g, "1001", "alice@example.com", "/link")
	d, err := startLink(t, ec, linkClient, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	_, confirm := alice.lookup(d.st.UserCode)
	if c, body := alice.decide(confirm, "approve"); c != 200 {
		t.Fatalf("approve: %d %s", c, body)
	}
	r := poll(t, h, ec, d)
	_, page := alice.nav(accountDeletePath)
	for _, want := range []string{"Signed in as <b>alice</b>", "alice@example.com", "device " + r.Name, "audit log", "Example Ltd", `name="confirm"`} {
		if !strings.Contains(page, want) {
			t.Fatalf("page without %q:\n%s", want, page)
		}
	}
	tok := field(t, tokenRE, page)

	// A cross-site post, a wrong confirmation: refused.
	if code, _ := alice.post(accountDeletePath, url.Values{"token": {tok}, "confirm": {"alice"}},
		map[string]string{"Origin": "https://evil.example", "Sec-Fetch-Site": "cross-site"}); code != http.StatusForbidden {
		t.Fatalf("cross-site: %d", code)
	}
	if code, body := alice.post(accountDeletePath, url.Values{"token": {tok}, "confirm": {"Alice"}}, nil); code != http.StatusBadRequest || !strings.Contains(body, "Type your user name") {
		t.Fatalf("wrong confirmation: %d %s", code, body)
	}
	if code, _ := alice.post(accountDeletePath, url.Values{"token": {"1.x"}, "confirm": {"alice"}}, nil); code != http.StatusForbidden {
		t.Fatalf("bad token: %d", code)
	}

	// A sign-in older than 10 minutes: sign in again.
	sh := alice.sessHash()
	old := strconv.FormatInt(time.Now().Add(-11*time.Minute).Unix(), 10)
	var fresh string
	u, _ := url.Parse(alice.base)
	for _, c := range alice.c.Jar.Cookies(u) {
		if c.Name == signInCookie {
			fresh = c.Value
		}
	}
	alice.setCookie(signInCookie, old+"."+base64.RawURLEncoding.EncodeToString(h.linkMAC("longarm-hub sign-in time", sh, old)))
	if resp, _ := alice.nav(accountDeletePath); resp.StatusCode != http.StatusFound {
		t.Fatalf("stale sign-in: %d", resp.StatusCode)
	}
	if code, body := alice.post(accountDeletePath, url.Values{"token": {tok}, "confirm": {"alice"}}, nil); code != http.StatusUnauthorized || !strings.Contains(body, "Sign in again") {
		t.Fatalf("stale sign-in, post: %d %s", code, body)
	}
	alice.setCookie(signInCookie, fresh)

	// Deleted: the device revoked, the mapping and the session gone.
	if code, body := alice.post(accountDeletePath, url.Values{"token": {tok}, "confirm": {"alice"}}, nil); code != 200 || !strings.Contains(body, "Your account alice was deleted") {
		t.Fatalf("delete: %d %s", code, body)
	}
	h.mu.Lock()
	gone, n := h.tenants["alice"] == nil, h.nodes[r.Id]
	h.mu.Unlock()
	if !gone || n == nil || n.rec.State != stateRevoked {
		t.Fatalf("after deletion: tenant gone %v, device %v", gone, n)
	}
	if v, _ := h.store.Meta(entraOIDKey("google:1001")); v != "" {
		t.Fatalf("sign-in mapping left: %q", v)
	}
	if _, err := h.store.GetUser("alice"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("panel account left: %v", err)
	}
	if _, err := h.store.WebSession(sh, time.Now()); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("session left: %v", err)
	}
	if resp, _ := alice.nav("/api/me"); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("/api/me after deletion: %d", resp.StatusCode)
	}
	h.mu.Lock()
	purged := strings.Join(h.purged, ",")
	h.mu.Unlock()
	if purged != "alice" {
		t.Fatalf("purge list: %q", purged)
	}
	rows, _ := h.store.Audit("", "hub", time.Time{}, 20)
	if len(rows) == 0 || rows[0].Method != "users/remove" || rows[0].Who != "self/alice" || rows[0].ActorUser != "alice" {
		t.Fatalf("audit: %+v", rows[0])
	}

	// An admin: refused, even with a form.
	bob := newWeb(t, h)
	bob.googleSignIn(g, "2002", "bob@example.com", accountDeletePath)
	if _, page := bob.nav(accountDeletePath); !strings.Contains(page, "removed by another administrator") || strings.Contains(page, `name="confirm"`) {
		t.Fatalf("admin page: %s", page)
	}
	if code, body := bob.post(accountDeletePath, url.Values{"token": {h.linkFormToken(bob.sessHash(), "account-delete", "bob")}, "confirm": {"bob"}}, nil); code != http.StatusForbidden || !strings.Contains(body, "another administrator") {
		t.Fatalf("admin: %d %s", code, body)
	}

	// The app review sign-in and a password login can't.
	rv := newWeb(t, h)
	if code, _, _ := rv.reviewSignIn(reviewName, reviewPassword); code != http.StatusSeeOther {
		t.Fatalf("review sign-in: %d", code)
	}
	if resp, body := rv.nav(accountDeletePath); resp.StatusCode != http.StatusForbidden || !strings.Contains(body, "review sign-in can&#39;t delete") {
		t.Fatalf("review: %d %s", resp.StatusCode, body)
	}
	pw := newWeb(t, h)
	pw.passwordSignIn(h, "ops", "admin", "")
	if resp, _ := pw.nav(accountDeletePath); resp.StatusCode != http.StatusFound {
		t.Fatalf("password login: %d", resp.StatusCode)
	}
}

// TestAccountDeleteNoSignIn: a hub without an identity provider's sign-in
// says whom to ask.
func TestAccountDeleteNoSignIn(t *testing.T) {
	h := newIdPHub(t, func(*AuthConfig) {})
	resp, body := newWeb(t, h).nav(accountDeletePath)
	if resp.StatusCode != 200 || !strings.Contains(body, "be deleted here") || !strings.Contains(body, "the operator of this hub") || strings.Contains(body, "mailto:") {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
}

func TestPrivacyPage(t *testing.T) {
	h := newIdPHub(t, func(*AuthConfig) {})
	w := newWeb(t, h)
	resp, body := w.nav("/privacy")
	if resp.StatusCode != 200 || resp.Header.Get("Content-Security-Policy") != privacyCSP || strings.Contains(body, "<script") {
		t.Fatalf("privacy: %d %v", resp.StatusCode, resp.Header)
	}
	for _, want := range []string{"Last updated: 20 December 2026", "the operator of this hub", `href="/account/delete"`, "Application Insights", "This phone", "no ads"} {
		if !strings.Contains(body, want) {
			t.Errorf("no %q", want)
		}
	}
	if strings.Contains(body, "mailto:") {
		t.Error("an e-mail line without [site] contact_email")
	}
	h.cfg.Site = SiteConfig{Operator: "Example Ltd", ContactEmail: "privacy@example.com"}
	if _, body := w.nav("/privacy"); !strings.Contains(body, "run by Example Ltd") || !strings.Contains(body, "mailto:privacy@example.com") {
		t.Fatalf("with [site]: %s", body)
	}
}

func TestSiteConfig(t *testing.T) {
	for in, ok := range map[SiteConfig]bool{
		{}: true, {Operator: "Example Ltd", ContactEmail: "privacy@example.com"}: true,
		{ContactEmail: "not an address"}: false, {ContactEmail: `a"@b.c`}: false, {Operator: "a\nb"}: false,
	} {
		if err := in.applyDefaults(); (err == nil) != ok {
			t.Errorf("%+v: %v", in, err)
		}
	}
}
