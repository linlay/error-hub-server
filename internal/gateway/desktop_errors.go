package gateway

import (
	"database/sql"
	"errors"
	"hash/maphash"
	"io"
	"mime"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/linlay/error-hub-server/internal/modules/errors/desktoperrors"
	"github.com/linlay/error-hub-server/internal/modules/profile"
)

// The global budget bounds the number of keys even with many spoofed sources.
// Never retain an address, share login limits or persist a rate-limit key.
type reportLimiter struct {
	mu     sync.Mutex
	start  time.Time
	seed   maphash.Seed
	counts map[uint64]int
	total  int
}

func (l *reportLimiter) allow(address string, now time.Time, perProject, perSource int) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.counts == nil || now.Sub(l.start) >= time.Minute {
		l.start = now
		l.seed = maphash.MakeSeed()
		l.counts = make(map[uint64]int)
		l.total = 0
	}
	key := maphash.String(l.seed, address)
	if l.total >= perProject || l.counts[key] >= perSource {
		return false
	}
	l.total++
	l.counts[key]++
	return true
}

func (s *Gateway) desktopErrorsAvailable(w http.ResponseWriter) bool {
	if s.desktopErrors == nil {
		desktopErrorsFailure(w, nil)
		return false
	}
	return true
}

func desktopErrorsFailure(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, desktoperrors.ErrInvalid):
		writeError(w, 400, "Invalid desktop error request.")
	case errors.Is(err, desktoperrors.ErrNotFound):
		writeError(w, 404, "Desktop error not found.")
	default:
		writeError(w, 503, "Error storage is unavailable.")
	}
}

func desktopBody(w http.ResponseWriter, r *http.Request, limit int64) ([]byte, bool) {
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" || r.Header.Get("Content-Encoding") != "" {
		writeError(w, 415, "An uncompressed JSON object is required.")
		return nil, false
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		writeError(w, 413, "Request body too large.")
		return nil, false
	}
	if err != nil || r.URL.RawQuery != "" {
		desktopErrorsFailure(w, desktoperrors.ErrInvalid)
		return nil, false
	}
	return data, true
}

func (s *Gateway) adminDesktopErrors(w http.ResponseWriter, r *http.Request, reader *sql.DB, project string, client, admin bool) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodPut {
		if err := http.NewCrossOriginProtection().Check(r); err != nil {
			writeError(w, http.StatusForbidden, "cross-origin request")
			return
		}
	}
	if !s.desktopErrorsAvailable(w) {
		return
	}
	if len(r.URL.RawQuery) > 1024 {
		desktopErrorsFailure(w, desktoperrors.ErrInvalid)
		return
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		desktopErrorsFailure(w, desktoperrors.ErrInvalid)
		return
	}
	id := chi.URLParam(r, "id")
	accounts := chi.RouteContext(r.Context()).RoutePattern() == "/admin/issues/{id}/accounts"
	if (accounts || q.Has("accountRef")) && (!admin || !client) {
		writeError(w, 403, "Account access denied")
		return
	}
	var response any
	switch {
	case r.Method == http.MethodPut:
		body, ok := desktopBody(w, r, 256)
		if !ok {
			return
		}
		var status string
		status, err = s.desktopErrors.ChangeStatus(r.Context(), id, body, s.reportNow(), current(r).Username)
		response = map[string]string{"status": status}
	case accounts:
		response, err = s.desktopErrors.Accounts(r.Context(), id, q, s.reportNow())
	case id == "":
		response, err = s.desktopErrors.List(r.Context(), q, s.reportNow())
	default:
		var detail *desktoperrors.Detail
		detail, err = s.desktopErrors.Detail(r.Context(), id, q, s.reportNow(), admin && client)
		if err == nil {
			var refs []string
			for _, e := range detail.Events {
				if e.DeviceRef != "" && !slices.Contains(refs, e.DeviceRef) {
					refs = append(refs, e.DeviceRef)
				}
			}
			if project == "webclient" || project == "platform" {
				project = "desktop"
			}
			if profiles, lerr := profile.Lookup(r.Context(), reader, project, refs); lerr == nil {
				for i := range detail.Events {
					if snap, ok := profiles[detail.Events[i].DeviceRef]; ok {
						detail.Events[i].OSVersion, detail.Events[i].Hardware = snap.OSVersion, snap.Hardware
					}
				}
			}
			response = detail
		}
	}
	if err != nil {
		desktopErrorsFailure(w, err)
		return
	}
	writeJSON(w, http.StatusOK, response)
}

func (s *Gateway) allowReport(w http.ResponseWriter, r *http.Request) bool {
	return s.allowIntake(w, r, &s.reportLimit, 600, 60)
}
func (s *Gateway) allowIntake(w http.ResponseWriter, r *http.Request, limiter *reportLimiter, perProject, perSource int) bool {
	// Trust only the configured last hop.
	peer, _ := netip.ParseAddrPort(r.RemoteAddr)
	address := peer.Addr().Unmap()
	for _, raw := range s.proxies {
		if prefix, err := netip.ParsePrefix(raw); err == nil && prefix.Contains(address) {
			if ip, err := netip.ParseAddr(r.Header.Get("X-Real-IP")); err == nil {
				address = ip.Unmap()
			}
			break
		}
	}
	now := s.reportNow()
	if !limiter.allow(address.String(), now, perProject, perSource) {
		w.Header().Set("Retry-After", "60")
		writeError(w, 429, "Too many reports.")
		return false
	}
	return true
}
