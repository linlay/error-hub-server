package desktoperrors

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

// Trusted integrations only. No raw headers, request bodies or environment dumps.
var (
	identifier  = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$`)
	filePattern = regexp.MustCompile(`^([a-zA-Z0-9_-]+/)*[a-zA-Z0-9_-][a-zA-Z0-9_.-]{0,119}$`)
	secretHint  = regexp.MustCompile(`(?i)(token|secret|passw(or)?d|api[_ -]?key|cookie|authorization|bearer|https?://|sk-|ehs_|@|private key|[a-z0-9_+/=-]{32,})`)
)

func validateService(e *Event) bool {
	if e.Brand != "" || e.Host != "server" || e.Process != "service" || len(e.Breadcrumbs) != 0 ||
		!identifier.MatchString(e.Version) || !identifier.MatchString(e.Module) || !identifier.MatchString(e.Action) ||
		!identifier.MatchString(e.Code) || !identifier.MatchString(e.ErrorType) || !identifier.MatchString(e.BuildID) ||
		!utf8.ValidString(e.Message) || len(e.Message) > 512 {
		return false
	}
	for _, f := range e.Frames {
		if !filePattern.MatchString(f.File) {
			return false
		}
	}
	if secretHint.MatchString(e.Message) || strings.ContainsAny(e.Message, "\r\n\x00") {
		e.Message = "[redacted]"
	}
	e.Brand = "service"
	e.Attribution = "service"
	return true
}
