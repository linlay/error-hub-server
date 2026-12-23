package usage

import (
	"context"
	"database/sql"
	"net/url"
	"strconv"
	"time"

	"github.com/linlay/error-hub-server/internal/modules/profile"
	"github.com/linlay/error-hub-server/internal/platform"
)

// DeviceDays counts distinct installations within each UTC day. Daily digests
// deliberately cannot answer how many unique people used a feature in a month.
type Bin struct {
	Kind       string `json:"kind"`
	Key        string `json:"key"`
	Events     int64  `json:"events"`
	DeviceDays int64  `json:"deviceDays"`
}
type Summary struct {
	From string `json:"from"`
	To   string `json:"to"`
	Bins []Bin  `json:"bins"`
}

func Query(ctx context.Context, db *sql.DB, project, view string, q url.Values, now time.Time) (Summary, error) {
	days := 30
	filter := ""
	var dimensions []any
	for key, values := range q {
		if len(values) != 1 {
			return Summary{}, platform.ErrInvalidJSON
		}
		value := values[0]
		switch key {
		case "days":
			days, _ = strconv.Atoi(value)
			if days != 7 && days != 30 && days != 90 && days != 180 {
				return Summary{}, platform.ErrInvalidJSON
			}
			continue
		case "version":
			if !profile.ValidVersion(value) {
				return Summary{}, platform.ErrInvalidJSON
			}
			filter += " AND version=?"
		case "os":
			if !profile.ValidOS(value) {
				return Summary{}, platform.ErrInvalidJSON
			}
			filter += " AND os=?"
		case "deploymentMode":
			if !profile.ValidMode(value) {
				return Summary{}, platform.ErrInvalidJSON
			}
			filter += " AND deployment_mode=?"
		default:
			return Summary{}, platform.ErrInvalidJSON
		}
		dimensions = append(dimensions, value)
	}
	now = now.UTC()
	data := Summary{From: now.AddDate(0, 0, -days).Format(time.DateOnly), To: now.AddDate(0, 0, -1).Format(time.DateOnly), Bins: []Bin{}}
	args := append([]any{project, data.From, data.To}, dimensions...)
	base := " FROM usage_daily WHERE project_id=? AND day BETWEEN ? AND ?" + filter
	sqlText := "SELECT metric_type,metric_key,sum(events),sum(devices)" + base
	if view == "modules" {
		sqlText += " AND metric_type IN ('session','module') GROUP BY 1,2 ORDER BY 4 DESC,3 DESC,2"
	} else {
		sqlText += " GROUP BY 1,2"
		for _, dimension := range []string{"day", "version", "deployment_mode"} {
			sqlText += " UNION ALL SELECT '" + dimension + "'," + dimension + ",sum(events),sum(devices)" + base + " AND metric_type='session' GROUP BY 2"
			args = append(args, args[:3+len(dimensions)]...)
		}
		sqlText += " ORDER BY 1,4 DESC,2"
	}
	rows, err := db.QueryContext(ctx, sqlText, args...)
	if err != nil {
		return Summary{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var b Bin
		if err = rows.Scan(&b.Kind, &b.Key, &b.Events, &b.DeviceDays); err != nil {
			return Summary{}, err
		}
		data.Bins = append(data.Bins, b)
	}
	return data, rows.Err()
}
