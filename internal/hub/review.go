package hub

import (
	"crypto/hmac"
	"encoding/base64"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"regexp"
	"strings"
	"time"

	"longarm/internal/pki"
	pb "longarm/proto/longarm/v1"
)

// App review sign-in ([auth.review], docs/security.md "App review
// sign-in"): app stores' reviewers need a user name and a password - no
// second factor, no account of their own at Microsoft, Google, Apple or
// GitHub. Such a session can do one thing: approve /link codes as the
// configured Longarm user, for client devices and owned workers (never an
// admin certificate or an admin worker). It opens no panel and no /api.
//
//	GET  /auth/review  the form
//	POST /auth/review  user name + password -> a review session, then /link

// ReviewConfig is [auth.review]. Off unless user is set.
type ReviewConfig struct {
	// User is the Longarm user the reviewer's devices and workers belong
	// to; the hub creates it at start when it doesn't exist.
	User string `toml:"user"`
	// Username and PasswordHash are what the reviewer types; the hash is
	// the hub's own format (longarm-hub hash-password).
	Username     string `toml:"username"`
	PasswordHash string `toml:"password_hash"`
}

func (c *ReviewConfig) enabled() bool { return c.User != "" }

var reviewUsernameRE = regexp.MustCompile(`^[A-Za-z0-9._@+-]{1,64}$`)

func (c *ReviewConfig) applyDefaults() error {
	c.User, c.Username, c.PasswordHash = strings.TrimSpace(c.User), strings.TrimSpace(c.Username), strings.TrimSpace(c.PasswordHash)
	if c.User == "" {
		if c.Username != "" || c.PasswordHash != "" {
			return errors.New("auth.review: user is required (the Longarm user the reviewer's devices belong to)")
		}
		return nil
	}
	if !pki.ValidUser(c.User) {
		return fmt.Errorf("auth.review: invalid user %q (a-z 0-9 _ -, starting with a letter, at most 17 characters)", c.User)
	}
	if !reviewUsernameRE.MatchString(c.Username) {
		return errors.New("auth.review: username is required (letters, digits and . _ @ + -, at most 64)")
	}
	if !validPasswordHash(c.PasswordHash) {
		return errors.New("auth.review: password_hash must be a hash from longarm-hub hash-password")
	}
	return nil
}

// validPasswordHash: an argon2id hash as hashPassword makes them.
func validPasswordHash(s string) bool {
	parts := strings.Split(s, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false
	}
	var m, t uint32
	var p uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &m, &t, &p); err != nil || m == 0 || t == 0 || p == 0 {
		return false
	}
	salt, err1 := base64.RawStdEncoding.DecodeString(parts[4])
	key, err2 := base64.RawStdEncoding.DecodeString(parts[5])
	return err1 == nil && err2 == nil && len(salt) >= 8 && len(key) >= 16
}

// HashPassword is a password's hash in the hub's format ([auth.review]
// password_hash).
func HashPassword(pw string) string { return hashPassword(pw) }

const (
	reviewMarkCookie = "longarm_hub_review"
	reviewFormCookie = "longarm_hub_review_form"
	// reviewLoginPrefix starts a review session's login (web_sessions.user):
	// never a panel account's name (pki.ValidName has no ':'), so the
	// session can't pass as one, cookies or not.
	reviewLoginPrefix = "review:"
	reviewSessionTTL  = time.Hour
)

func reviewLogin(login string) bool { return strings.HasPrefix(login, reviewLoginPrefix) }

func (h *Hub) reviewOn() bool { return h.cfg.Auth.Review.enabled() }

// ensureReviewUser creates [auth.review]'s user at start, as `longarm admin
// user add` would: no join code, no panel login, not an admin.
func (h *Hub) ensureReviewUser() {
	if !h.reviewOn() {
		return
	}
	name := h.cfg.Auth.Review.User
	h.mu.Lock()
	known := h.tenants[name] != nil
	h.mu.Unlock()
	if known {
		return
	}
	if _, err := h.PutUser("hub/review", &pb.PutUserRequest{Name: name, Create: true}); err != nil {
		h.log.Error("[auth.review]: creating its user failed; the review sign-in can't link devices", "user", name, "err", err)
	}
}

func (h *Hub) reviewRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /auth/review", h.reviewPage)
	mux.HandleFunc("POST /auth/review", h.reviewLogin)
}

// setReviewMark marks a session as the review sign-in's, like
// setEntraMark (its own label: one mark never passes for the other).
func (h *Hub) setReviewMark(w http.ResponseWriter, sessHash string, maxAge int) {
	val := ""
	if maxAge > 0 {
		mac := h.linkMAC("longarm-hub review session", sessHash)
		if mac == nil {
			return
		}
		val = base64.RawURLEncoding.EncodeToString(mac)
	}
	http.SetCookie(w, &http.Cookie{Name: reviewMarkCookie, Value: val, Path: "/", HttpOnly: true,
		Secure: !h.cfg.Web.InsecureCookie, SameSite: http.SameSiteStrictMode, MaxAge: maxAge})
}

func (h *Hub) reviewMarked(r *http.Request, sessHash string) bool {
	c, err := r.Cookie(reviewMarkCookie)
	if err != nil {
		return false
	}
	got, err := base64.RawURLEncoding.DecodeString(c.Value)
	want := h.linkMAC("longarm-hub review session", sessHash)
	return err == nil && want != nil && hmac.Equal(got, want)
}

