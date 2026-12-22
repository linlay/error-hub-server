package errormaps

import (
	"cmp"
	"context"
	"math"
	"regexp"
	"slices"
	"strings"
)

type sourceMap struct {
	file, buildID, mappings string
	sources, names          stringArray
	size                    int32
}

func (m *sourceMap) decode(data []byte) bool {
	var version int
	fields := map[string]any{
		"version": &version, "file": &m.file, "x_buildId": &m.buildID,
		"sources": &m.sources, "names": &m.names, "mappings": &m.mappings,
		"x_bytecodeSize": &m.size,
	}
	return object(data, fields) && version == 3 && m.size > 0 && m.mappings != "" &&
		len(m.sources) > 0 && m.names != nil
}

var (
	owned  = regexp.MustCompile(`^src/([\w.-]+/)*[\w.-]+\.[cm]?[jt]sx?$`)
	vendor = regexp.MustCompile(`(?i)/([.]|node_modules|vendors?|third[-_]?party)/`)
)

func sourcePath(name string) string {
	if name == "App.tsx" || name == "index.js" {
		return name
	}
	if len(name) > 320 || strings.Contains(name, "..") || !owned.MatchString(name) || vendor.MatchString(name) {
		return ""
	}
	return strings.Clone(name)
}

type position struct {
	offset int32
	index  int
}

// Hermes uses a single generated line. For duplicate offsets the last segment wins.
func (m *sourceMap) resolve(ctx context.Context, points []position, out []Location) {
	slices.SortFunc(points, func(a, b position) int { return cmp.Compare(a.offset, b.offset) })
	for i, s := range m.sources {
		m.sources[i] = sourcePath(s)
	}
	// Commit only after checking the entire stream, including its suffix.
	matches := make([]Location, len(points))
	next := 0
	var source, line, column, name int64
	var last Location
	flush := func(until int64) {
		for next < len(points) && int64(points[next].offset) < until {
			matches[next] = last
			next++
		}
	}
	var generated int64
	segments := 0
	for segment := range strings.SplitSeq(m.mappings, ",") {
		segments++
		if segments > 4_000_000 || (segments%4096 == 1 && ctx.Err() != nil) {
			return
		}
		delta, ok := vlq(&segment)
		if !ok || delta < 0 {
			return
		}
		generated += delta
		if generated > int64(m.size) {
			return
		}
		flush(generated)
		last = Location{}
		if segment == "" {
			continue
		}
		if !advance(&segment, &source, int64(len(m.sources))) ||
			!advance(&segment, &line, math.MaxInt32) || !advance(&segment, &column, math.MaxInt32) {
			return
		}
		if segment != "" && (!advance(&segment, &name, int64(len(m.names))) || segment != "") {
			return
		}
		if file := m.sources[source]; file != "" {
			last = Location{file, int32(line + 1), int32(column + 1)}
		}
	}
	flush(int64(m.size))
	for i, p := range points {
		out[p.index] = matches[i]
	}
}

func advance(segment *string, value *int64, limit int64) bool {
	delta, ok := vlq(segment)
	*value += delta
	return ok && *value >= 0 && *value < limit
}

var alphabet = func() [256]byte {
	var table [256]byte
	for i := range table {
		table[i] = 0xff
	}
	for i, c := range "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/" {
		table[c] = byte(i)
	}
	return table
}()

func vlq(segment *string) (int64, bool) {
	var n int64
	for i := 0; i < len(*segment) && i < 7; i++ {
		digit := alphabet[(*segment)[i]]
		if digit == 0xff {
			return 0, false
		}
		n |= int64(digit&31) << (5 * i)
		if digit&32 == 0 {
			if n > math.MaxUint32 || n == 1 || (i > 0 && digit == 0) {
				return 0, false
			}
			*segment = (*segment)[i+1:]
			if n&1 != 0 {
				return -(n >> 1), true
			}
			return n >> 1, true
		}
	}
	return 0, false
}
