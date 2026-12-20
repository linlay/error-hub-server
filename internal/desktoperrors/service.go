package desktoperrors

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// Trusted integrations only. No raw headers, request bodies or environment dumps.
type serviceEvent struct {
	SchemaVersion int     `json:"schemaVersion"`
	EventID       string  `json:"eventId"`
	OccurredAt    int64   `json:"occurredAt"`
	Version       string  `json:"version"`
	Platform      string  `json:"platform"`
	InstanceID    string  `json:"instanceId"`
	Module        string  `json:"module"`
	Code          string  `json:"code"`
	Severity      string  `json:"severity"`
	ErrorType     string  `json:"errorType"`
	Message       string  `json:"message"`
	Frames        []Frame `json:"frames"`
}

var (
	identifier  = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$`)
	filePattern = regexp.MustCompile(`^([a-zA-Z0-9_-]+/)*[a-zA-Z0-9_-][a-zA-Z0-9_.-]{0,119}$`)
	secretHint  = regexp.MustCompile(`(?i)(token|secret|passw(or)?d|api[_ -]?key|cookie|authorization|bearer|https?://|sk-|ehs_|@|private key|[a-z0-9_+/=-]{32,})`)
)

func (s *Store) RecordService(ctx context.Context, data []byte, now time.Time) error {
	var e serviceEvent
	if len(data) > MaxBytes || !utf8.Valid(data) || exactObject(data, "schemaVersion eventId occurredAt version platform instanceId module code severity errorType message frames", &e) != nil ||
		e.SchemaVersion != 1 || !idPattern.MatchString(e.EventID) || !idPattern.MatchString(e.InstanceID) ||
		e.OccurredAt <= now.Add(-retention).UnixMilli() || e.OccurredAt > now.Add(5*time.Minute).UnixMilli() ||
		!identifier.MatchString(e.Module) || !identifier.MatchString(e.Platform) || !identifier.MatchString(e.Version) || !identifier.MatchString(e.Code) ||
		!identifier.MatchString(e.ErrorType) || !slices.Contains(severities, e.Severity) || len(e.Frames) > 20 || len(e.Message) > 512 {
		return ErrInvalid
	}
	for _, f := range e.Frames {
		if !filePattern.MatchString(f.File) {
			return ErrInvalid
		}
	}
	if e.Frames == nil {
		e.Frames = []Frame{}
	}
	if secretHint.MatchString(e.Message) || strings.ContainsAny(e.Message, "\r\n\x00") {
		e.Message = "[redacted]"
	}
	return s.save(ctx, Report{DeviceID: e.InstanceID, Event: Event{SchemaVersion: 1, EventID: e.EventID, OccurredAt: min(e.OccurredAt, now.UnixMilli()), Brand: "service", Version: e.Version, Platform: e.Platform, Module: e.Module, Action: "execute", Process: "service", Code: e.Code, Severity: e.Severity, ErrorType: e.ErrorType, Message: e.Message, Frames: e.Frames, Breadcrumbs: []string{}}}, now)
}
