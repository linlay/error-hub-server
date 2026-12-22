package errormaps

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"golang.org/x/sys/unix"
)

const (
	mobileID = "11111111-2222-4333-8444-555555555555"
	otherID  = "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
	bytecode = "mobile/ios.hbc"
)

type fields = map[string]any

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func encode(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	must(t, err)
	return raw
}

type fixture struct {
	root, dir, path         string
	frame                   Frame
	source, manifest, entry fields
}

func sample(t *testing.T) fixture {
	t.Helper()
	// macOS may expose the temporary directory through /var -> /private/var.
	root, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	const file, id, brand, ver, src = bytecode, mobileID, "zenmind", "1.2.3", "src/app/sample.ts"
	f := fixture{root: root, frame: Frame{Version: ver, BuildID: id, Process: "react-native", OS: "ios", File: file, Line: 1, Column: 2}}
	commit := strings.Repeat("a", 40)
	f.dir = filepath.Join(root, "mobile", ver, id)
	f.path = filepath.Join(f.dir, file+".map")
	must(t, os.MkdirAll(filepath.Dir(f.path), 0700))
	// Generated columns 2..4 map to 3:9, 5..6 unmapped, 7..8 vendor,
	// 9..10 map to 1:8.
	f.source = fields{"version": 3, "file": file, "sources": []string{src, ""}, "names": []string{"internalName"},
		"mappings": "CAEQA,G,ECAA,EDFD", "x_buildId": id, "x_bytecodeSize": 10}
	sha := digest(make([]byte, 10))
	f.entry = fields{"file": file, "sha256": sha}
	scripts := [][2]string{{file, sha}}
	f.manifest = fields{"schemaVersion": 1, "buildId": id, "brand": brand, "version": ver, "commit": commit,
		"files": []fields{f.entry}, "scriptsSha256": digest(encode(t, []any{id, commit, brand, ver, scripts}))}
	f.save(t, encode(t, f.source))
	return f
}

func (f fixture) save(t *testing.T, raw []byte) {
	t.Helper()
	must(t, os.WriteFile(f.path, raw, 0600))
	f.entry["mapSha256"] = digest(raw)
	f.saveManifest(t)
}

func (f fixture) saveManifest(t *testing.T) {
	t.Helper()
	must(t, os.WriteFile(filepath.Join(f.dir, "manifest.json"), encode(t, f.manifest), 0600))
}

