package cftest

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// workersCronRuns answers the past runs of the scripts' cron triggers: those of the last hours and weeks, of which a few failed.
func workersCronRuns(s *Server, find func(name string) *workersDemo) {
	s.HandleGraphQL("workersInvocationsScheduled", func(r *Request) Response {
		var in struct{ Variables map[string]string }
		r.Decode(&in)
		answer := map[string]any{}
		for i := 0; in.Variables[fmt.Sprint("t", i+1)] != ""; i++ {
			from, _ := time.Parse(time.RFC3339, in.Variables[fmt.Sprint("t", i+1)])
			to, _ := time.Parse(time.RFC3339, in.Variables[fmt.Sprint("t", i)])
			if to.Sub(from) > 7*24*time.Hour {
				return graph(nil, "query time range is too large. Time range can't be wider than 1w")
			}
			runs := []map[string]any{}
			if d := find(in.Variables["script"]); d != nil && in.Variables["account"] == AccountID {
				runs = d.cronRuns(from, to)
			}
			answer[fmt.Sprint("w", i)] = runs
		}
		return workersGraph(answer)
	})
}

// cronRuns are the runs that began from from on and before to, the newest first and 100 at most.
func (d *workersDemo) cronRuns(from, to time.Time) []map[string]any {
	runs := []map[string]any{}
	for at := to.Truncate(time.Minute); !at.Before(from) && len(runs) < 100; at = at.Add(-time.Minute) {
		// A run begins a little after its minute.
		started := at.Add(9 * time.Second)
		for _, cron := range d.ran {
			if !workersDue(cron, at) || !started.Before(to) {
				continue
			}
			half := at.Unix() / 1800
			status, cpu := "success", 2900+half%7*130
			switch {
			case half%29 == 4:
				status = "scriptThrewException"
			case half%97 == 11:
				status, cpu = "exceededResources", 30_000_000
			}
			runs = append(runs, map[string]any{"cron": cron, "datetime": started, "scheduledDatetime": at, "status": status, "cpuTimeUs": cpu})
		}
	}
	return runs
}

// workersDue reports whether a trigger of the demo's runs at t: its fields are stars, steps, numbers and days' names.
func workersDue(cron string, t time.Time) bool {
	now := []int{t.Minute(), t.Hour(), t.Day(), int(t.Month()), int(t.Weekday()) + 1}
	for i, field := range strings.Fields(cron) {
		step, steps := strings.CutPrefix(field, "*/")
		n, err := strconv.Atoi(step)
		if err != nil {
			n = slices.Index([]string{"", "SUN", "MON", "TUE", "WED", "THU", "FRI", "SAT"}, field)
		}
		if field != "*" && (steps && now[i]%n != 0 || !steps && now[i] != n) {
			return false
		}
	}
	return true
}
