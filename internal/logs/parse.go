package logs

import (
	"encoding/json"
	"strconv"
	"time"
)

// ParseEntry converts one journalctl JSON line into an Entry.
// journald is not consistent about field types: PRIORITY and timestamps are
// usually strings, and MESSAGE can be a string or a JSON array of bytes.
// A line that is not JSON becomes a single error entry instead of failing the follower.
func ParseEntry(line []byte, source Source) Entry {
	var raw map[string]any
	if err := json.Unmarshal(line, &raw); err != nil {
		return Entry{
			SourceID:   source.ID,
			SourceName: source.Name,
			Unit:       source.SystemdUnit,
			Timestamp:  time.Now().UTC(),
			Priority:   -1,
			Message:    "malformed journald JSON entry",
		}
	}
	priority, ok := parseInt(raw["PRIORITY"])
	if !ok {
		priority = -1
	}
	ts := time.Now().UTC()
	if micros, ok := parseInt64(raw["__REALTIME_TIMESTAMP"]); ok {
		ts = time.Unix(0, micros*1000).UTC()
	}
	return Entry{
		SourceID:   source.ID,
		SourceName: source.Name,
		Unit:       firstString(raw["_SYSTEMD_UNIT"], source.SystemdUnit),
		Timestamp:  ts,
		Priority:   priority,
		ProcessID:  firstString(raw["_PID"], ""),
		Identifier: firstString(raw["SYSLOG_IDENTIFIER"], firstString(raw["_COMM"], "")),
		Message:    messageString(raw["MESSAGE"]),
	}
}

func messageString(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	if v == nil {
		return ""
	}
	b, err := json.Marshal(v)
	if err != nil {
		return "[unsupported journal message]"
	}
	return string(b)
}

func firstString(v any, fallback string) string {
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return strconv.FormatInt(int64(x), 10)
	case json.Number:
		return x.String()
	default:
		return fallback
	}
}

func parseInt(v any) (int, bool) {
	n, ok := parseInt64(v)
	return int(n), ok
}

func parseInt64(v any) (int64, bool) {
	switch x := v.(type) {
	case string:
		n, err := strconv.ParseInt(x, 10, 64)
		return n, err == nil
	case float64:
		return int64(x), true
	case json.Number:
		n, err := x.Int64()
		return n, err == nil
	default:
		return 0, false
	}
}
