// Package desktoperrors implements the v1 event contract.
package desktoperrors

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	MaxBytes  = 32 << 10
	retention = 30 * 24 * time.Hour
)

var (
	ErrInvalid     = errors.New("invalid desktop error request")
	idPattern      = regexp.MustCompile("^[0-9a-f]{32}$")
	buildPattern   = regexp.MustCompile("^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$")
	versionPattern = regexp.MustCompile(`^[0-9]{1,6}\.[0-9]{1,6}\.[0-9]{1,6}$`)
	// Only bundled entry points and chunks. No source paths, URLs or filenames from a user's filesystem.
	entryPattern = regexp.MustCompile(`^(dist-electron/(main|preload)/([\w-]+/)*[\w-][\w.-]*\.[cm]?js)$`)
	chunkPattern = regexp.MustCompile(`^(dist-renderer/assets/[\w-][\w.-]{0,200})-[\w-]{8}\.js$`)
	webPattern   = regexp.MustCompile(`^(js/(main|[0-9]{1,10}))\.[a-f0-9]{8}(\.chunk)?\.js$`)

	// Limit untrusted client fields to fixed values, even for signed-in users.
	brandID    = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)
	systems    = strings.Fields("darwin win32 linux ios android")
	hosts      = strings.Fields("desktop browser mobile server")
	processes  = strings.Fields("main renderer preload webclient worker service plugin gpu utility native")
	severities = strings.Fields("warning error fatal")
	modules    = strings.Fields(`startup shell identity services agent-platform agent-webclient work-panel
		browser-use plugins marketplace kanban tunnel updates conversation-share pet unknown`)
	actions = strings.Fields(`startup restore shutdown open-window navigate render ipc sign-in refresh-session
		start-service stop-service health-check connect request send-message open-document save-document
		browser-action install uninstall sync check-update download verify-package apply-update share export load-pet unknown`)
	codes = strings.Fields(`UNCAUGHT_EXCEPTION UNHANDLED_REJECTION RENDER_FAILED LOAD_FAILED PROCESS_CRASHED
		PROCESS_KILLED PROCESS_EXITED OUT_OF_MEMORY LAUNCH_FAILED UNRESPONSIVE SERVICE_UNAVAILABLE AUTHENTICATION_FAILED
		PERMISSION_DENIED NETWORK_FAILED UPDATE_CHECKSUM_MISMATCH TIMEOUT OPERATION_FAILED UNKNOWN_ERROR`)
	errorTypes = strings.Fields(`Error TypeError RangeError ReferenceError SyntaxError URIError EvalError
		AggregateError DOMException TimeoutError AbortError`)
	statuses = strings.Fields("open investigating resolved regressed")
)

type Frame struct {
	File   string `json:"file"`
	Line   int32  `json:"line"`
	Column int32  `json:"column"`
}

// Event is the only projection exposed in Admin. Device IDs are input-only.
type Event struct {
	Message     string   `json:"message,omitempty"`
	Attribution string   `json:"attribution"`
	Account     *Account `json:"account,omitempty"`
	EventID     string   `json:"eventId"`
	OccurredAt  int64    `json:"occurredAt"`
	Brand       string   `json:"brand"`
	Version     string   `json:"version"`
	BuildID     string   `json:"buildId"`
	Host        string   `json:"host"`
	HostVersion string   `json:"hostVersion,omitempty"`
	OS          string   `json:"os"`
	Arch        string   `json:"arch"`
	Process     string   `json:"process"`
	Module      string   `json:"module"`
	Action      string   `json:"action"`
	Code        string   `json:"code"`
	Severity    string   `json:"severity"`
	ErrorType   string   `json:"errorType"`
	Frames      []Frame  `json:"frames"`
	Breadcrumbs []string `json:"breadcrumbs"`
}

type Report struct {
	Event
	DeviceID string `json:"-"`
}

