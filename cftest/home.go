package cftest

import (
	"regexp"
	"slices"
	"strings"
	"time"
)

// zoneTags are the zones that a query lists.
var zoneTags = regexp.MustCompile(`"([0-9a-f]{32})"`)

// homeTraffic answers for up to ten zones at once, in the order of their IDs as Cloudflare does. The demo's own has most of the visitors and all of the failures.
func homeTraffic(query string, variables map[string]string) Response {
	since, err := time.Parse(time.RFC3339, variables["since"])
	until, err2 := time.Parse(time.RFC3339, variables["until"])
	if err != nil || err2 != nil {
		return graph(nil, "cannot parse filter")
	}
	tags := zoneTags.FindAllStringSubmatch(query, -1)
	if len(tags) > 10 {
		return graph(nil, "too many zones")
	}
	slices.SortFunc(tags, func(a, b []string) int { return strings.Compare(a[1], b[1]) })
	all := 0
	for t := since; t.Before(until); t = t.Add(time.Hour) {
		all += int(visits(t, time.Hour))
	}
	zones := []any{}
	for i, tag := range tags {
		count, parts := all, trafficMaps["responseStatusMap"]
		if tag[1] != ZoneID {
			count, parts = all/(40*(i+1)), parts[:4]
		}
		var statuses []any
		for _, p := range parts {
			statuses = append(statuses, map[string]any{"status": p.name, "count": count * p.of / 10_000})
		}
		zones = append(zones, map[string]any{"zoneTag": tag[1], "hours": []any{map[string]any{"sum": map[string]any{"requests": count, "responseStatusMap": statuses}}}})
	}
	return graph(map[string]any{"viewer": map[string]any{"zones": zones}}, "")
}
