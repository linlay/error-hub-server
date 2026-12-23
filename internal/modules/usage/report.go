// Package usage handles immutable, client-aggregated UTC day reports.
package usage

import (
	"encoding/json"
	"slices"
	"time"

	"github.com/linlay/error-hub-server/internal/modules/profile"
	"github.com/linlay/error-hub-server/internal/platform"
)

const (
	maxCount = 1_000_000
	tools    = "shell file browser mcp skill"
	stages   = "check-update download apply-update"
	latency  = "<1s 1-5s 5-30s >30s"
)

type Report struct {
	Day     string
	Mode    string
	Version string
	OS      string
	metrics []metric
}

type metric struct {
	Type  string
	Key   string
	Count int
}

func (r *Report) add(kind, key string, n int) {
	// A zero-launch day is valid for an app left running overnight.
	if n > 0 || kind == "session" {
		r.metrics = append(r.metrics, metric{kind, key, n})
	}
}

func validCount(n int) bool { return n >= 0 && n <= maxCount }

func (r *Report) outcomes(raw json.RawMessage, kind, keys string) error {
	if len(raw) == 0 {
		return nil
	}
	var group map[string]json.RawMessage
	if err := platform.ExactObject(raw, keys, &group); err != nil {
		return err
	}
	fields := "ok fail"
	if kind == "tool" {
		fields += " latency"
	}
	for key, b := range group {
		var v struct {
			OK, Fail *int
			Latency  json.RawMessage
		}
		if platform.ExactObject(b, fields, &v) != nil || v.OK == nil || v.Fail == nil || !validCount(*v.OK) || !validCount(*v.Fail) {
			return platform.ErrInvalidJSON
		}
		r.add(kind, key+":ok", *v.OK)
		r.add(kind, key+":fail", *v.Fail)
		if len(v.Latency) > 0 {
			var bins map[string]int
			if err := platform.ExactObject(v.Latency, latency, &bins); err != nil {
				return err
			}
			sum := 0
			for bucket, n := range bins {
				if !validCount(n) {
					return platform.ErrInvalidJSON
				}
				sum += n
				r.add("latency", key+":"+bucket, n)
			}
			if sum != *v.OK+*v.Fail {
				return platform.ErrInvalidJSON
			}
		}
	}
	return nil
}

// Parse validates every nested object before any database work. Only the
// seven completed UTC days still covered by deduplication can be accepted.
func Parse(raw []byte, now time.Time) (Report, error) {
	var w struct {
		Day, DeploymentMode, Version, OS, DurationBucket string
		Launches                                         *int
		Modules, Tools, Funnel                           json.RawMessage
	}
	if platform.ExactObject(raw, "day deploymentMode version os launches durationBucket modules tools funnel", &w) != nil ||
		!profile.ValidDeployment(w.DeploymentMode, w.OS) || !profile.ValidVersion(w.Version) ||
		w.Launches == nil || !validCount(*w.Launches) || !slices.Contains([]string{"<5m", "5-30m", "30m-2h", ">2h"}, w.DurationBucket) {
		return Report{}, platform.ErrInvalidJSON
	}
	day, err := time.Parse(time.DateOnly, w.Day)
	today := now.UTC().Truncate(24 * time.Hour)
	if err != nil || !day.Before(today) || day.Before(today.AddDate(0, 0, -7)) {
		return Report{}, platform.ErrInvalidJSON
	}
	r := Report{Day: w.Day, Mode: w.DeploymentMode, Version: w.Version, OS: w.OS}
	r.add("session", "launches", *w.Launches)
	r.add("duration", w.DurationBucket, 1)
	if len(w.Modules) > 0 {
		var counts map[string]int
		if err = platform.ExactObject(w.Modules, platform.Modules, &counts); err != nil {
			return Report{}, err
		}
		for key, n := range counts {
			if !validCount(n) {
				return Report{}, platform.ErrInvalidJSON
			}
			r.add("module", key, n)
		}
	}
	if err = r.outcomes(w.Tools, "tool", tools); err != nil {
		return Report{}, err
	}
	if err = r.outcomes(w.Funnel, "funnel", stages); err != nil {
		return Report{}, err
	}
	return r, nil
}
