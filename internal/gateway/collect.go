package gateway

import (
	"net"
	"net/http"
	"strconv"
	"strings"

	"github.com/linlay/error-hub-server/internal/desktoperrors"
)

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
	ids := r.Header.Values("X-Project-ID")
	if len(ids) != 1 || ids[0] == "" || strings.Contains(ids[0], ",") {
		desktopErrorsFailure(w, desktoperrors.ErrInvalid)
		return
	}
	p, ok := h.lookup(ids[0])
	if !ok || !p.Enabled {
		writeError(w, 404, "Collector not available")
		return
	}
	g := p.gateway
	if !g.desktopErrorsAvailable(w) || !g.allowReport(w, r) {
		return
	}
	for _, name := range []string{"X-Project-Name", "X-Environment", "X-Instance-ID", "Authorization", "Proxy-Authorization", "Cookie", "X-Api-Key", "X-Admin-Token", "X-Goog-Api-Key", "Referer", "X-User-Id", "X-Username", "X-Email"} {
		if len(r.Header.Values(name)) != 0 {
			desktopErrorsFailure(w, desktoperrors.ErrInvalid)
			return
		}
	}
	if len(r.Header.Values("X-Device-ID")) != 1 {
		desktopErrorsFailure(w, desktoperrors.ErrInvalid)
		return
	}
	raw, ok := desktopBody(w, r, desktoperrors.MaxBytes)
	if !ok {
		return
	}
	err := g.desktopErrors.Record(r.Context(), desktoperrors.ParseEnvelope(raw), r.Header.Get("X-Device-ID"), g.reportNow())
	if err != nil {
		desktopErrorsFailure(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
