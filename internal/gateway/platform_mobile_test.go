package gateway

import (
	"net/http"
	"strings"
	"testing"

	"github.com/linlay/error-hub-server/internal/desktoperrors"
)

func TestPlatformMobileIntake(t *testing.T) {
	f := newErrorFixture(t)
	for _, name := range []string{"platform", "mobile"} {
		t.Run(name, func(t *testing.T) {
			r := f.sample
			r.Breadcrumbs = []string{}
			r.Severity = "fatal"
			r.Frames = []desktoperrors.Frame{{File: "internal/runtime/runexec/native.go", Line: 123, Column: 1}}
			r.Process, r.Module, r.Action, r.Code, r.ErrorType = "service", "agent-platform", "execute", "PANIC", "GoPanic"
			if name == "mobile" {
				r.Host, r.OS, r.Process = "mobile", "android", "react-native"
				r.Module, r.Action, r.Code, r.ErrorType = "shell", "render", "RENDER_FAILED", "TypeError"
				r.Frames[0] = desktoperrors.Frame{File: "mobile/android.hbc", Line: 1, Column: 42}
			}
			f.hub.projects[name].gateway.reportNow = f.server.reportNow
			data, err := encodeReport(r)
			if err != nil {
				t.Fatal(err)
			}
			body := string(data)
			post := func(body string, status int) {
				t.Helper()
				checkDesktopResponse(t, f.request("POST", collectPath, body, "", func(req *http.Request) {
					req.Header.Set("X-Project-ID", name)
				}), status)
			}
			if name == "platform" {
				post(body, 204)
				post(strings.Replace(body, "{", `{"userId":"zenmind-user:6",`, 1), 204)
			} else {
				post(body, 204)
				post(strings.Replace(body, "{", `{"userId":"user",`, 1), 400)
				post(strings.ReplaceAll(body, "android", "ios"), 204)
			}
			post(body, 204)
			post(sampleReport, 400)
			post(strings.Replace(body, "fatal", "warning", 1), 400)
			post(strings.Replace(body, r.Frames[0].File, "mobile/ios.hbc", 1), 400)
			post(strings.Replace(body, r.Frames[0].File, "internal/../../private.go", 1), 400)
			post(strings.Replace(body, "\"frames\":", "\"message\":\"sensitive\",\"frames\":", 1), 400)
			post(strings.Replace(body, r.Module, "unknown", 1), 400)
			checkDesktopResponse(t, f.request("POST", collectPath, body, ""), 400)
		})
	}
}
