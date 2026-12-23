package profile

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/linlay/error-hub-server/internal/store"
)

// Run with -benchtime=10000x to model 10,000 installations reporting once.
// The page count includes schema and indexes, but excludes the transient WAL.
func BenchmarkProfileStore(b *testing.B) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "contracts", "v1", "profile.json"))
	if err != nil {
		b.Fatal(err)
	}
	r, err := Parse(raw)
	if err != nil {
		b.Fatal(err)
	}
	writer, reader, err := store.OpenCatalog(filepath.Join(b.TempDir(), "catalog.sqlite"))
	if err != nil {
		b.Fatal(err)
	}
	defer writer.Close()
	defer reader.Close()
	if _, err = writer.Exec("INSERT INTO projects VALUES('desktop','desktop','','client',1,NULL)"); err != nil {
		b.Fatal(err)
	}
	now := time.Now().UTC()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err = Save(b.Context(), writer, "desktop", fmt.Sprintf("%032x", i%MaxDevices), r, now); err != nil {
			b.Fatal(err)
		}
	}
	b.StopTimer()
	var bytes, changes, after int64
	if err = writer.QueryRow("SELECT page_count*page_size,total_changes() FROM pragma_page_count,pragma_page_size").Scan(&bytes, &changes); err != nil {
		b.Fatal(err)
	}
	for i := 0; i < b.N; i++ {
		if err = Save(b.Context(), writer, "desktop", fmt.Sprintf("%032x", i%MaxDevices), r, now.Add(time.Minute)); err != nil {
			b.Fatal(err)
		}
	}
	if err = writer.QueryRow("SELECT total_changes()").Scan(&after); err != nil {
		b.Fatal(err)
	}
	if after != changes {
		b.Fatal("duplicate profile caused catalog writes")
	}
	b.ReportMetric(float64(bytes)/(1<<20), "MiB/catalog")
}
