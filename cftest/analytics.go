package cftest

import (
	"encoding/json"
	"math"
	"strings"
	"time"
)

// overTime answers a query for a dataset's hours or days between from and to with the groups each gives for them. busy is how much there is to do then, about 1 at noon, and hours how many such hours the group is of. The groups' time goes by the name time, as the clients ask for it.
func overTime(query, from, to string, each func(at time.Time, i int, busy, hours float64) []map[string]any) Response {
	return analytics(map[string]any{"groups": groupsOver(query, from, to, each)})
}

// analytics answers with an account's datasets by their names in the query.
func analytics(datasets map[string]any) Response {
	body, _ := json.Marshal(map[string]any{"data": map[string]any{"viewer": map[string]any{"accounts": []any{datasets}}}, "errors": nil})
	return Raw("application/json", body)
}

// groupsOver are the groups overTime answers with.
func groupsOver(query, from, to string, each func(at time.Time, i int, busy, hours float64) []map[string]any) []map[string]any {
	dimension, step, layout, hours := "time: datetimeHour", time.Hour, time.RFC3339, 1.0
	if !strings.Contains(query, dimension) {
		step, layout, hours = 24*time.Hour, time.DateOnly, 17
	}
	start, _ := time.Parse(time.RFC3339, from)
	end, _ := time.Parse(time.RFC3339, to)
	groups := []map[string]any{}
	for i := 0; !start.Add(time.Duration(i) * step).After(end); i++ {
		at := start.Add(time.Duration(i) * step)
		// Busy by day and calm by night, and never twice the same.
		busy := 0.55 + 0.35*math.Sin(float64(at.Hour()-6)*math.Pi/12) + 0.1*float64(i*7%10)/10
		for _, g := range each(at, i, busy, hours) {
			dimensions, _ := g["dimensions"].(map[string]any)
			if dimensions == nil {
				dimensions = map[string]any{}
			}
			dimensions["time"] = at.Format(layout)
			g["dimensions"] = dimensions
			groups = append(groups, g)
		}
	}
	return groups
}
