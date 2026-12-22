import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { DatabaseSync } from 'node:sqlite';
import test from 'node:test';

test('only migrate unambiguous backups, preserving access, status and service credentials', t => {
  const root = mkdtempSync(join(tmpdir(), 'hub-'));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  const id = '1'.repeat(32), service = '2'.repeat(32);
  const db = new DatabaseSync(':memory:');
  t.after(() => db.close());
  db.exec(`CREATE TABLE projects(id TEXT PRIMARY KEY,name,environment,kind,enabled,token_hash,UNIQUE(name,environment));
    INSERT INTO projects VALUES('${id}','Test','dev','client',1,NULL),('${service}','Worker','dev','service',0,x'1234');
    CREATE TABLE accounts(username,project); INSERT INTO accounts VALUES('reader','${id}');`);
  db.prepare('VACUUM INTO ?').run(join(root,'catalog.sqlite'));
  const migrate = () => spawnSync(process.execPath, [join(import.meta.dirname,'migrate-brands.mjs'), root], { encoding: 'utf8' });
  assert.notEqual(migrate().status, 0);
  db.prepare('ATTACH ? AS events').run(join(root, id + '.sqlite'));
  db.exec("CREATE TABLE events.desktop_error_issue(brand,status); INSERT INTO events.desktop_error_issue VALUES('third','resolved'); CREATE TABLE events.desktop_error_event(detail)");
  assert.notEqual(migrate().status, 0);
  db.exec(`INSERT INTO events.desktop_error_event VALUES('{"brand":"third"}')`);
  for (const detail of ['{"brand":"other"}', '{}']) {
    db.prepare('INSERT INTO events.desktop_error_event VALUES(?)').run(detail);
    assert.match(migrate().stderr, /missing or mixed/);
    db.exec('DELETE FROM events.desktop_error_event WHERE rowid=2');
  }
  const result = migrate();
  assert.equal(result.status, 0, result.stderr);
  assert.notEqual(migrate().status, 0);
  db.prepare('ATTACH ? AS copy').run(join(root,'catalog.sqlite'));
  assert.equal(db.prepare("SELECT brand FROM copy.projects WHERE id=? AND enabled=0 AND token_hash=x'1234'").get(service).brand, '');
  assert.equal(db.prepare("SELECT brand FROM copy.projects JOIN copy.accounts ON project=id WHERE username='reader'").get().brand, 'third');
  assert.equal(db.prepare("SELECT count(*) AS n FROM events.desktop_error_event,events.desktop_error_issue WHERE status='resolved'").get().n, 1);
});
