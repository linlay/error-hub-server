package gateway

import (
	"crypto/subtle"
	"net/http"
	"strings"
	"time"
	"unicode"

	"github.com/golang-jwt/jwt/v5"
	"github.com/linlay/error-hub-server/internal/desktoperrors"
)

type reportClaims struct {
	jwt.RegisteredClaims
	Project string `json:"project_id"`
	Scope   string `json:"scope"`
	Name    string `json:"name"`
}

func validClaim(s string) bool {
	return len(s) > 0 && len(s) <= 256 && strings.TrimSpace(s) == s && strings.IndexFunc(s, unicode.IsControl) < 0
}

// Only dedicated access tokens. No key discovery from untrusted token headers.
func (h *Hub) reporter(raw, project string, now time.Time) (*desktoperrors.Account, int) {
	if h.cfg.SSOPublicKey == nil || h.cfg.SSOIssuer == "" || h.cfg.SSOAudience == "" || len(raw) > 16384 {
		return nil, 401
	}
	var c reportClaims
	token, err := jwt.ParseWithClaims(raw, &c, func(*jwt.Token) (any, error) { return h.cfg.SSOPublicKey, nil },
		jwt.WithValidMethods([]string{"RS256"}), jwt.WithIssuer(h.cfg.SSOIssuer), jwt.WithAudience(h.cfg.SSOAudience),
		jwt.WithExpirationRequired(), jwt.WithIssuedAt(), jwt.WithTimeFunc(func() time.Time { return now }), jwt.WithStrictDecoding())
	if err != nil || !token.Valid || token.Header["typ"] != "at+jwt" || token.Header["crit"] != nil ||
		len(c.Audience) != 1 || !validClaim(c.Subject) || c.IssuedAt == nil || c.ExpiresAt.Sub(c.IssuedAt.Time) > 15*time.Minute {
		return nil, 401
	}
	if c.Project != project || c.Scope != "errors:write" {
		return nil, 403
	}
	if !validClaim(c.Name) {
		c.Name = ""
	}
	return &desktoperrors.Account{Issuer: c.Issuer, Subject: c.Subject, Name: c.Name}, 0
}

func (h *Hub) collect(w http.ResponseWriter, r *http.Request) {
	p, ok := h.lookup(r.Header.Get("X-Project-ID"))
	if len(r.Header.Values("X-Project-ID")) != 1 || !ok || !p.Enabled {
		writeError(w, 404, "Collector not available")
		return
	}
	g := p.gateway
	if !g.desktopErrorsAvailable(w) || !g.allowReport(w, r) {
		return
	}
	now := g.reportNow()
	auth := r.Header.Values("Authorization")
	reject := func() {
		w.Header().Set("WWW-Authenticate", "Bearer")
		writeError(w, 401, "Invalid report credential")
	}
	var account *desktoperrors.Account
	if len(auth) > 0 || p.Kind == "service" {
		if len(auth) != 1 {
			reject()
			return
		}
		scheme, raw, found := strings.Cut(auth[0], " ")
		if !found || !strings.EqualFold(scheme, "Bearer") || raw == "" || strings.ContainsAny(raw, ", \r\n\t") {
			reject()
			return
		}
		if p.Kind == "service" {
			if subtle.ConstantTimeCompare(hash(raw), p.digest) != 1 {
				reject()
				return
			}
		} else {
			var status int
			account, status = h.reporter(raw, p.ID, now)
			if status == 401 {
				reject()
				return
			}
			if status != 0 {
				writeError(w, status, "Report not authorized")
				return
			}
		}
	}
	idHeader, forbidden := "X-Device-ID", "X-Instance-ID"
	if p.Kind == "service" {
		idHeader, forbidden = forbidden, idHeader
	}
	for _, name := range []string{forbidden, "Proxy-Authorization", "Cookie", "X-Api-Key", "X-Admin-Token", "X-Goog-Api-Key", "Referer", "X-User-Id", "X-Username", "X-Email"} {
		if len(r.Header.Values(name)) != 0 {
			desktopErrorsFailure(w, desktoperrors.ErrInvalid)
			return
		}
	}
	if len(r.Header.Values(idHeader)) != 1 {
		desktopErrorsFailure(w, desktoperrors.ErrInvalid)
		return
	}
	body, ok := desktopBody(w, r, desktoperrors.MaxBytes)
	if !ok {
		return
	}
	err := g.desktopErrors.Record(r.Context(), body, r.Header.Get(idHeader), account, now)
	if err == desktoperrors.ErrAuthRequired {
		reject()
		return
	}
	if err != nil {
		desktopErrorsFailure(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
