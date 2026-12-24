package gateway

import (
	"database/sql"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/linlay/error-hub-server/internal/modules/profile"
	"github.com/linlay/error-hub-server/internal/platform"
)

type versionQualityPeriod struct {
	Days                          int    `json:"days"`
	From                          string `json:"from"`
	To                            string `json:"to"`
	FromMs                        int64  `json:"fromMs"`
	ToMs                          int64  `json:"toMs"`
	StartupFrom                   string `json:"startupFrom"`
	StartupTo                     string `json:"startupTo"`
	ActiveInstallationsSince      string `json:"activeInstallationsSince"`
	ActiveInstallationsIncomplete bool   `json:"activeInstallationsIncomplete"`
	ErrorTruncated                bool   `json:"errorTruncated"`
	ErrorEarliestAt               *int64 `json:"errorEarliestAt"`
	ErrorRetainedEvents           int    `json:"errorRetainedEvents"`
}

type versionQualityTotals struct {
	ActiveInstallations   int    `json:"activeInstallations"`
	Events                int    `json:"events"`
	AffectedInstallations int    `json:"affectedInstallations"`
	StartupAttempts       *int64 `json:"startupAttempts"`
	StartupReady          *int64 `json:"startupReady"`
}

type versionQualityRow struct {
	Version               string `json:"version"`
	ActiveInstallations   int    `json:"activeInstallations"`
	Events                int    `json:"events"`
	AffectedInstallations int    `json:"affectedInstallations"`
	StartupAttempts       *int64 `json:"startupAttempts"`
	StartupReady          *int64 `json:"startupReady"`
	HasProfileData        bool   `json:"hasProfileData"`
	HasErrorData          bool   `json:"hasErrorData"`
	HasStartupData        bool   `json:"hasStartupData"`
}

type versionQualityResponse struct {
	Period versionQualityPeriod `json:"period"`
	Totals versionQualityTotals `json:"totals"`
	Items  []versionQualityRow  `json:"items"`
}

