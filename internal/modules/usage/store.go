package usage

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"

	"github.com/linlay/error-hub-server/internal/modules/profile"
)

// Limits are per project and UTC day. Both checks scan the bounded session
// aggregates, never the installation-level deduplication table.
const (
	MaxReports = 100000
	MaxGroups  = 128
)

func Save(ctx context.Context, db *sql.DB, project, device string, r Report) error {
	digest := sha256.Sum256([]byte("usage\x00" + project + "\x00" + r.Day + "\x00" + device))
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.Exec(`INSERT INTO usage_device_dedup(project_id,day,device_hash) VALUES(?,?,?) ON CONFLICT DO NOTHING`, project, r.Day, digest[:])
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n == 0 {
		return err
	}
	var reports, groups int
	var existing bool
	err = tx.QueryRow(`SELECT coalesce(sum(devices),0),count(*),count(*) FILTER(WHERE deployment_mode=? AND version=? AND os=?)>0
 FROM usage_daily WHERE project_id=? AND day=? AND metric_type='session'`, r.Mode, r.Version, r.OS, project, r.Day).Scan(&reports, &groups, &existing)
	if err != nil {
		return err
	}
	if reports >= MaxReports || groups >= MaxGroups && !existing {
		return profile.ErrCapacity
	}
	// A single statement merges just the validated counters. Neither the raw
	// report nor a link to the digest is kept in the long-lived aggregates.
	data, err := json.Marshal(r.metrics)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO usage_daily(project_id,day,deployment_mode,version,os,metric_type,metric_key,events,devices)
 SELECT ?,?,?,?,?,json_extract(value,'$.Type'),json_extract(value,'$.Key'),json_extract(value,'$.Count'),1
 FROM json_each(?) WHERE true
 ON CONFLICT DO UPDATE SET events=events+excluded.events, devices=devices+1`, project, r.Day, r.Mode, r.Version, r.OS, string(data))
	if err != nil {
		return err
	}
	for _, sc := range r.Startups {
		var startupGroups int
		var exists bool
		err = tx.QueryRow(`SELECT count(*), count(*) FILTER(WHERE deployment_mode=? AND version=? AND os=?)>0
 FROM usage_startup_daily WHERE project_id=? AND day=?`, r.Mode, sc.Version, r.OS, project, r.Day).Scan(&startupGroups, &exists)
		if err != nil {
			return err
		}
		if startupGroups >= MaxGroups && !exists {
			return profile.ErrCapacity
		}
		_, err = tx.Exec(`INSERT INTO usage_startup_daily(project_id,day,deployment_mode,version,os,attempts,ready,samples)
 VALUES(?,?,?,?,?,?,?,1)
 ON CONFLICT DO UPDATE SET attempts=attempts+excluded.attempts, ready=ready+excluded.ready, samples=samples+1`,
			project, r.Day, r.Mode, sc.Version, r.OS, sc.Attempts, sc.Ready)
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}