// reviewApprover is the /link approver of a review session (login: its
// web_sessions user), or nil when it isn't one that may approve now.
func (h *Hub) reviewApprover(r *http.Request, login, sessHash string) *linkApprover {
	rc := &h.cfg.Auth.Review
	if !rc.enabled() || !reviewLogin(login) || login != reviewLoginPrefix+rc.Username || !h.reviewMarked(r, sessHash) {
		return nil
	}
	return &linkApprover{login: login, user: rc.User, review: true, sessHash: sessHash}
}

type reviewView struct {
	Error, Token string
	Others       bool // the hub has other sign-ins (/auth/login)
}

func (h *Hub) renderReview(w http.ResponseWriter, code int, v reviewView) {
	v.Others = h.webSignIn()
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", linkCSP)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	reviewTmpl.Execute(w, v)
}

// reviewForm gives the form a token bound to a cookie of its own: a post
// needs this page, loaded in the same browser.
func (h *Hub) reviewForm(w http.ResponseWriter) string {
	nonce := randomB64(16)
	http.SetCookie(w, &http.Cookie{Name: reviewFormCookie, Value: nonce, Path: "/auth/review", HttpOnly: true,
		Secure: !h.cfg.Web.InsecureCookie, SameSite: http.SameSiteStrictMode, MaxAge: int(linkFormTTL.Seconds())})
	return h.linkFormToken(nonce, "review", "")
}

func (h *Hub) reviewPage(w http.ResponseWriter, r *http.Request) {
	if !h.reviewOn() {
		http.NotFound(w, r)
		return
	}
	h.renderReview(w, http.StatusOK, reviewView{Token: h.reviewForm(w)})
}

func (h *Hub) reviewLogin(w http.ResponseWriter, r *http.Request) {
	if !h.reviewOn() {
		http.NotFound(w, r)
		return
	}
	if !h.sameSitePost(r) {
		h.renderReview(w, http.StatusForbidden, reviewView{Error: "Cross-origin request refused."})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	nonce := ""
	if c, err := r.Cookie(reviewFormCookie); err == nil {
		nonce = c.Value
	}
	if nonce == "" || !h.checkLinkFormToken(r.PostFormValue("token"), nonce, "review", "") {
		h.renderReview(w, http.StatusForbidden, reviewView{Error: "This form expired. Please try again.", Token: h.reviewForm(w)})
		return
	}
	rc := &h.cfg.Auth.Review
	ip := h.clientIP(r)
	name, pass := strings.TrimSpace(r.PostFormValue("username")), r.PostFormValue("password")
	// per address and per user name: a password without a second factor
	if len(name) > 64 || !h.loginLimit.allow(ip) || !h.loginLimit.allow("review/"+name) {
		h.renderReview(w, http.StatusTooManyRequests, reviewView{Error: errTooMany.Error(), Token: h.reviewForm(w)})
		return
	}
	nameOK := constantEqual(name, rc.Username)
	passOK := checkPassword(rc.PasswordHash, pass) // also for a wrong name: the same cost
	if !nameOK || !passOK {
		h.log.Warn("review sign-in refused", "remote", ip)
		h.renderReview(w, http.StatusUnauthorized, reviewView{Error: "Wrong user name or password.", Token: h.reviewForm(w)})
		return
	}
	tok := randomToken()
	if err := h.store.AddWebSession(sessionHash(tok), reviewLoginPrefix+rc.Username, time.Now().Add(reviewSessionTTL)); err != nil {
		h.renderReview(w, http.StatusInternalServerError, reviewView{Error: err.Error()})
		return
	}
	h.setSession(w, tok)
	h.setReviewMark(w, sessionHash(tok), int(reviewSessionTTL.Seconds()))
	if h.idpOn() {
		h.setEntraMark(w, "", -1) // a previous sign-in's, if any
	}
	http.SetCookie(w, &http.Cookie{Name: reviewFormCookie, Value: "", Path: "/auth/review", MaxAge: -1, HttpOnly: true,
		Secure: !h.cfg.Web.InsecureCookie, SameSite: http.SameSiteStrictMode})
	h.log.Info("review sign-in", "user", rc.User, "remote", ip)
	h.auditHub("review/"+rc.Username, "review/panel-login", map[string]any{"user": rc.User, "remote": ip})
	http.Redirect(w, r, "/link", http.StatusSeeOther)
}

var reviewTmpl = template.Must(template.New("review").Parse(`<!doctype html><html><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width"><title>longarm-hub: app review sign-in</title>
<style>body{font:15px system-ui,sans-serif;margin:2em;max-width:30em}.err{color:#b00}input{font-size:1em;padding:4px;width:16em}button{font-size:1em;padding:6px 16px}</style>
</head><body><h1>App review sign-in</h1>
<p>For app store reviewers: this sign-in can only link a device to the review account at <a href="/link">/link</a>.</p>
{{if .Error}}<p class="err">{{.Error}}</p>{{end}}
{{if .Token}}<form method="post" action="/auth/review"><input type="hidden" name="token" value="{{.Token}}">
<p><input name="username" placeholder="user name" autocomplete="username" required autofocus></p>
<p><input name="password" type="password" placeholder="password" autocomplete="current-password" required></p>
<p><button>Sign in</button></p></form>{{end}}
{{if .Others}}<p><a href="/auth/login">Other ways to sign in</a></p>{{end}}
</body></html>`))
