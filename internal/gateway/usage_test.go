package gateway

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/linlay/error-hub-server/internal/modules/usage"
)

func TestDailyUsage(t *testing.T) {
	f := newErrorFixture(t)
	f.now = time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	raw := contract(t, "usage")
	send := func(body, id string, code int) {
		t.Helper()
		checkDesktopResponse(t, f.request("POST", "/api/v1/usage", body, "", func(r *http.Request) { r.Header.Set("X-Device-ID", id) }), code)
	}
	db := f.hub.db
	for _, pair := range [][2]string{
		{"2026-12-22", "2026-12-23"}, {"2026-12-22", "2026-12-15"}, {"2026-12-22", "2026-12-50"},
		{"work-panel", "filePath"}, {"kanban", "kanban-2"}, {"darwin", "/Users/admin"}, {"0.6.0", "0.6.0-user"},
		{"5-30s", "never"}, {"1-5s", "<1s"}, {"<1s\": 10", "<1s\": 9"}, {"30m-2h", "1h"},
		{"\"launches\": 3", "\"launches\": -1"}, {"\"launches\": 3", "\"launches\": 1.5"},
		{"\"launches\": 3", "\"launches\": 1000001"}, {"\"download\"", "\"file\""},
		{"\"ok\": 15", "\"ok\": 15, \"ok\": 12"}, {"\"fail\": 1", "\"fail\": null"},
		{"shell", "exec"}, {"\"modules\": {", "\"modules\": {\"brand\":1,"}, {"{", `{"userId":"leak",`},
	} {
		bad := strings.Replace(raw, pair[0], pair[1], 1)
		if bad == raw {
			t.Fatal(pair)
		}
		send(bad, f.sample.DeviceID, 400)
	}
	send(raw+strings.Repeat(" ", 4096), f.sample.DeviceID, 413)
	if count(t, db, "SELECT count(*) FROM usage_device_dedup") != 0 {
		t.Fatal("invalid data stored")
	}
	send(raw, f.sample.DeviceID, 204)
	before := count(t, db, "SELECT total_changes()")
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			res := f.request("POST", "/api/v1/usage", strings.Replace(raw, "0.6.0", "0.6.1", 1), "", func(r *http.Request) { r.Header.Set("X-Device-ID", f.sample.DeviceID) })
			if res.Code != 204 {
				t.Error(res.Code)
			}
		})
	}
	wg.Wait()
	if count(t, db, "SELECT total_changes()") != before {
		t.Fatal("retries wrote to catalog")
	}
	send(strings.Replace(raw, "2026-12-22", "2026-12-16", 1), f.sample.DeviceID, 204)
	send(strings.Replace(raw, "0.6.0", "0.6.1", 1), random(16), 204)
	if count(t, db, "SELECT count(DISTINCT device_hash) FROM usage_device_dedup") != 3 {
		t.Fatal("digest reused across days")
	}
	if count(t, db, "SELECT sum(events) FROM usage_daily WHERE metric_key='shell:ok'") != 45 {
		t.Fatal("bad tool count")
	}
	for path, want := range map[string]int{"summary": 3, "summary?version=0.6.1": 1, "modules?days=7&deploymentMode=desktop_bundled": 3, "summary?os=win32": 0} {
		body := checkDesktopResponse(t, f.request("GET", "/admin/usage/"+path, "", "admin"), 200)
		var summary usage.Summary
		if json.Unmarshal([]byte(body), &summary) != nil || strings.Contains(body, "hash") {
			t.Fatal(body)
		}
		found := 0
		for _, bin := range summary.Bins {
			if bin.Kind == "session" {
				found = int(bin.DeviceDays)
				if bin.Events != int64(want*3) {
					t.Fatal(bin)
				}
			}
		}
		if found != want {
			t.Fatal(path, body)
		}
	}
	mixed := checkDesktopResponse(t, f.request("GET", "/admin/usage/summary?version=0.6.1&deploymentMode=desktop_bundled&os=darwin&days=7", "", "admin"), 200)
	if !strings.Contains(mixed, `"kind":"version","key":"0.6.1","events":3,"deviceDays":1`) {
		t.Fatal(mixed)
	}
	for _, q := range []string{"days=100", "userId=1", "days=7&days=7", "version=dev", "os=other"} {
		checkDesktopResponse(t, f.request("GET", "/admin/usage/summary?"+q, "", "admin"), 400)
	}
	if err := f.hub.Clean(t.Context(), f.now.AddDate(0, 0, 1)); err != nil {
		t.Fatal(err)
	}
	if count(t, db, "SELECT count(*) FROM usage_device_dedup") != 2 {
		t.Fatal("dedup retention")
	}
	if err := f.hub.Clean(t.Context(), f.now.AddDate(0, 0, 180)); err != nil {
		t.Fatal(err)
	}
	if count(t, db, "SELECT count(*) FROM usage_daily") != 0 {
		t.Fatal("usage retention")
	}
}

func TestUsageLimitsAndRollback(t *testing.T) {
	f := newErrorFixture(t)
	body := strings.Replace(contract(t, "usage"), "2026-12-22", f.now.AddDate(0, 0, -1).Format(time.DateOnly), 1)
	p := func(code int) {
		t.Helper()
		checkDesktopResponse(t, f.request("POST", "/api/v1/usage", body, "", func(r *http.Request) { r.Header.Set("X-Device-ID", f.sample.DeviceID) }), code)
	}
	if _, err := f.hub.db.Exec("CREATE TRIGGER reject_metric BEFORE INSERT ON usage_daily BEGIN SELECT raise(ABORT,'test'); END"); err != nil {
		t.Fatal(err)
	}
	p(503)
	if count(t, f.hub.db, "SELECT count(*) FROM usage_device_dedup") != 0 {
		t.Fatal("failed report marked received")
	}
	if _, err := f.hub.db.Exec("DROP TRIGGER reject_metric"); err != nil {
		t.Fatal(err)
	}
	p(204)
	if _, err := f.hub.db.Exec("UPDATE usage_daily SET devices=? WHERE metric_type='session'", usage.MaxReports); err != nil {
		t.Fatal(err)
	}
	p(204)
	f.sample.DeviceID = fmt.Sprintf("%032x", 2)
	p(429)
	if count(t, f.hub.db, "SELECT count(*) FROM usage_device_dedup") != 1 {
		t.Fatal("quota partial write")
	}
}
