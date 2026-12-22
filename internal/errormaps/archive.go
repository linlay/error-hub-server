package errormaps

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"regexp"
	"strings"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

type reader struct {
	root      string
	remaining int64
}

// Open every component relative to its already opened parent. NOFOLLOW also
// excludes links pointing inside the tree. NONBLOCK prevents a FIFO from
// hanging a read before the regular-file check.
func (r *reader) read(name string, limit int64) []byte {
	path := strings.TrimPrefix(r.root, "/")
	if path == r.root || !fs.ValidPath(path) || path == "." || !fs.ValidPath(name) {
		return nil
	}
	const flags = unix.O_RDONLY | unix.O_NOFOLLOW | unix.O_CLOEXEC | unix.O_NONBLOCK
	fd, err := unix.Open("/", flags|unix.O_DIRECTORY, 0)
	if err != nil {
		return nil
	}
	rest := path + "/" + name
	for {
		part, tail, more := strings.Cut(rest, "/")
		mode := flags
		if more {
			mode |= unix.O_DIRECTORY
		}
		child, err := unix.Openat(fd, part, mode, 0)
		unix.Close(fd)
		if err != nil {
			return nil
		}
		fd, rest = child, tail
		if !more {
			break
		}
	}
	f := os.NewFile(uintptr(fd), "")
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > min(limit, r.remaining) {
		return nil
	}
	r.remaining -= info.Size()
	// Require EOF immediately after the recorded size, even if the file
	// changed while we were reading it.
	data := make([]byte, info.Size()+1)
	if n, err := f.ReadAt(data, 0); int64(n) != info.Size() || err != io.EOF {
		return nil
	}
	return data[:info.Size()]
}

func digest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

var (
	badJSON  = errors.New("invalid private artifact")
	hash     = regexp.MustCompile(`^[a-f0-9]{64}$`)
	revision = regexp.MustCompile(`^[a-f0-9]{40}([a-f0-9]{24})?$`)
)

// encoding/json normally accepts duplicate and case-insensitive field names.
// Consume each allowed key exactly once, including escaped spellings.
func object(raw []byte, fields map[string]any) bool {
	if !utf8.Valid(raw) {
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return false
	}
	for dec.More() {
		key, err := dec.Token()
		name, ok := key.(string)
		dst := fields[name]
		if err != nil || !ok || dst == nil || dec.Decode(dst) != nil {
			return false
		}
		end := dec.InputOffset()
		if string(raw[max(0, end-4):end]) == "null" {
			return false
		}
		delete(fields, name)
	}
	if t, err := dec.Token(); err != nil || t != json.Delim('}') {
		return false
	}
	_, err := dec.Token()
	return err == io.EOF
}

// Bound arrays before expanding them, even for malformed maps.
type stringArray []string

func (a *stringArray) UnmarshalJSON(raw []byte) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if t, err := dec.Token(); err != nil || t != json.Delim('[') {
		return badJSON
	}
	*a = stringArray{}
	for dec.More() {
		var item string
		if len(*a) >= 1<<19 || dec.Decode(&item) != nil {
			return badJSON
		}
		end := dec.InputOffset()
		if string(raw[max(0, end-4):end]) == "null" {
			return badJSON
		}
		*a = append(*a, item)
	}
	return nil // Decode already checked delimiters and trailing bytes.
}

type entry struct{ file, sha, mapSHA string }

func (e *entry) UnmarshalJSON(raw []byte) error {
	if !object(raw, map[string]any{"file": &e.file, "sha256": &e.sha, "mapSha256": &e.mapSHA}) ||
		(e.file != "mobile/ios.hbc" && e.file != "mobile/android.hbc") ||
		!hash.MatchString(e.sha) || !hash.MatchString(e.mapSHA) {
		return badJSON
	}
	return nil
}

func (r *reader) mapHash(dir string, b build) string {
	var schema int
	var id, commit, brand, ver, checksum string
	var files []entry
	if !object(r.read(dir+"manifest.json", maxMetadata), map[string]any{
		"schemaVersion": &schema, "buildId": &id, "commit": &commit, "brand": &brand,
		"version": &ver, "scriptsSha256": &checksum, "files": &files,
	}) || schema != 1 || id != b.id || brand == "" || ver != b.version ||
		!revision.MatchString(commit) || len(files) != 1 || files[0].file != b.file {
		return ""
	}
	e := files[0]
	encoded, _ := json.Marshal([]any{id, commit, brand, ver, [][2]string{{e.file, e.sha}}})
	if digest(encoded) != checksum {
		return ""
	}
	return e.mapSHA
}
