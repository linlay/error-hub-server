package gateway

import (
	"context"
	"errors"
	"hash/maphash"
	"io"
	"mime"
	"net/http"
	"net/netip"
	"net/url"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/linlay/error-hub-server/internal/desktoperrors"
	"github.com/linlay/error-hub-server/internal/errormaps"
)

const desktopErrorPath = "/api/report/errors"

// The global budget bounds the number of keys even with many spoofed sources.
// Never retain an address, share login limits or persist a rate-limit key.
type reportLimiter struct {
	mu     sync.Mutex
	start  time.Time
	seed   maphash.Seed
	counts map[uint64]int
	total  int
}

func (l *reportLimiter) allow(address string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.counts == nil || now.Sub(l.start) >= time.Minute {
		l.start = now
		l.seed = maphash.MakeSeed()
		l.counts = make(map[uint64]int)
		l.total = 0
	}
	key := maphash.String(l.seed, address)
	if l.total >= 600 || l.counts[key] >= 60 {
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

func (s *Gateway) reportDesktopError(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.desktopErrorsAvailable(w) {
		return
	}
	if !s.allowReport(w, r) {
		return
	}
	now := s.reportNow()
	for _, name := range []string{"Authorization", "Proxy-Authorization", "Cookie", "X-Api-Key", "X-Admin-Token", "X-Goog-Api-Key", "X-Device-Id", "Referer"} {
		if len(r.Header.Values(name)) > 0 {
			desktopErrorsFailure(w, desktoperrors.ErrInvalid)
			return
		}
	}
	body, ok := desktopBody(w, r, desktoperrors.MaxBytes)
	if !ok {
		return
	}
	if err := s.desktopErrors.Record(r.Context(), body, now); err != nil {
		desktopErrorsFailure(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Gateway) adminDesktopErrors(w http.ResponseWriter, r *http.Request) {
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
	case id == "":
		response, err = s.desktopErrors.List(r.Context(), q, s.reportNow())
	default:
		var detail *desktoperrors.Detail
		detail, err = s.desktopErrors.Detail(r.Context(), id, q, s.reportNow())
		if err == nil {
			response = s.adminErrorDetail(r.Context(), detail)
		}
	}
	if err != nil {
		desktopErrorsFailure(w, err)
		return
	}
	writeJSON(w, http.StatusOK, response)
}

// Source coordinates exist only in the admin response, never in intake or SQLite.
type adminErrorFrame struct {
	desktoperrors.Frame
	errormaps.Location
}

type adminErrorEvent struct {
	desktoperrors.Event
	Frames []adminErrorFrame `json:"frames"`
}

func (s *Gateway) adminErrorDetail(ctx context.Context, detail *desktoperrors.Detail) any {
	if s.resolveErrorFrames == nil {
		return detail
	}
	// Resolve the whole page once, after the read transaction has closed.
	var frames []errormaps.Frame
	for _, event := range detail.Events {
		var webID string
		if event.WebclientBuildID != nil {
			webID = *event.WebclientBuildID
		}
		for _, frame := range event.Frames {
			frames = append(frames, errormaps.Frame{
				Brand: event.Brand, Version: event.Version, BuildID: event.BuildID,
				Process: event.Process, WebclientBuildID: webID,
				File: frame.File, Line: frame.Line, Column: frame.Column,
			})
		}
	}
	if len(frames) == 0 {
		return detail
	}
	locations := s.resolveErrorFrames(ctx, frames)
	if len(locations) != len(frames) {
		return detail
	}
	events := make([]adminErrorEvent, len(detail.Events))
	for i, event := range detail.Events {
		events[i] = adminErrorEvent{Event: event, Frames: make([]adminErrorFrame, len(event.Frames))}
		for j, frame := range event.Frames {
			events[i].Frames[j] = adminErrorFrame{frame, locations[0]}
			locations = locations[1:]
		}
	}
	return struct {
		Issue  desktoperrors.Issue `json:"issue"`
		Events []adminErrorEvent   `json:"events"`
	}{detail.Issue, events}
}

func (s *Gateway) allowReport(w http.ResponseWriter, r *http.Request) bool {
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
	if !s.reportLimit.allow(address.String(), now) {
		w.Header().Set("Retry-After", "60")
		writeError(w, 429, "Too many reports.")
		return false
	}
	return true
}