func (f fixture) check(t *testing.T, want Location) {
	t.Helper()
	got := New(f.root).Resolve(t.Context(), []Frame{f.frame})
	if len(got) != 1 || got[0] != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestColumnAndLineBoundaries(t *testing.T) {
	f := sample(t)
	first, last := Location{"src/app/sample.ts", 3, 9}, Location{"src/app/sample.ts", 1, 8}
	cases := []struct {
		line, col int32
		want      Location
	}{
		{3, 3, Location{}}, {1, 10, last}, {1, 1, Location{}}, {1, 2, first}, {1, 3, first}, {1, 4, first}, {1, 5, Location{}},
		{1, 6, Location{}}, {1, 7, Location{}}, {1, 8, Location{}}, {1, 9, last}, {1, 11, Location{}}, {2, 1, Location{}},
		{3, 1, Location{}}, {4, 1, Location{}}, {0, 1, Location{}}, {1, 0, Location{}}, {1, -1, Location{}}, {1, 2, first},
		{1, 2147483647, Location{}}, {2147483647, 1, Location{}},
	}
	var frames []Frame
	for _, c := range cases {
		frame := f.frame
		frame.Line, frame.Column = c.line, c.col
		frames = append(frames, frame)
	}
	for i, loc := range New(f.root).Resolve(t.Context(), frames) {
		c := cases[i]
		if loc != c.want {
			t.Errorf("%d:%d got %+v, want %+v", c.line, c.col, loc, c.want)
		}
	}
	if s := string(encode(t, []Location{first, {}})); s != `[{"sourceFile":"src/app/sample.ts","sourceLine":3,"sourceColumn":9},{}]` {
		t.Fatal(s)
	}
}

func TestUntrustedFrame(t *testing.T) {
	f := sample(t)
	frame := f.frame
	for _, file := range []string{"../ios.hbc", "/mobile/ios.hbc", "mobile/../ios.hbc", "mobile//ios.hbc",
		"mobile/./ios.hbc", "mobile/ios.hbc?secret", "mobile/ios.hbc#x", "mobile/android.hbc", ""} {
		f.frame.File = file
		f.check(t, Location{})
	}
	for _, id := range []string{"unknown", "", otherID, "../" + mobileID, mobileID + "/."} {
		f.frame = frame
		f.frame.BuildID = id
		f.check(t, Location{})
	}
	f.frame = frame
	f.frame.Version = "1.2.4"
	f.check(t, Location{})
	f.frame = frame
	f.frame.Process = "service"
	f.check(t, Location{})
}

func TestInvalidManifest(t *testing.T) {
	for name, change := range map[string]func(fixture){
		"schema":     func(f fixture) { f.manifest["schemaVersion"] = 2 },
		"build":      func(f fixture) { f.manifest["buildId"] = otherID },
		"revision":   func(f fixture) { f.manifest["commit"] = strings.Repeat("c", 40) },
		"scripts":    func(f fixture) { f.manifest["scriptsSha256"] = strings.Repeat("d", 64) },
		"scriptHash": func(f fixture) { f.entry["sha256"] = strings.Repeat("e", 64) },
		"mapHash":    func(f fixture) { f.entry["mapSha256"] = strings.Repeat("f", 64) },
		"noMap":      func(f fixture) { delete(f.entry, "mapSha256") },
		"duplicate":  func(f fixture) { f.manifest["files"] = []fields{f.entry, f.entry} },
		"traversal":  func(f fixture) { f.entry["file"] = "../" + bytecode },
		"case":       func(f fixture) { f.manifest["BUILDID"] = mobileID },
	} {
		t.Run(name, func(t *testing.T) {
			f := sample(t)
			change(f)
			f.saveManifest(t)
			f.check(t, Location{})
		})
	}
}

func TestInvalidMap(t *testing.T) {
	for field, wrong := range (fields{"version": 2, "x_buildId": otherID, "file": "mobile/android.hbc", "x_bytecodeSize": -1,
		"sourceRoot": "/private/", "sourcesContent": []string{"private text"}, "sections": []any{}, "names": []string{}}) {
		t.Run(field, func(t *testing.T) {
			f := sample(t)
			f.source[field] = wrong
			f.save(t, encode(t, f.source))
			f.check(t, Location{})
		})
	}
	f := sample(t)
	valid := encode(t, f.source)
	for _, raw := range [][]byte{valid[:len(valid)-1], append(valid, '0'),
		[]byte(`{"\u0066ile":"untrusted",` + string(valid[1:])),
		[]byte(strings.Replace(string(valid), `"internalName"`, "null", 1))} {
		f.save(t, raw)
		f.check(t, Location{})
	}
}

func TestInvalidMappings(t *testing.T) {
	f := sample(t)
	for _, bad := range []string{"", "!", "g", "AAAA,", "AAAA,,CAAA", "AAAA,CA", "AAAA,CAA", "AAAA,CAAAAA", "AAAA;AAAA",
		"AAAA,DAAA", "AAAA,CAAD", "AAAA,CADA", "AAAA,CDAA", "AAAA,CEAA", "AAAA,CAAAC", "AAAA,CAAAA,CAAA!",
		"AAAA;;;AAAA", "AAAA,WAAA", "AAAA,ggggggggA", "AAAA,//////E", "AAAA,gA", "AAAA,B"} {
		f.source["mappings"] = bad
		f.save(t, encode(t, f.source))
		if loc := New(f.root).Resolve(t.Context(), []Frame{f.frame})[0]; loc.OK() {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestNoVendorOrPrivatePaths(t *testing.T) {
	f := sample(t)
	for _, source := range []string{"", "/Users/name/src/a.ts", `C:\src\a.ts`, "../src/a.ts", "src/./a.ts", "src/../a.ts",
		"src/%2e%2e/a.ts", "src/secret.ts?token", "src/secret.ts#hash", "src/secret.json", "src//a.ts", "src/vendor/lib.js",
		"src/node_modules/a.ts", "src/app/third-party/q.js", "src/foo\na.ts", "node_modules/react/index.js"} {
		f.source["sources"] = []string{source, ""}
		f.save(t, encode(t, f.source))
		f.check(t, Location{})
	}
}

func TestArchiveFiles(t *testing.T) {
	for _, item := range []string{"map", "manifest", "parent", "root"} {
		t.Run(item, func(t *testing.T) {
			f := sample(t)
			p := map[string]string{"map": f.path, "manifest": f.dir + "/manifest.json",
				"parent": filepath.Dir(f.path), "root": f.root}[item]
			// Use another directory inside this test's temporary tree.
			if item == "root" {
				link := filepath.Join(t.TempDir(), "link")
				must(t, os.Symlink(p, link))
				f.root = link
			} else {
				must(t, os.Rename(p, p+".backup"))
				f.check(t, Location{})
				must(t, os.Symlink(p+".backup", p))
			}
			f.check(t, Location{})
		})
	}
	f := sample(t)
	must(t, os.Remove(f.path))
	must(t, unix.Mkfifo(f.path, 0600))
	f.check(t, Location{})
	must(t, os.Remove(f.path))
	must(t, os.WriteFile(f.path, []byte("x"), 0600))
	must(t, os.Truncate(f.path, maxMap+1))
	f.check(t, Location{})
}

func TestBoundedDetail(t *testing.T) {
	f := sample(t)
	r := New(f.root)
	frames := make([]Frame, maxFrames)
	for i := range frames {
		frames[i] = f.frame
	}
	for _, loc := range r.Resolve(t.Context(), frames) {
		if !loc.OK() {
			t.Fatal("failed repeated lookup")
		}
	}
	if r.Resolve(t.Context(), append(frames, f.frame)) != nil {
		t.Fatal("accepted oversized batch")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if r.Resolve(ctx, frames)[0].OK() {
		t.Fatal("resolved cancelled request")
	}
	r.slots <- struct{}{}
	r.slots <- struct{}{}
	if r.Resolve(t.Context(), frames)[0].OK() {
		t.Fatal("unbounded concurrency")
	}
	<-r.slots
	<-r.slots
	// Replacing the bytes must invalidate even a previously successful read.
	must(t, os.WriteFile(f.path, append(encode(t, f.source), ' '), 0600))
	if r.Resolve(t.Context(), frames)[0].OK() {
		t.Fatal("stale map")
	}
	if New("").Resolve(t.Context(), frames)[0].OK() {
		t.Fatal("empty root")
	}
}

func TestReadBudget(t *testing.T) {
	f := sample(t)
	r := New(f.root)
	frames := make([]Frame, maxFiles+1)
	for i := range frames {
		frames[i] = f.frame
		frames[i].Version = fmt.Sprintf("2.0.%d", i)
	}
	frames[maxFiles] = f.frame
	if r.Resolve(t.Context(), frames)[maxFiles].OK() {
		t.Fatal("file limit ignored")
	}
	frames[maxFiles-1] = f.frame
	if !r.Resolve(t.Context(), frames)[maxFiles].OK() {
		t.Fatal("duplicate skipped despite available budget")
	}
	archive := reader{root: f.root, remaining: 1}
	if archive.read("mobile/1.2.3/"+mobileID+"/manifest.json", maxMetadata) != nil {
		t.Fatal("byte limit ignored")
	}
}

func TestConcurrentDetails(t *testing.T) {
	f := sample(t)
	r := New(f.root)
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			for range 10 {
				result := r.Resolve(t.Context(), []Frame{f.frame})
				if len(result) != 1 || !result[0].OK() {
					t.Error("concurrent read failed")
				}
			}
		})
	}
	wg.Wait()
}

func TestMobileBytecode(t *testing.T) {
	f := sample(t)
	r := New(f.root)
	f.source["mappings"] = "CAAA,AAEQA,G"
	f.source["sources"] = []string{"App.tsx"}
	f.save(t, encode(t, f.source))
	wrong, end := f.frame, f.frame
	wrong.OS = "android"
	end.Column = 11
	got := r.Resolve(t.Context(), []Frame{f.frame, wrong, end})
	if got[0] != (Location{"App.tsx", 3, 9}) || got[1].OK() || got[2].OK() {
		t.Fatal(got)
	}
}