var serviceVersionIdentifier = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$`)

func compareVersionsDesc(a, b string) bool {
	pa, pb := parseSemverParts(a), parseSemverParts(b)
	if pa.valid && pb.valid {
		for i := range 3 {
			if pa.nums[i] != pb.nums[i] {
				return pa.nums[i] > pb.nums[i]
			}
		}
		if (pa.pre == "") != (pb.pre == "") {
			return pa.pre == ""
		}
		if pa.pre != pb.pre {
			return pa.pre > pb.pre
		}
		return pa.preNum > pb.preNum
	}
	return a > b
}

type semverParts struct {
	valid  bool
	nums   [3]int
	pre    string
	preNum int
}

func parseSemverParts(v string) semverParts {
	core, pre, hasPre := strings.Cut(v, "-")
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return semverParts{}
	}
	var out semverParts
	for i := range 3 {
		n, err := strconv.Atoi(parts[i])
		if err != nil {
			return semverParts{}
		}
		out.nums[i] = n
	}
	if hasPre {
		tag, numStr, ok := strings.Cut(pre, ".")
		if !ok {
			return semverParts{}
		}
		n, err := strconv.Atoi(numStr)
		if err != nil {
			return semverParts{}
		}
		out.pre, out.preNum = tag, n
	}
	out.valid = true
	return out
}

func (h *Hub) versionQuality(w http.ResponseWriter, r *http.Request) {
	p, ok := h.permittedProject(w, r)
	if !ok {
		return
	}
	if len(r.URL.RawQuery) > 256 {
		telemetryError(w, platform.ErrInvalidJSON)
		return
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		telemetryError(w, platform.ErrInvalidJSON)
		return
	}
	days := 7
	filterVersion := ""
	for key, values := range q {
		if len(values) != 1 || values[0] == "" {
			telemetryError(w, platform.ErrInvalidJSON)
			return
		}
		switch key {
		case "days":
			n, convErr := strconv.Atoi(values[0])
			if convErr != nil || (n != 7 && n != 30) {
				telemetryError(w, platform.ErrInvalidJSON)
				return
			}
			days = n
		case "version":
			v := values[0]
			if p.Kind == "service" {
				if !serviceVersionIdentifier.MatchString(v) {
					telemetryError(w, platform.ErrInvalidJSON)
					return
				}
			} else if !profile.ValidVersion(v) {
				telemetryError(w, platform.ErrInvalidJSON)
				return
			}
			filterVersion = v
		default:
			telemetryError(w, platform.ErrInvalidJSON)
			return
		}
	}

	now := p.gateway.reportNow().UTC()
	today := now.Truncate(24 * time.Hour)
	fromTime := today.AddDate(0, 0, 1-days)
	toTime := today.AddDate(0, 0, 1)
	fromDay := fromTime.Format(time.DateOnly)
	toDay := today.Format(time.DateOnly)
	startupFrom := today.AddDate(0, 0, -days).Format(time.DateOnly)
	startupTo := today.AddDate(0, 0, -1).Format(time.DateOnly)

	ctx := r.Context()
	tx, err := h.reader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		storageFailure(w)
		return
	}
	defer tx.Rollback()

	var historySince string
	if err = tx.QueryRowContext(ctx, "SELECT value FROM catalog_meta WHERE key='version_history_since'").Scan(&historySince); err != nil && err != sql.ErrNoRows {
		storageFailure(w)
		return
	}
	if historySince == "" {
		historySince = toDay
	}

	activeByVersion := map[string]int{}
	rows, err := tx.QueryContext(ctx, `SELECT version, count(DISTINCT device_hash)
 FROM client_profile_version_seen WHERE project_id=? AND day BETWEEN ? AND ? GROUP BY version`, p.ID, fromDay, toDay)
	if err != nil {
		storageFailure(w)
		return
	}
	for rows.Next() {
		var ver string
		var n int
		if err = rows.Scan(&ver, &n); err != nil {
			rows.Close()
			storageFailure(w)
			return
		}
		activeByVersion[ver] = n
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		storageFailure(w)
		return
	}
	rows.Close()

	var totalActive int
	if filterVersion != "" {
		totalActive = activeByVersion[filterVersion]
	} else if err = tx.QueryRowContext(ctx, `SELECT count(DISTINCT device_hash)
 FROM client_profile_version_seen WHERE project_id=? AND day BETWEEN ? AND ?`, p.ID, fromDay, toDay).Scan(&totalActive); err != nil {
		storageFailure(w)
		return
	}

	type startupPair struct{ attempts, ready int64 }
	startupByVersion := map[string]startupPair{}
	sRows, err := tx.QueryContext(ctx, `SELECT version, sum(attempts), sum(ready)
 FROM usage_startup_daily WHERE project_id=? AND day BETWEEN ? AND ? GROUP BY version`, p.ID, startupFrom, startupTo)
	if err != nil {
		storageFailure(w)
		return
	}
	for sRows.Next() {
		var ver string
		var attempts, ready int64
		if err = sRows.Scan(&ver, &attempts, &ready); err != nil {
			sRows.Close()
			storageFailure(w)
			return
		}
		startupByVersion[ver] = startupPair{attempts: attempts, ready: ready}
	}
	if err = sRows.Err(); err != nil {
		sRows.Close()
		storageFailure(w)
		return
	}
	sRows.Close()

	errReport, err := p.gateway.desktopErrors.VersionQualitySummary(ctx, fromTime.UnixMilli(), toTime.UnixMilli(), now)
	if err != nil {
		storageFailure(w)
		return
	}
	errByVersion := map[string][2]int{}
	for _, ev := range errReport.Versions {
		errByVersion[ev.Version] = [2]int{ev.Events, ev.AffectedInstallations}
	}

	versionSet := map[string]struct{}{}
	for v := range activeByVersion {
		versionSet[v] = struct{}{}
	}
	for v := range errByVersion {
		versionSet[v] = struct{}{}
	}
	for v := range startupByVersion {
		versionSet[v] = struct{}{}
	}
	versions := make([]string, 0, len(versionSet))
	for v := range versionSet {
		if filterVersion != "" && v != filterVersion {
			continue
		}
		versions = append(versions, v)
	}
	sort.Slice(versions, func(i, j int) bool { return compareVersionsDesc(versions[i], versions[j]) })

	resp := versionQualityResponse{
		Period: versionQualityPeriod{
			Days:                          days,
			From:                          fromDay,
			To:                            toDay,
			FromMs:                        fromTime.UnixMilli(),
			ToMs:                          toTime.UnixMilli(),
			StartupFrom:                   startupFrom,
			StartupTo:                     startupTo,
			ActiveInstallationsSince:      historySince,
			ActiveInstallationsIncomplete: fromDay < historySince,
			ErrorTruncated:                errReport.Truncated,
			ErrorEarliestAt:               errReport.EarliestRetainedAt,
			ErrorRetainedEvents:           errReport.RetainedEvents,
		},
		Totals: versionQualityTotals{
			ActiveInstallations:   totalActive,
			Events:                errReport.TotalEvents,
			AffectedInstallations: errReport.AffectedInstallations,
		},
		Items: make([]versionQualityRow, 0, len(versions)),
	}

	var totalAttempts, totalReady int64
	hasAnyStartup := false
	for _, v := range versions {
		active, hasProfile := activeByVersion[v]
		evCounts, hasErr := errByVersion[v]
		row := versionQualityRow{
			Version:               v,
			ActiveInstallations:   active,
			Events:                evCounts[0],
			AffectedInstallations: evCounts[1],
			HasProfileData:        hasProfile,
			HasErrorData:          hasErr,
		}
		if sp, hasStartup := startupByVersion[v]; hasStartup {
			a, rd := sp.attempts, sp.ready
			row.StartupAttempts = &a
			row.StartupReady = &rd
			row.HasStartupData = true
			totalAttempts += a
			totalReady += rd
			hasAnyStartup = true
		}
		resp.Items = append(resp.Items, row)
	}
	if filterVersion != "" {
		evCounts := errByVersion[filterVersion]
		resp.Totals.Events = evCounts[0]
		resp.Totals.AffectedInstallations = evCounts[1]
	}
	if hasAnyStartup {
		resp.Totals.StartupAttempts = &totalAttempts
		resp.Totals.StartupReady = &totalReady
	}
	writeJSON(w, 200, resp)
}
