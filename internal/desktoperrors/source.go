package desktoperrors

import (
	"regexp"
	"slices"
	"strings"
)

// Source is selected from the catalog, never from untrusted event fields.
type Source uint8

const (
	Client Source = iota
	Service
	Platform
	Mobile
	Desktop
	WebClient
)

func ProjectSource(kind, name string) Source {
	if kind == "service" {
		return Service
	}
	switch name {
	case "zenmind-desktop":
		return Desktop
	case "agent-webclient":
		return WebClient
	case "agent-platform":
		return Platform
	case "zenmind-react-app":
		return Mobile
	}
	return Client
}

func (s Source) DesktopSource() bool {
	return s == Desktop || s == WebClient || s == Platform
}

var goFile = regexp.MustCompile("^(internal/([a-zA-Z0-9_]+/)*|cmd/agent-platform/)[a-zA-Z0-9_]+[.]go$")

func (s Source) accept(e *Event) bool {
	if !versionPattern.MatchString(e.Version) || !buildPattern.MatchString(e.BuildID) ||
		len(e.Breadcrumbs) != 0 || e.HostVersion != "" {
		return false
	}
	if s == Mobile {
		if e.Host != "mobile" || e.Process != "react-native" || (e.OS != "android" && e.OS != "ios") ||
			!slices.Contains(errorTypes, e.ErrorType) {
			return false
		}
		for _, f := range e.Frames {
			if f.File != "mobile/"+e.OS+".hbc" || f.Line != 1 {
				return false
			}
		}
		switch e.Module + "/" + e.Action + "/" + e.Code {
		case "startup/startup/LOAD_FAILED", "shell/render/RENDER_FAILED", "shell/execute/UNCAUGHT_EXCEPTION":
			return e.Severity == "fatal"
		case "shell/execute/UNHANDLED_REJECTION", "services/open-database/DATABASE_INIT_FAILED",
			"services/migrate-database/DATABASE_MIGRATION_FAILED":
			return e.Severity == "error"
		}
		return false
	}
	if e.Process != "service" || e.Module != "agent-platform" ||
		e.Host != "desktop" || (e.OS != "darwin" && e.OS != "win32") {
		return false
	}
	for _, f := range e.Frames {
		if len(f.File) > 240 || strings.HasPrefix(f.File, "internal/errorhub/") || !goFile.MatchString(f.File) || strings.HasSuffix(f.File, "_test.go") || f.Column != 1 {
			return false
		}
	}
	switch e.Action + "/" + e.Code + "/" + e.ErrorType {
	case "execute/PANIC/GoPanic":
		return e.Severity == "fatal"
	case "request/PANIC/GoPanic", "run-started/PANIC/GoPanic",
		"persist-run/RUN_PERSIST_FAILED/GoError", "execute/EVENT_BUS_UNAVAILABLE/GoError",
		"execute/RUNTIME_CONTRACT_FAILED/GoError":
		return e.Severity == "error"
	}
	return false
}
