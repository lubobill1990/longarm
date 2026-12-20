package hub

import (
	"crypto/hmac"
	"encoding/base64"
	"html/template"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"longarm/internal/pki"
	pb "longarm/proto/longarm/v1"
)

// Deleting one's own account (docs/security.md "Deleting your account"):
// what `longarm admin user remove <user> --purge` does, by the user, in the
// browser - app stores ask for a way that needs no admin. Only a fresh
// identity provider's sign-in may: a session left open on a shared
// computer, a password login or the app review sign-in can't. An admin is
// removed by another admin.
//
//	GET  /account/delete  what deleting does, and the confirmation form
//	POST /account/delete  the user name typed again -> the user is removed

const (
	accountDeletePath = "/account/delete"
	// signInCookie: when the session's sign-in happened, MAC'd with the
	// session (the store keeps only the expiry, which [web] session_ttl
	// changes)
	signInCookie = "longarm_hub_signin"
	recentSignIn = 10 * time.Minute
)

// setSignInTime records that the session sessHash was signed in now.
func (h *Hub) setSignInTime(w http.ResponseWriter, sessHash string, maxAge int) {
	val := ""
	if maxAge > 0 {
		at := strconv.FormatInt(time.Now().Unix(), 10)
		mac := h.linkMAC("longarm-hub sign-in time", sessHash, at)
		if mac == nil {
			return
		}
		val = at + "." + base64.RawURLEncoding.EncodeToString(mac)
	}
	http.SetCookie(w, &http.Cookie{Name: signInCookie, Value: val, Path: "/", HttpOnly: true,
		Secure: !h.cfg.Web.InsecureCookie, SameSite: http.SameSiteStrictMode, MaxAge: maxAge})
}

// signedInRecently: the session sessHash was signed in within recentSignIn.
func (h *Hub) signedInRecently(r *http.Request, sessHash string) bool {
	c, err := r.Cookie(signInCookie)
	if err != nil {
		return false
	}
	at, mac, ok := strings.Cut(c.Value, ".")
	sec, err := strconv.ParseInt(at, 10, 64)
	if !ok || err != nil {
		return false
	}
	got, err := base64.RawURLEncoding.DecodeString(mac)
	want := h.linkMAC("longarm-hub sign-in time", sessHash, at)
	if err != nil || want == nil || !hmac.Equal(got, want) {
		return false
	}
	age := time.Since(time.Unix(sec, 0))
	return age >= -time.Minute && age <= recentSignIn
}

func (h *Hub) accountRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET "+accountDeletePath, h.accountDeletePage)
	mux.HandleFunc("POST "+accountDeletePath, h.accountDelete)
}

// accountOwner is who is deleting: an identity provider's sign-in.
type accountOwner struct {
	login, user, upn, sessHash string
	admin                      bool
}

// accountSignIn says why r can't delete an account (yet).
type accountSignIn int

const (
	accountOK      accountSignIn = iota
	accountNoLogin               // no session, or not an identity provider's: sign in
	accountStale                 // signed in too long ago: sign in again
	accountReview                // the app review sign-in: never
	accountOther                 // a message for the page (disabled, unknown)
)

func (h *Hub) accountOwnerOf(r *http.Request) (*accountOwner, accountSignIn, string) {
	c, err := r.Cookie(sessionCookie)
	if err != nil || c.Value == "" {
		return nil, accountNoLogin, ""
	}
	a := &accountOwner{sessHash: sessionHash(c.Value)}
	if a.login, err = h.store.WebSession(a.sessHash, time.Now()); err != nil {
		return nil, accountNoLogin, ""
	}
	if reviewLogin(a.login) {
		return nil, accountReview, ""
	}
	u, err := h.store.GetUser(a.login)
	if err != nil || u.Entra == "" || u.Tenant == "" || !h.entraMarked(r, a.sessHash) {
		return nil, accountNoLogin, ""
	}
	if !h.signedInRecently(r, a.sessHash) {
		return nil, accountStale, ""
	}
	a.user = u.Tenant
	idAdmin, _ := h.idpPolicy(identityFromKey(u.Entra))
	a.admin = u.Admin() || idAdmin
	h.mu.Lock()
	t := h.tenants[a.user]
	disabled := h.userDisabledLocked(a.user)
	if t != nil {
		a.upn = t.u.Upn
	}
	h.mu.Unlock()
	switch {
	case t == nil:
		return nil, accountOther, "There is no account " + a.user + " on this hub any more."
	case disabled:
		return nil, accountOther, "The account " + a.user + " is disabled. Ask the operator to delete it."
	}
	return a, accountOK, ""
}

