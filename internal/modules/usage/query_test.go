package usage

import (
	"net/url"
	"path/filepath"
	"testing"
	"time"

	"github.com/linlay/error-hub-server/internal/store"
)

// Fill every allowed dimension for 180 days with the sample metric set.
// This exercises the longest query without inserting any device records.
func BenchmarkSummary(b *testing.B) {
	db, reader, err := store.OpenCatalog(filepath.Join(b.TempDir(), "catalog.sqlite"))
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()
	defer reader.Close()
	now := time.Now().UTC()
	_, err = db.Exec(`INSERT INTO projects(id,name,environment,kind,enabled) VALUES('desktop','desktop','','client',1);
 WITH RECURSIVE days(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM days WHERE n<180),
 versions(v) AS (SELECT 1 UNION ALL SELECT v+1 FROM versions WHERE v<128),
 metrics(t,k) AS (VALUES ('session','launches'),('duration','5-30m'),
 ('module','work-panel'),('module','browser-use'),('module','kanban'),
 ('tool','shell:ok'),('tool','shell:fail'),('tool','file:ok'),('tool','mcp:ok'),
 ('latency','shell:<1s'),('latency','shell:1-5s'),('latency','shell:5-30s'),
 ('funnel','check-update:ok'),('funnel','download:ok'),('funnel','apply-update:ok'))
 INSERT INTO usage_daily
 SELECT 'desktop',date('now','-'||n||' days'),'desktop_bundled','0.6.'||v,'darwin',t,k,300,100
 FROM days CROSS JOIN versions CROSS JOIN metrics`)
	if err != nil {
		b.Fatal(err)
	}
	for _, days := range []string{"30", "180"} {
		b.Run(days+"days", func(b *testing.B) {
			for b.Loop() {
				result, err := Query(b.Context(), reader, "desktop", "summary", url.Values{"days": {days}}, now)
				if err != nil || len(result.Bins) == 0 {
					b.Fatal(err)
				}
			}
		})
	}
}
