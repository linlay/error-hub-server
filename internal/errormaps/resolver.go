// Package errormaps resolves Hermes bytecode offsets for authenticated detail reads.
// It has no dependency on the report receiver, database or HTTP handlers.
package errormaps

import (
	"context"
	"regexp"
	"strings"
)

const (
	maxFrames   = 20 * 20
	maxFiles    = 32
	maxBytes    = 64 << 20
	maxMap      = 24 << 20
	maxMetadata = 1 << 20
)

var (
	uuid    = regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-4[a-f0-9]{3}-[89ab][a-f0-9]{3}-[a-f0-9]{12}$`)
	version = regexp.MustCompile(`^[0-9]{1,6}\.[0-9]{1,6}\.[0-9]{1,6}$`)
)

// Frame is a validated event's identity and a Hermes bytecode offset encoded as line 1, column offset + 1.
type Frame struct {
	Version, BuildID, Process, OS string
	File                          string
	Line, Column                  int32
}

// Location is safe to embed in the admin response. Its zero value means unresolved.
type Location struct {
	SourceFile   string `json:"sourceFile,omitempty"`
	SourceLine   int32  `json:"sourceLine,omitempty"`
	SourceColumn int32  `json:"sourceColumn,omitempty"`
}

func (l Location) OK() bool { return l.SourceFile != "" }

type Resolver struct {
	root  string
	slots chan struct{}
}

// New takes an absolute private directory. Share one resolver across reads.
// An empty path disables resolution.
func New(root string) *Resolver {
	return &Resolver{root: strings.TrimRight(root, "/"), slots: make(chan struct{}, 2)}
}

type build struct {
	id, version, file string
}

// Resolve returns results in input order, or nil for more than one detail page.
// Overload, cancellation and invalid artifacts leave affected positions empty.
// Each map is read and scanned at most once per detail page.
func (r *Resolver) Resolve(ctx context.Context, frames []Frame) []Location {
	if len(frames) > maxFrames {
		return nil
	}
	out := make([]Location, len(frames))
	if r == nil || r.root == "" || ctx.Err() != nil {
		return out
	}
	select {
	case r.slots <- struct{}{}:
		defer func() { <-r.slots }()
	default:
		return out
	}
	groups := make(map[build][]position)
	var order []build
	for i, f := range frames {
		if f.Process != "react-native" || f.Line != 1 || f.Column <= 0 ||
			!version.MatchString(f.Version) || !uuid.MatchString(f.BuildID) ||
			(f.OS != "ios" && f.OS != "android") || f.File != "mobile/"+f.OS+".hbc" {
			continue
		}
		k := build{f.BuildID, f.Version, f.File}
		if _, exists := groups[k]; !exists {
			if len(order) == maxFiles {
				continue
			}
			order = append(order, k)
		}
		groups[k] = append(groups[k], position{f.Column - 1, i})
	}
	archive := reader{root: r.root, remaining: maxBytes}
	for _, k := range order {
		if ctx.Err() != nil {
			break
		}
		dir := "mobile/" + k.version + "/" + k.id + "/"
		hash := archive.mapHash(dir, k)
		if hash == "" {
			continue
		}
		data := archive.read(dir+k.file+".map", maxMap)
		if data == nil || digest(data) != hash || ctx.Err() != nil {
			continue
		}
		var m sourceMap
		if !m.decode(data) || m.file != k.file || m.buildID != k.id {
			continue
		}
		m.resolve(ctx, groups[k], out)
	}
	return out
}
