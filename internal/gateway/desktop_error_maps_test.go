package gateway

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/linlay/error-hub-server/internal/desktoperrors"
)

func TestMobileDetailMaps(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := newErrorFixtureWithMaps(t, root)
	for id, project := range f.hub.projects {
		if (project.gateway.mobileMaps != nil) != (id == "mobile") {
			t.Fatal(id)
		}
	}
	f.project = "mobile"
	f.server = f.hub.projects[f.project].gateway
	f.server.reportNow = func() time.Time { return f.now }
	r := f.sample
	r.Host, r.OS, r.Process = "mobile", "android", "react-native"
	r.Module, r.Action, r.Code, r.ErrorType = "shell", "render", "RENDER_FAILED", "TypeError"
	r.Severity = "fatal"
	r.Breadcrumbs = []string{}
	const mapFile = "mobile/android.hbc"
	r.Frames = []desktoperrors.Frame{{File: mapFile, Line: 1, Column: 42}}
	dir := filepath.Join(root, "mobile", r.Version, r.BuildID)
	if err := os.MkdirAll(filepath.Join(dir, "mobile"), 0700); err != nil {
		t.Fatal(err)
	}
	encode := func(value any) []byte {
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	hash := func(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }
	raw := encode(map[string]any{
		"version": 3, "file": mapFile, "x_buildId": r.BuildID, "x_bytecodeSize": 100,
		"sources": []string{"App.tsx"}, "names": []string{}, "mappings": "AAEQ",
	})
	commit, sha := strings.Repeat("a", 40), hash(make([]byte, 100))
	manifest := encode(map[string]any{
		"schemaVersion": 1, "buildId": r.BuildID, "commit": commit, "brand": "zenmind", "version": r.Version,
		"files":         []map[string]string{{"file": mapFile, "sha256": sha, "mapSha256": hash(raw)}},
		"scriptsSha256": hash(encode([]any{r.BuildID, commit, "zenmind", r.Version, [][2]string{{mapFile, sha}}})),
	})
	for file, data := range map[string][]byte{"manifest.json": manifest, mapFile + ".map": raw} {
		if err := os.WriteFile(filepath.Join(dir, file), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	data, err := encodeReport(r)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{`"sourceFile":"src/fake.ts"`, `"sourceLine":2`, `"sourceColumn":8`, `"mapRoot":"private"`} {
		forged := strings.Replace(string(data), `"file"`, field+`,"file"`, 1)
		checkDesktopResponse(t, f.request("POST", collectPath, forged, ""), 400)
	}
	checkDesktopResponse(t, f.request("POST", collectPath, string(data), ""), 204)
	pathID := f.page(t, "").Items[0].ID
	path := issuesPath + "/" + pathID
	for role, code := range map[string]int{"": 401, "user": 401} {
		for _, target := range []string{issuesPath, path + "?eventId=" + f.sample.EventID} {
			body := checkDesktopResponse(t, f.request("GET", target, "", role), code)
			if strings.Contains(body, f.sample.EventID) || strings.Contains(body, mapFile) {
				t.Fatal("disclosed report to unauthorized caller")
			}
		}
	}
	for _, role := range []string{"", "admin"} {
		for _, file := range []string{"manifest.json", mapFile + ".map"} {
			if rec := f.request("GET", "/mobile/"+r.Version+"/"+r.BuildID+"/"+file, "", role); rec.Code != 404 {
				t.Fatal("private file reachable", rec.Code)
			}
		}
	}
	checkDesktopResponse(t, f.request("GET", path+"?mapRoot="+root, "", "admin"), 400)
	checkDesktopResponse(t, f.request("GET", path+"?eventId="+strings.Repeat("e", 32), "", "admin"), 404)
	checkDesktopResponse(t, f.request("PUT", path, `{"status":"investigating"}`, "admin"), 200)
	rec := f.request("GET", path+"?eventId="+f.sample.EventID, "", "admin")
	if rec.Code != 200 || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatal(rec.Code)
	}
	var detail struct {
		Events []struct{ Frames []map[string]any }
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil || len(detail.Events) != 1 ||
		!reflect.DeepEqual(detail.Events[0].Frames, []map[string]any{{"file": mapFile, "line": float64(1), "column": float64(42),
			"sourceFile": "App.tsx", "sourceLine": float64(3), "sourceColumn": float64(9)}}) {
		t.Fatal(err, rec.Body)
	}
	for _, secret := range []string{root, "deviceId", r.DeviceID, "manifest", "mappings", "sourcesContent", "x_buildId"} {
		if strings.Contains(rec.Body.String(), secret) {
			t.Fatal("detail exposed private metadata")
		}
	}
	if err := os.Remove(filepath.Join(dir, mapFile+".map")); err != nil {
		t.Fatal(err)
	}
	if got := f.detail(t, pathID+"?eventId="+r.EventID); !reflect.DeepEqual(got.Events, []desktoperrors.Event{r.Event}) {
		t.Fatal(got)
	}
}
