package desktoperrors

import (
	"bytes"
	"crypto/sha256"

	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func testStore(t *testing.T, path string) *Store {
	t.Helper()
	store, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	return store
}

func reportAt(t *testing.T, when time.Time, n int) *Envelope {
	t.Helper()
	return ParseEnvelope([]byte(fmt.Sprintf(`{"eventId":"%032x","occurredAt":%d,"app":{"brand":"cutej","version":"0.5.83","buildId":"unknown"},"runtime":{"host":"desktop","os":"darwin","arch":"arm64","process":"service"},"error":{"module":"agent-platform","action":"health-check","severity":"error","code":"SERVICE_UNAVAILABLE","type":"Error","frames":[]},"breadcrumbs":[]}`, n, when.UnixMilli())))
}
func checkCounts(t *testing.T, store *Store, wantEvents, wantIssues int) {
	t.Helper()
	var events, issues int
	err := store.db.QueryRow(`SELECT (SELECT count(*) FROM desktop_error_event),
		(SELECT count(*) FROM desktop_error_issue)`).Scan(&events, &issues)
	if err != nil || events != wantEvents || issues != wantIssues {
		t.Fatalf("events %d/%d, issues %d/%d: %v", events, wantEvents, issues, wantIssues, err)
	}
}

func TestDesktopErrorsPersistentProjection(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "monitor.sqlite")
	s := testStore(t, path)
	now := time.Now()
	data := reportAt(t, now, 1)
	if err := s.Record(ctx, data, "12345678123456781234567812345678", now); err != nil {
		t.Fatal(err)
	}
	var id string
	var hash, detail []byte
	if err := s.db.QueryRow("SELECT issue_id,device_hash,detail FROM desktop_error_event").Scan(&id, &hash, &detail); err != nil {
		t.Fatal(err)
	}
	device := []byte("12345678123456781234567812345678")
	want := sha256.Sum256(device)
	if !bytes.Equal(hash, want[:]) || bytes.Contains(detail, device) || bytes.Contains(detail, []byte("deviceId")) || bytes.Contains(detail, []byte("\n")) {
		t.Fatal("unexpected stored device identifier or raw JSON")
	}
	if _, err := s.SetStatus(ctx, id, []byte(`{"status":"investigating"}`), now); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened := testStore(t, path)
	if err := reopened.Record(ctx, data, "12345678123456781234567812345678", now); err != nil {
		t.Fatal(err)
	}
	d, err := reopened.Detail(ctx, id, nil, now, false)
	if err != nil || d.Issue.Status != "investigating" || d.Issue.Events != 1 || d.Events[0].EventID != fmt.Sprintf("%032x", 1) {
		t.Fatal(d, err)
	}
}

func TestDesktopErrorsTransactionRollback(t *testing.T) {
	s := testStore(t, filepath.Join(t.TempDir(), "monitor.sqlite"))
	ctx := t.Context()
	now := time.Now()
	if _, err := s.db.Exec(`CREATE TRIGGER simulate_error BEFORE INSERT ON desktop_error_event
		BEGIN SELECT RAISE(ABORT, 'synthetic write failure'); END`); err != nil {
		t.Fatal(err)
	}
	data := reportAt(t, now, 1)
	if err := s.Record(ctx, data, "12345678123456781234567812345678", now); err == nil {
		t.Fatal("failed write acknowledged")
	}
	checkCounts(t, s, 0, 0)
	if _, err := s.db.Exec("DROP TRIGGER simulate_error"); err != nil {
		t.Fatal(err)
	}
	if err := s.Record(ctx, data, "12345678123456781234567812345678", now); err != nil {
		t.Fatal(err)
	}
	checkCounts(t, s, 1, 1)
}

func TestDesktopErrorsRetention(t *testing.T) {
	s := testStore(t, filepath.Join(t.TempDir(), "monitor.sqlite"))
	ctx := t.Context()
	now := time.Now().UTC()
	for i := range 2 {
		if err := s.Record(ctx, reportAt(t, now.Add(-time.Duration(i)*time.Hour), i), "12345678123456781234567812345678", now); err != nil {
			t.Fatal(err)
		}
	}
	checkCounts(t, s, 2, 1)
	page, err := s.List(ctx, nil, now.Add(retention-time.Hour))
	if err != nil || page.Summary.Events != 1 || page.Items[0].FirstSeen != now.UnixMilli() {
		t.Fatal(page, err)
	}
	checkCounts(t, s, 1, 1)
	if _, err := s.Detail(ctx, page.Items[0].ID, nil, now.Add(retention), false); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	checkCounts(t, s, 0, 0)
}

