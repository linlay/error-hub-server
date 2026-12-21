// One-off operation on a verified, offline copy. Never open project databases for writing.
import { lstatSync, readFileSync } from 'node:fs';
import { join } from 'node:path';
import { DatabaseSync } from 'node:sqlite';

const dir = process.argv[2];
if (process.argv.length !== 3 || !dir) throw Error('Expected the path of a restored backup');
const file = join(dir, 'catalog.sqlite');
if (!lstatSync(file).isFile()) throw Error('Missing catalog');
const catalog = new DatabaseSync(file);
try {
  catalog.exec("BEGIN IMMEDIATE; ALTER TABLE projects ADD COLUMN brand TEXT NOT NULL DEFAULT ''");
  const update = catalog.prepare('UPDATE projects SET brand=? WHERE id=?');
  for (const { id, kind } of catalog.prepare('SELECT id,kind FROM projects').all()) {
    if (!/^[0-9a-f]{32}$/i.test(id)) throw Error('Invalid project ID');
    if (kind === 'service') continue;
    const events = new DatabaseSync(join(dir, id + '.sqlite'), { readOnly: true });
    try {
      const row = events.prepare(`SELECT min(brand) AS brand FROM (
        SELECT CASE WHEN json_type(detail,'$.brand')='text' THEN json_extract(detail,'$.brand') END AS brand FROM desktop_error_event
        UNION SELECT brand FROM desktop_error_issue)
        HAVING count(*)=1 AND EXISTS (SELECT 1 FROM desktop_error_event)`).get();
      if (kind !== 'client' || typeof row?.brand !== 'string' || !/^[a-z0-9][a-z0-9_-]{0,31}$/.test(row.brand))
        throw Error('Check missing or mixed brands for ' + id);
      update.run(row.brand, id);
    } finally { events.close(); }
  }
  catalog.exec('ALTER TABLE projects RENAME TO old_projects');
  catalog.exec(readFileSync(new URL('../internal/store/schema/projects.sql', import.meta.url), 'utf8'));
  catalog.exec(`INSERT INTO projects SELECT id,name,environment,kind,enabled,token_hash,brand FROM old_projects;
    DROP TABLE old_projects; COMMIT`);
} finally { catalog.close(); } // Closing rolls back any incomplete transaction.
