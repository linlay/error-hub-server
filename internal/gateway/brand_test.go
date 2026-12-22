package gateway

import (
	"net/http"
	"strings"
	"testing"
)

func TestBrandIsolation(t *testing.T) {
	f := newErrorFixture(t)
	for _, brand := range []string{"cutej", "third"} {
		p := Project{ID: random(16), Brand: brand, Name: "Test", Environment: "dev", Kind: "client", Enabled: true}
		if err := f.hub.addProject(p); err != nil {
			t.Fatal(err)
		}
		g := f.hub.projects[p.ID].gateway
		g.reportNow = f.server.reportNow
		body := strings.Replace(sampleReport, "zenmind", brand, 1)
		byName := func(req *http.Request) {
			req.Header.Del("X-Project-ID")
			req.Header.Set("X-Project-Name", "Test")
			req.Header.Set("X-Environment", "dev")
		}
		missing := strings.Replace(body, `"brand":"`+brand+`",`, "", 1)
		checkDesktopResponse(t, f.request("POST", collectPath, missing, "", byName), 400)
		checkDesktopResponse(t, f.request("POST", collectPath, missing, ""), 400)
		checkDesktopResponse(t, f.request("POST", collectPath, body, "", byName), 204)
		checkDesktopResponse(t, f.request("POST", collectPath, body, ""), 400)
		checkDesktopResponse(t, f.request("POST", collectPath, strings.Replace(body, brand, "missing", 1), "", byName), 404)
		checkDesktopResponse(t, f.request("POST", collectPath, strings.Replace(body, `"brand":`, `"brand":"zenmind","brand":`, 1), "", byName), 400)
		f.project = p.ID
		checkDesktopResponse(t, f.request("POST", collectPath, body, ""), 204)
		page := f.page(t, "?brand="+brand)
		if page.Summary.Events != 1 || f.detail(t, page.Items[0].ID).Events[0].Brand != brand {
			t.Fatal(page)
		}
	}
}