func TestDesktopErrorsCapacity(t *testing.T) {
	s := testStore(t, filepath.Join(t.TempDir(), "monitor.sqlite"))
	now := time.Now()
	// Seed exactly the capacity, including one issue with a single old event.
	if _, err := s.db.Exec(`INSERT INTO desktop_error_issue (id,brand,module,action,code,error_type)
		VALUES ('first','cutej','shell','render','RENDER_FAILED','Error'),
		       ('later','cutej','shell','render','RENDER_FAILED','TypeError')`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i < ?)
		INSERT INTO desktop_error_event(event_id,issue_id,device_hash,occurred_at,version,os,severity,detail)
		SELECT printf('%032x',i), CASE WHEN i=1 THEN 'first' ELSE 'later' END, zeroblob(32),
			?, '0.5.83', 'win32', 'error', '{"errorType":"Error","host":"desktop"}' FROM n`, maxEvents, now.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	checkCounts(t, s, maxEvents, 2)
	if err := s.Record(t.Context(), reportAt(t, now, maxEvents+1), "12345678123456781234567812345678", now); err != nil {
		t.Fatal(err)
	}
	checkCounts(t, s, maxEvents, 2)
	var n int
	if err := s.db.QueryRow("SELECT count(*) FROM desktop_error_issue WHERE id='first'").Scan(&n); err != nil || n != 0 {
		t.Fatal("oldest orphan issue retained", n, err)
	}

	// A full page query and a burst of concurrent retries share the same
	// independent file. No snapshot can include more than the retained limit.
	var wg sync.WaitGroup
	for i := range 8 {
		data := reportAt(t, now, maxEvents+2+i/2)
		wg.Go(func() {
			if err := s.Record(t.Context(), data, "12345678123456781234567812345678", now); err != nil {
				t.Error(err)
			}
		})
	}
	start := time.Now()
	page, err := s.List(t.Context(), nil, now)
	wg.Wait()
	t.Logf("50k list and concurrent writes took %v", time.Since(start))
	if err != nil || page.Summary.Events != maxEvents || page.Total != 2 || len(page.Items) != 2 {
		t.Fatal("inconsistent capacity snapshot", page, err)
	}
	checkCounts(t, s, maxEvents, 2)
}

func TestHistoryAfterExpiryAndGapDays(t *testing.T) {
	ctx := t.Context()
	s := testStore(t, filepath.Join(t.TempDir(), "retention.sqlite"))
	now := time.Now().UTC()
	for i := 0; i <= 2; i += 2 {
		if err := s.Record(ctx, reportAt(t, now.Add(-time.Duration(i)*24*time.Hour), i), "12345678123456781234567812345678", now); err != nil {
			t.Fatal(err)
		}
	}
	p, err := s.List(ctx, nil, now)
	if err != nil || len(p.Trend) != 3 || p.Trend[1].Events != 0 {
		t.Fatal("gap days must be zero")
	}
	id := p.Items[0].ID
	if _, err = s.ChangeStatus(ctx, id, []byte(`{"status":"resolved"}`), now, "admin"); err != nil {
		t.Fatal(err)
	}
	future := now.Add(31 * 24 * time.Hour)
	if err = s.Clean(ctx, future); err != nil {
		t.Fatal(err)
	}
	checkCounts(t, s, 0, 0)
	if stats, err := s.DailyStats(ctx, future); err != nil || len(stats) != 2 {
		t.Fatal("daily totals did not survive")
	}
	if err = s.Record(ctx, reportAt(t, future, 3), "12345678123456781234567812345678", future); err != nil {
		t.Fatal(err)
	}
	h, err := s.History(ctx, id)
	if err != nil || len(h) != 2 || h[0].Status != "regressed" || h[1].Status != "resolved" {
		t.Fatal(h, err)
	}
	if err = s.Clean(ctx, now.Add(220*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	var n int
	if err = s.db.QueryRow("SELECT count(*) FROM daily").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}

func TestSharedContracts(t *testing.T) {
	for _, kind := range []string{"client", "service"} {
		t.Run(kind, func(t *testing.T) {
			wire, err := os.ReadFile(filepath.Join("..", "..", "contracts", "v1", kind+".json"))
			if err != nil {
				t.Fatal(err)
			}
			r, err := decodeReport(ParseEnvelope(wire), "11111111111111111111111111111111", ProjectSource(kind, "zenmind-desktop"), time.UnixMilli(1797060720000))
			if kind == "client" && (r.Account == nil || r.Account.Subject != "zenmind-user:6") {
				t.Fatal("missing account")
			}
			if err != nil || r.Host == "" || r.OS == "" || len(r.Frames) != 1 {
				t.Fatal(r, err)
			}
		})
	}
}

func TestIssueGroupingBySource(t *testing.T) {
	event := Event{Code: "RENDER_FAILED", OS: "ios", BuildID: "a", Frames: []Frame{{File: "mobile/ios.hbc", Line: 1, Column: 5}}}
	other := event
	other.BuildID = "b"
	if event.issueID(Mobile) == other.issueID(Mobile) {
		t.Fatal("different JS builds merged")
	}
	event.Code, other.Code = "DATABASE_INIT_FAILED", "DATABASE_INIT_FAILED"
	if event.issueID(Mobile) != other.issueID(Mobile) {
		t.Fatal("database issue split across builds")
	}
	other.OS = "android"
	if event.issueID(Mobile) == other.issueID(Mobile) {
		t.Fatal("different platforms merged")
	}
	event.Frames = []Frame{{File: "internal/app/app.go", Line: 20, Column: 1}}
	other.Frames = []Frame{{File: "internal/app/app.go", Line: 25, Column: 1}}
	event.Code, other.Code = "PANIC", "PANIC"
	if event.issueID(Platform) == other.issueID(Platform) {
		t.Fatal("different panic sites merged")
	}
	event.Code, other.Code = "RUN_PERSIST_FAILED", "RUN_PERSIST_FAILED"
	if event.issueID(Platform) != other.issueID(Platform) {
		t.Fatal("persistence issue split by call site")
	}
}
