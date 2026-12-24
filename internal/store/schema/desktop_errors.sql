PRAGMA busy_timeout = 5000;
PRAGMA foreign_keys = ON;
CREATE TABLE IF NOT EXISTS desktop_error_issue (
	id TEXT PRIMARY KEY,
	module TEXT NOT NULL, action TEXT NOT NULL,
	code TEXT NOT NULL, error_type TEXT NOT NULL,
	status TEXT NOT NULL DEFAULT 'open' CHECK (status IN ('open','investigating','resolved','regressed')),
	resolved_at INTEGER
);
CREATE TABLE IF NOT EXISTS report_account (
 ref TEXT PRIMARY KEY, issuer TEXT NOT NULL, subject TEXT NOT NULL, name TEXT NOT NULL,
 UNIQUE(issuer,subject)
);
CREATE TABLE IF NOT EXISTS desktop_error_event (
 account_ref TEXT REFERENCES report_account(ref),
	event_id TEXT PRIMARY KEY,
	issue_id TEXT NOT NULL REFERENCES desktop_error_issue(id),
	device_hash BLOB NOT NULL,
	occurred_at INTEGER NOT NULL,
	version TEXT NOT NULL, os TEXT NOT NULL, severity TEXT NOT NULL,
	detail TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS events_by_account ON desktop_error_event(account_ref,issue_id);
CREATE TRIGGER IF NOT EXISTS prune_account AFTER DELETE ON desktop_error_event
WHEN OLD.account_ref IS NOT NULL AND NOT EXISTS (SELECT 1 FROM desktop_error_event WHERE account_ref=OLD.account_ref)
BEGIN
 DELETE FROM report_account WHERE ref=OLD.account_ref;
END;
CREATE INDEX IF NOT EXISTS desktop_error_by_issue ON desktop_error_event(issue_id, occurred_at);
CREATE INDEX IF NOT EXISTS desktop_error_by_time ON desktop_error_event(occurred_at);
CREATE INDEX IF NOT EXISTS desktop_error_by_device ON desktop_error_event(device_hash, occurred_at);
CREATE TRIGGER IF NOT EXISTS desktop_error_prune_issue AFTER DELETE ON desktop_error_event
WHEN NOT EXISTS (SELECT 1 FROM desktop_error_event WHERE issue_id = OLD.issue_id)
BEGIN
	DELETE FROM desktop_error_issue WHERE id = OLD.issue_id;
END;

-- Status audit survives event retention and capacity pruning.
CREATE TABLE IF NOT EXISTS issue_history (
  seq INTEGER PRIMARY KEY, issue_id TEXT NOT NULL, changed_at INTEGER NOT NULL,
  actor TEXT NOT NULL, previous TEXT NOT NULL, status TEXT NOT NULL, resolved_at INTEGER
);
CREATE INDEX IF NOT EXISTS history_by_issue ON issue_history(issue_id,seq);
CREATE TABLE IF NOT EXISTS daily (
  day TEXT PRIMARY KEY, total INTEGER NOT NULL, fatal INTEGER NOT NULL, authenticated INTEGER NOT NULL, authenticated_fatal INTEGER NOT NULL
);
