package hub

import (
	_ "embed"
	"errors"
	"html/template"
	"net/http"
	"regexp"
	"strings"
)

// The privacy policy (GET /privacy): a page of its own, no sign-in, no
// script, for app stores and for people deciding whether to use this hub.
// It says what the code does; change it with the code it describes.
// [site] names who runs the hub and how to reach them.

// SiteConfig is [site]: the hub's operator, as /privacy and
// /account/delete name them. Both optional.
type SiteConfig struct {
	Operator     string `toml:"operator"`      // "Example Ltd"; default "the operator of this hub"
	ContactEmail string `toml:"contact_email"` // for privacy questions and deletion requests
}

var contactEmailRE = regexp.MustCompile(`^[^@\s<>"']+@[^@\s<>"']+\.[^@\s<>"']+$`)

func (c *SiteConfig) applyDefaults() error {
	c.Operator, c.ContactEmail = strings.TrimSpace(c.Operator), strings.TrimSpace(c.ContactEmail)
	if len(c.Operator) > 200 || strings.ContainsAny(c.Operator, "\r\n") {
		return errors.New("[site] operator: one line, at most 200 characters")
	}
	if c.ContactEmail != "" && (len(c.ContactEmail) > 254 || !contactEmailRE.MatchString(c.ContactEmail)) {
		return errors.New("[site] contact_email: want an e-mail address")
	}
	return nil
}

// siteView is [site] for the pages.
type siteView struct {
	Operator string // never empty
	Named    bool   // Operator is [site]'s, not the default
	Email    string
}

func (h *Hub) siteView() siteView {
	s := h.cfg.Site
	if s.Operator == "" {
		return siteView{Operator: "the operator of this hub", Email: s.ContactEmail}
	}
	return siteView{Operator: s.Operator, Named: true, Email: s.ContactEmail}
}

const privacyCSP = "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'"

//go:embed privacy.html
var privacyHTML string

var privacyTmpl = template.Must(template.New("privacy").Parse(privacyHTML))

func (h *Hub) privacyPage(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Security-Policy", privacyCSP)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	privacyTmpl.Execute(w, map[string]any{"Site": h.siteView()})
}