// accountMachines lists the user's devices and own workers (what
// RemoveUser revokes), for the page.
func (h *Hub) accountMachines(user string) []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []string
	for _, n := range h.nodes {
		if n.rec.State == stateRevoked {
			continue
		}
		switch {
		case n.rec.Role == string(pki.RoleWorker) && n.rec.Owner == user:
			out = append(out, "worker "+n.rec.Name)
		case userNodeRole(n.rec.Role) && n.rec.Role != string(pki.RoleWorker) && nodeUser(n.rec) == user:
			out = append(out, "device "+n.rec.Name)
		}
	}
	sort.Strings(out)
	return out
}

type accountView struct {
	User, UPN, Error, Done, Token string
	Machines                      []string
	SignIn                        string // a sign-in link to offer
	Admin                         bool
	NoSignIn                      bool // the hub has no identity provider's sign-in
	Site                          siteView
}

func (h *Hub) renderAccount(w http.ResponseWriter, code int, v accountView) {
	v.Site = h.siteView()
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", linkCSP)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	accountTmpl.Execute(w, v)
}

const accountSignInURL = "/auth/login?next=" + accountDeletePath

// accountRefused answers a request that can't delete (yet).
func (h *Hub) accountRefused(w http.ResponseWriter, r *http.Request, why accountSignIn, msg string) {
	switch why {
	case accountReview:
		h.renderAccount(w, http.StatusForbidden, accountView{Error: "The app review sign-in can't delete an account."})
	case accountOther:
		h.renderAccount(w, http.StatusForbidden, accountView{Error: msg})
	case accountNoLogin, accountStale:
		if r.Method == http.MethodGet {
			w.Header().Set("Cache-Control", "no-store")
			http.Redirect(w, r, accountSignInURL, http.StatusFound)
			return
		}
		h.renderAccount(w, http.StatusUnauthorized, accountView{Error: "Sign in again (within the last 10 minutes) to delete your account.",
			SignIn: accountSignInURL})
	}
}

func (h *Hub) accountDeletePage(w http.ResponseWriter, r *http.Request) {
	if !h.webSignIn() {
		h.renderAccount(w, http.StatusOK, accountView{NoSignIn: true})
		return
	}
	a, why, msg := h.accountOwnerOf(r)
	if a == nil {
		h.accountRefused(w, r, why, msg)
		return
	}
	v := accountView{User: a.user, UPN: a.upn, Admin: a.admin, Machines: h.accountMachines(a.user)}
	if !a.admin {
		v.Token = h.linkFormToken(a.sessHash, "account-delete", a.user)
	}
	h.renderAccount(w, http.StatusOK, v)
}

func (h *Hub) accountDelete(w http.ResponseWriter, r *http.Request) {
	if !h.webSignIn() {
		h.renderAccount(w, http.StatusNotFound, accountView{NoSignIn: true})
		return
	}
	if !h.sameSitePost(r) {
		h.renderAccount(w, http.StatusForbidden, accountView{Error: "Cross-origin request refused."})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	a, why, msg := h.accountOwnerOf(r)
	if a == nil {
		h.accountRefused(w, r, why, msg)
		return
	}
	v := accountView{User: a.user, UPN: a.upn, Machines: h.accountMachines(a.user)}
	if !h.checkLinkFormToken(r.PostFormValue("token"), a.sessHash, "account-delete", a.user) {
		v.Error = "This form expired or was not made for you. Open " + accountDeletePath + " again."
		h.renderAccount(w, http.StatusForbidden, v)
		return
	}
	if a.admin {
		v.Admin, v.Error = true, "An administrator's account is removed by another administrator."
		h.renderAccount(w, http.StatusForbidden, v)
		return
	}
	v.Token = h.linkFormToken(a.sessHash, "account-delete", a.user)
	if strings.TrimSpace(r.PostFormValue("confirm")) != a.user {
		v.Error = "Type your user name, " + a.user + ", to confirm."
		h.renderAccount(w, http.StatusBadRequest, v)
		return
	}
	who := "self/" + a.user
	resp, err := h.RemoveUser(who, &pb.RemoveUserRequest{Name: a.user, Purge: true})
	if err != nil {
		h.log.Warn("account deletion failed", "user", a.user, "err", err)
		v.Error = "Your account could not be deleted: " + errMessage(err)
		h.renderAccount(w, http.StatusInternalServerError, v)
		return
	}
	// RemoveUser deleted the panel account and its sessions; the login of
	// this session too, should it be another name
	if err := h.store.DeleteUserSessions(a.login); err != nil {
		h.log.Warn("account deletion: ending sessions", "user", a.user, "err", err)
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true,
		Secure: !h.cfg.Web.InsecureCookie, SameSite: http.SameSiteStrictMode})
	h.setEntraMark(w, "", -1)
	h.setSignInTime(w, "", -1)
	h.log.Info("account deleted by its user", "user", a.user, "revoked", resp.RevokedCount, "remote", h.clientIP(r))
	h.renderAccount(w, http.StatusOK, accountView{User: a.user, Done: "Your account " + a.user + " was deleted."})
}

