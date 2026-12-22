package gateway

import (
	"net/http"
	"strings"
	"testing"

	"github.com/linlay/error-hub-server/internal/desktoperrors"
)

func TestPlatformMobileIntake(t *testing.T) {
	f := newErrorFixture(t)
	for _, name := range []string{"agent-platform", "zenmind-react-app"} {
		t.Run(name, func(t *testing.T) {

			p := Project{ID: random(16), Name: name, Environment: "qa", Kind: "client", Brand: f.sample.Brand, Enabled: true}

			r := f.sample
			r.Breadcrumbs = []string{}
			r.Severity = "fatal"
			r.Frames = []desktoperrors.Frame{{File: "internal/runtime/runexec/native.go", Line: 123, Column: 1}}
			r.Process, r.Module, r.Action, r.Code, r.ErrorType = "service", "agent-platform", "execute", "PANIC", "GoPanic"
			if name == "zenmind-react-app" {
				r.Host, r.OS, r.Process = "mobile", "android", "react-native"
				r.Module, r.Action, r.Code, r.ErrorType = "shell", "render", "RENDER_FAILED", "TypeError"
				r.Frames[0] = desktoperrors.Frame{File: "mobile/android.hbc", Line: 1, Column: 42}
			}
			if err := f.hub.addProject(p); err != nil {
				t.Fatal(err)
			}
			f.hub.projects[p.ID].gateway.reportNow = f.server.reportNow
			data, err := encodeReport(r)
			if err != nil {
				t.Fatal(err)
			}
			body := string(data)
			post := func(body string, status int, byName bool) {
				t.Helper()
				checkDesktopResponse(t, f.request("POST", collectPath, body, "", func(req *http.Request) {
					req.Header.Set("X-Project-ID", p.ID)
					if byName {
						req.Header.Del("X-Project-ID")
						req.Header.Set("X-Project-Name", name)
						req.Header.Set("X-Environment", "qa")
					}
				}), status)
			}
			if name == "agent-platform" {
				post(body, 400, false)
				post(strings.Replace(body, "{", `{"userId":"zenmind-user:6",`, 1), 204, true)
			} else {
				post(body, 204, false)
				post(strings.Replace(body, "{", `{"userId":"user",`, 1), 400, true)
				post(strings.ReplaceAll(body, "android", "ios"), 204, true)
			}
			post(body, 204, true)
			post(sampleReport, 400, true)
			post(strings.Replace(body, "fatal", "warning", 1), 400, true)
			post(strings.Replace(body, r.Frames[0].File, "mobile/ios.hbc", 1), 400, true)
			post(strings.Replace(body, r.Frames[0].File, "internal/../../private.go", 1), 400, true)
			post(strings.Replace(body, "\"frames\":", "\"message\":\"sensitive\",\"frames\":", 1), 400, true)
			post(strings.Replace(body, r.Module, "unknown", 1), 400, true)
			checkDesktopResponse(t, f.request("POST", collectPath, body, ""), 400)
		})
	}
}
