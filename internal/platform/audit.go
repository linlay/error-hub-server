package platform

import (
	"context"
	"database/sql"
	"time"
)

const AuditLimit = 50000

// Record only server-selected actions, identifiers and status values. Never
// pass credentials, request bodies, diagnostic data or contact details here.
func Audit(tx *sql.Tx, actor, action, kind, id, detail string) error {
	if _, err := tx.Exec("INSERT INTO audit_log(at,actor,action,target_type,target_id,detail) VALUES(?,?,?,?,?,?)", time.Now().UnixMilli(), actor, action, kind, id, detail); err != nil {
		return err
	}
	_, err := tx.Exec("DELETE FROM audit_log WHERE seq <= (SELECT max(seq) FROM audit_log)-?", AuditLimit)
	return err
}

type Entry struct {
	Seq        int64  `json:"seq"`
	At         int64  `json:"at"`
	Actor      string `json:"actor"`
	Action     string `json:"action"`
	TargetType string `json:"targetType"`
	TargetID   string `json:"targetId"`
	Detail     string `json:"detail"`
}

func Entries(ctx context.Context, db *sql.DB, before int64) ([]Entry, error) {
	rows, err := db.QueryContext(ctx, "SELECT seq,at,actor,action,target_type,target_id,detail FROM audit_log WHERE seq<? ORDER BY seq DESC LIMIT 51", before)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	entries := []Entry{}
	for rows.Next() {
		var e Entry
		if err = rows.Scan(&e.Seq, &e.At, &e.Actor, &e.Action, &e.TargetType, &e.TargetID, &e.Detail); err != nil {
			return nil, err
		}
		entries = append(entries, e)
	}
	return entries, rows.Err()
}