var accountTmpl = template.Must(template.New("account").Parse(`<!doctype html><html><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width"><title>longarm-hub: delete your account</title>
<style>body{font:15px system-ui,sans-serif;margin:2em;max-width:42em}.err{color:#b00}.warn{border:1px solid #c80;background:#fff4e0;color:#000;padding:8px 12px}
code,input{font-family:ui-monospace,monospace}input{font-size:1em;padding:4px;width:14em}button{font-size:1em;padding:6px 16px}li{margin:.2em 0}</style>
</head><body><h1>Delete your account</h1>
{{if .Error}}<p class="err">{{.Error}}</p>{{end}}
{{if .SignIn}}<p><a href="{{.SignIn}}">Sign in</a></p>{{end}}
{{if .Done}}<p><b>{{.Done}}</b></p>
<p>Your devices and workers are unlinked. Workers delete your jobs, files and accounts as they next connect. You are signed out.</p>
<p>Signing in to this hub again later makes a new, empty account.</p>
{{else if .NoSignIn}}<p>This hub has no sign-in with an account (Microsoft, Google, Apple, GitHub), so accounts can't be deleted here.</p>
{{else if .User}}<p>Signed in as <b>{{.User}}</b>{{if .UPN}} ({{.UPN}}){{end}}.</p>
{{if .Admin}}<p class="warn">You are an administrator of this hub: an administrator's account is removed by another administrator (<code>longarm admin user remove {{.User}} --purge</code>).</p>
{{else}}<p>Deleting your account:</p>
<ul><li><b>Unlinks every device and worker of yours</b>: their certificates are revoked and they can't reach the hub any more.{{if .Machines}} That is: {{range $i, $m := .Machines}}{{if $i}}, {{end}}<code>{{$m}}</code>{{end}}.{{end}}</li>
<li><b>Removes your jobs, files and accounts on workers</b>: every worker you used kills your jobs and sessions and deletes your data and the user account it made for you, when it next connects to the hub. Your own machines keep what is stored on them: uninstall Longarm there to remove it.</li>
<li><b>Deletes your account</b> and which sign-in ({{if .UPN}}{{.UPN}}{{else}}your account at the identity provider{{end}}) it belongs to, ends your sign-ins, and removes your port links and unused join codes.</li>
<li><b>Keeps the audit log</b>: the hub's record of past actions - sign-ins and the addresses they came from, linked and removed machines, this deletion - stays, for security. So do the records of your removed machines (name, host name, system) and the hub's copy of the jobs your own workers last reported. The hub doesn't delete these by itself; {{.Site.Operator}} keeps them as long as they decide.</li></ul>
<p>This can't be undone. Signing in again later makes a new, empty account.</p>
<form method="post" action="/account/delete"><input type="hidden" name="token" value="{{.Token}}">
<p><label>Type your user name, <code>{{.User}}</code>, to confirm:<br><input name="confirm" autocomplete="off" autocapitalize="none" spellcheck="false" required></label></p>
<p><button>Delete my account</button></p></form>{{end}}{{end}}
{{if not .Done}}<p>Can't sign in any more, or want something else deleted? Ask {{.Site.Operator}}{{with .Site.Email}} at <a href="mailto:{{.}}">{{.}}</a>{{end}}.</p>{{end}}
<p><a href="/privacy">Privacy policy</a></p>
</body></html>`))