// Go's struct decoder accepts duplicate and case-insensitive keys. Check each
// object's keys exactly, including escaped duplicates, before decoding values.
func exactObject(data []byte, fields string, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	if start, err := dec.Token(); err != nil || start != json.Delim('{') {
		return ErrInvalid
	}
	allowed := strings.Fields(fields)
	for dec.More() {
		key, err := dec.Token()
		name, ok := key.(string)
		i := slices.Index(allowed, name)
		if err != nil || !ok || i < 0 {
			return ErrInvalid
		}
		allowed = slices.Delete(allowed, i, i+1)
		var value json.RawMessage
		if dec.Decode(&value) != nil || (name != "userId" && string(value) == "null") {
			return ErrInvalid
		}
	}
	if _, err := dec.Token(); err != nil {
		return ErrInvalid
	}
	if _, err := dec.Token(); err != io.EOF || json.Unmarshal(data, dst) != nil {
		return ErrInvalid
	}
	return nil
}

func (f *Frame) UnmarshalJSON(data []byte) error {
	type plain Frame
	if exactObject(data, "file line column", (*plain)(f)) != nil || f.Line <= 0 || f.Column <= 0 ||
		len(f.File) > 240 || strings.Contains(f.File, "..") {
		return ErrInvalid
	}
	return nil
}

type Account struct {
	Ref     string `json:"ref"`
	Subject string `json:"subject"`
}

type application struct{ Brand, Version, BuildID string }

func (a *application) UnmarshalJSON(data []byte) error {
	type plain application
	return exactObject(data, "brand version buildId", (*plain)(a))
}

var userIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_:-]{0,127}$`)

const envelopeFields = "eventId occurredAt userId app runtime error breadcrumbs"

type Envelope struct {
	EventID     string          `json:"eventId"`
	OccurredAt  int64           `json:"occurredAt"`
	UserID      json.RawMessage `json:"userId"`
	App         application     `json:"app"`
	Runtime     json.RawMessage `json:"runtime"`
	Error       json.RawMessage `json:"error"`
	Breadcrumbs []string        `json:"breadcrumbs"`
}

func ValidBrand(s string) bool { return brandID.MatchString(s) }

func ParseEnvelope(data []byte) *Envelope {
	var body Envelope
	if len(data) > MaxBytes || exactObject(data, envelopeFields, &body) != nil {
		return nil
	}
	return &body
}

func decodeReport(body *Envelope, id string, source Source, now time.Time) (Report, error) {
	service := source == Service
	if body == nil || !idPattern.MatchString(id) ||
		!idPattern.MatchString(body.EventID) || body.OccurredAt <= now.Add(-retention).UnixMilli() || body.OccurredAt > now.Add(5*time.Minute).UnixMilli() ||
		body.Breadcrumbs == nil || len(body.Breadcrumbs) > 20 {
		return Report{}, ErrInvalid
	}
	if len(body.UserID) != 0 && !source.DesktopSource() {
		return Report{}, ErrInvalid
	}
	app := body.App
	var runtime struct{ Host, HostVersion, OS, Arch, Process string }
	var failure struct {
		Severity, Module, Action, Code, Type, Message string
		Frames                                        []Frame
	}
	fields := "severity module action code type frames"
	if source == Service {
		fields += " message"
	}
	if exactObject(body.Runtime, "host hostVersion os arch process", &runtime) != nil ||
		exactObject(body.Error, fields, &failure) != nil || !slices.Contains(hosts, runtime.Host) || !slices.Contains(systems, runtime.OS) ||
		!slices.Contains([]string{"arm64", "x64", "amd64", "unknown"}, runtime.Arch) ||
		(runtime.HostVersion != "" && !versionPattern.MatchString(runtime.HostVersion)) ||
		!slices.Contains(severities, failure.Severity) || failure.Frames == nil || len(failure.Frames) > 20 {
		return Report{}, ErrInvalid
	}
	r := Report{
		DeviceID: id,
		Event: Event{
			EventID: body.EventID, OccurredAt: min(body.OccurredAt, now.UnixMilli()),
			Brand: app.Brand, Version: app.Version, BuildID: app.BuildID,
			Host: runtime.Host, HostVersion: runtime.HostVersion, OS: runtime.OS,
			Arch: runtime.Arch, Process: runtime.Process,
			Module: failure.Module, Action: failure.Action, Code: failure.Code,
			Severity: failure.Severity, ErrorType: failure.Type, Message: failure.Message,
			Frames: failure.Frames, Breadcrumbs: body.Breadcrumbs,
		},
	}
	if !service && !ValidBrand(r.Brand) {
		return Report{}, ErrInvalid
	}
	if service {
		if !validateService(&r.Event) {
			return Report{}, ErrInvalid
		}
		return r, nil
	}
	r.Attribution = "anonymous"
	// Client-supplied diagnostics never establish an authenticated identity.
	var userID string
	if r.Brand == "zenmind" && r.Host == "desktop" && json.Unmarshal(body.UserID, &userID) == nil &&
		userID != "app" && userIDPattern.MatchString(userID) {
		r.Attribution = "associated"
		r.Account = &Account{Subject: userID}
	}
	if source == Mobile || source == Platform {
		if !source.accept(&r.Event) {
			return Report{}, ErrInvalid
		}
		return r, nil
	}
	if source.DesktopSource() && r.Host != "desktop" || (source == Desktop && r.Process == "webclient") || (source == WebClient && (r.Process != "webclient" || r.Module != "agent-webclient")) {
		return Report{}, ErrInvalid
	}
	if r.Host == "server" || !versionPattern.MatchString(r.Version) ||
		(r.BuildID != "unknown" && !buildPattern.MatchString(r.BuildID)) ||
		!slices.Contains(processes, r.Process) || !slices.Contains(modules, r.Module) ||
		!slices.Contains(actions, r.Action) || !slices.Contains(codes, r.Code) ||
		!slices.Contains(errorTypes, r.ErrorType) {
		return Report{}, ErrInvalid
	}
	for _, frame := range r.Frames {
		isWeb := webPattern.MatchString(frame.File)
		if !isWeb && !entryPattern.MatchString(frame.File) && !chunkPattern.MatchString(frame.File) {
			return Report{}, ErrInvalid
		}
		if isWeb != (r.Process == "webclient") || (isWeb && r.BuildID == "unknown") {
			return Report{}, ErrInvalid
		}
	}
	for _, action := range r.Breadcrumbs {
		if !slices.Contains(actions, action) {
			return Report{}, ErrInvalid
		}
	}
	return r, nil
}

func (e Event) issueID(source Source) string {
	key := strings.Join([]string{e.Brand, e.Process, e.Module, e.Action, e.Code}, "|")
	if source == Mobile {
		key += "|" + e.OS
		if !strings.HasPrefix(e.Code, "DATABASE_") {
			key += "|" + e.BuildID
		}
	}
	// Only known business failures have a stable identity across call sites.
	switch {
	case source == Platform && e.Code != "PANIC":
	case source == Mobile && strings.HasPrefix(e.Code, "DATABASE_"):
	case source == Service:
		key += "|" + e.ErrorType
	case slices.Contains([]string{"UPDATE_CHECKSUM_MISMATCH", "SERVICE_UNAVAILABLE", "AUTHENTICATION_FAILED", "PERMISSION_DENIED"}, e.Code):
	default:
		var top Frame
		if len(e.Frames) != 0 {
			top = e.Frames[0]

			// Ignore content hashes while keeping the chunk identity and coordinates.
			top.File = chunkPattern.ReplaceAllString(top.File, "$1")
			top.File = webPattern.ReplaceAllString(top.File, "$1")
		}
		key += fmt.Sprintf("|%s|%s|%d|%d", e.ErrorType, top.File, top.Line, top.Column)
	}
	digest := sha256.Sum256([]byte(key))
	return hex.EncodeToString(digest[:16])
}

func DecodeStatus(data []byte) (string, error) {
	var input struct {
		Status string `json:"status"`
	}
	if exactObject(data, "status", &input) != nil || !slices.Contains(statuses, input.Status) || input.Status == "regressed" {
		return "", ErrInvalid
	}
	return input.Status, nil
}
