package cftest

import (
	"encoding/json"
	"math"
	"strings"
	"time"
)

// metricGroups answers a query of hours or days, from and to its variables of those names, with the groups that each makes of every one: load is about 1 for a busy hour, and as many times that for a day, and ago how many days before the last one it is. whole are the groups of all of it, for a query that asks for them too.
func metricGroups(r *Request, each func(i int, load, ago float64) []map[string]any, whole ...map[string]any) Response {
	var in struct {
		Query     string
		Variables struct{ From, To string }
	}
	r.Decode(&in)
	step, layout, hours := time.Hour, time.RFC3339, 1.0
	if !strings.Contains(in.Query, "datetimeHour") {
		step, layout, hours = 24*time.Hour, time.DateOnly, 17
	}
	start, _ := time.Parse(time.RFC3339, in.Variables.From)
	end, _ := time.Parse(time.RFC3339, in.Variables.To)
	groups := []map[string]any{}
	last := int(end.Sub(start) / step)
	for i := range last + 1 {
		at := start.Add(time.Duration(i) * step)
		// Busy by day and calm by night, and never twice the same.
		load := hours * (0.55 + 0.35*math.Sin(float64(at.Hour()-9)*math.Pi/12) + 0.1*float64(i*7%10)/10)
		for _, g := range each(i, load, float64(last-i)*step.Hours()/24) {
			dimensions, _ := g["dimensions"].(map[string]any)
			if dimensions == nil {
				dimensions = map[string]any{}
			}
			dimensions["time"] = at.Format(layout)
			g["dimensions"] = dimensions
			groups = append(groups, g)
		}
	}
	answer := map[string]any{"groups": groups}
	if strings.Contains(in.Query, "whole:") {
		answer["whole"] = append([]map[string]any{}, whole...)
	}
	body, _ := json.Marshal(map[string]any{"data": map[string]any{"viewer": map[string]any{"accounts": []any{answer}}}, "errors": nil})
	return Raw("application/json", body)
}
