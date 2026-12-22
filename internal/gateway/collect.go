package gateway

import (
	"crypto/subtle"
	"net"
	"net/http"
	"strconv"
	"strings"
	"unicode"

	"github.com/linlay/error-hub-server/internal/desktoperrors"
)

func validClaim(s string) bool {
	return len(s) > 0 && len(s) <= 256 && strings.TrimSpace(s) == s && strings.IndexFunc(s, unicode.IsControl) < 0
}

func (h *Hub) allowsCollectorHost(host string) bool {
	if len(h.cfg.AllowedHosts) > 0 {
		for _, allowed := range h.cfg.AllowedHosts {
			if strings.EqualFold(host, allowed) {
				return true
			}
		}
		return false
	}
	if name, port, err := net.SplitHostPort(host); err == nil {
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || n == 0 || net.JoinHostPort(name, port) != host {
			return false
		}
		if name == "::1" {
			return true
		}
		host = name
	}
	return host == "127.0.0.1" || host == "[::1]" || strings.EqualFold(host, "localhost")
}

func (h *Hub) collect(w http.ResponseWriter, r *http.Request) {
	if !h.allowsCollectorHost(r.Host) {
		writeError(w, 403, "Host not allowed")
		return
	}
	var body *desktoperrors.Envelope
	read := func() bool {
		raw, ok := desktopBody(w, r, desktoperrors.MaxBytes)
		if !ok {
			return false
		}
		body = desktoperrors.ParseEnvelope(raw)
		if body == nil {
			desktopErrorsFailure(w, desktoperrors.ErrInvalid)
		}
		return body != nil
	}
	// Named clients need the brand for lookup. Authenticate ID-based requests first.
	if len(r.Header.Values("X-Project-ID")) == 0 && !read() {
		return
	}
	p, status := h.collectorProject(r, body)
	if status != 0 {
		writeError(w, status, "Collector not available")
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
	if p.Kind == "service" {
		if len(auth) != 1 {
			reject()
			return
		}
		scheme, raw, found := strings.Cut(auth[0], " ")
		if !found || !strings.EqualFold(scheme, "Bearer") || raw == "" || strings.ContainsAny(raw, ", \r\n\t") {
			reject()
			return
		}
		if subtle.ConstantTimeCompare(hash(raw), p.digest) != 1 {
			reject()
			return
		}
	} else if len(auth) > 0 {
		desktopErrorsFailure(w, desktoperrors.ErrInvalid)
		return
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
	if body == nil && !read() {
		return
	}
	if p.Brand != body.App.Brand {
		desktopErrorsFailure(w, desktoperrors.ErrInvalid)
		return
	}
	err := g.desktopErrors.Record(r.Context(), body, r.Header.Get(idHeader), now)
	if err != nil {
		desktopErrorsFailure(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
