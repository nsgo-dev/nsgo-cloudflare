package cftest

import (
	"encoding/json"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// d1Statement is a statement the demo's Workers run, by what an hour of a busy database has of it.
type d1Statement struct {
	sql  string
	runs float64
	// ms, read, written and returned are those of one run.
	ms, read, written, returned float64
}

// d1Statements are what runs against acme-prod, and less of it against acme-staging.
var d1Statements = []d1Statement{
	{"SELECT events.id, events.kind, users.email\n  FROM events\n  JOIN users ON users.id = events.user_id\n WHERE events.user_id = ?\n ORDER BY events.id DESC\n LIMIT ?", 96, 41.3, 18240, 0, 20},
	{"SELECT * FROM users WHERE id = ?", 2210, 0.21, 1, 0, 1},
	{"SELECT count(*) FROM events WHERE kind = ?", 14, 22.7, 12400, 0, 1},
	{"INSERT INTO events (id, user_id, kind, payload) VALUES (?, ?, ?, ?)", 640, 0.38, 0, 2, 0},
	{"SELECT order_items.sku, sum(quantity) FROM order_items GROUP BY sku", 6, 9.4, 5120, 0, 3},
	{"UPDATE users SET credits = credits - ? WHERE id = ?", 310, 0.29, 1, 1, 0},
	{"SELECT id, email FROM users WHERE email = ?1 LIMIT 1", 480, 0.24, 2, 0, 1},
	{"SELECT * FROM order_items WHERE order_id = ?", 120, 0.33, 3, 0, 3},
	{"SELECT plan, count(*) AS users FROM users GROUP BY plan", 2, 3.1, 240, 0, 3},
	{"DELETE FROM events WHERE id < ?", 1, 14.8, 900, 1800, 0},
	{"INSERT INTO order_items (order_id, sku, quantity, price) VALUES (?, ?, ?, ?)", 42, 0.41, 0, 1, 0},
	{"PRAGMA table_list", 3, 0.6, 0, 0, 0},
}

var d1Asks = regexp.MustCompile(`d1QueriesAdaptiveGroups\(limit: (\d+),.*orderBy: \[(\w+)_DESC\]`)

// d1Insights answers the statements of a period in the order the query asks for, of a database that is busy as an hour of load.
func d1Insights(r *Request, busy float64) Response {
	var in struct {
		Query     string
		Variables struct{ From, To time.Time }
	}
	r.Decode(&in)
	ask := d1Asks.FindStringSubmatch(in.Query)
	groups := []map[string]any{}
	if ask != nil && busy > 0 {
		hours := in.Variables.To.Sub(in.Variables.From).Hours()
		for _, s := range d1Statements {
			// The statements stay below the totals of the metrics, which count all there are.
			runs := math.Ceil(s.runs * hours * busy / 4)
			groups = append(groups, map[string]any{"count": runs, "dimensions": map[string]any{"query": s.sql},
				"sum": map[string]any{"queryDurationMs": s.ms * runs, "rowsRead": s.read * runs, "rowsWritten": s.written * runs, "rowsReturned": s.returned * runs}})
		}
		by := func(g map[string]any) float64 {
			if sum, ok := strings.CutPrefix(ask[2], "sum_"); ok {
				return g["sum"].(map[string]any)[sum].(float64)
			}
			return g["count"].(float64)
		}
		slices.SortStableFunc(groups, func(a, b map[string]any) int { return int(d1Flag(by(a) < by(b)) - d1Flag(by(a) > by(b))) })
		limit, _ := strconv.Atoi(ask[1])
		groups = groups[:min(limit, len(groups))]
	}
	body, _ := json.Marshal(map[string]any{"data": map[string]any{"viewer": map[string]any{"accounts": []any{map[string]any{"groups": groups}}}}, "errors": nil})
	return Raw("application/json", body)
}

// d1Recommended are the indexes suggested for acme-prod.
func d1Recommended() []map[string]any {
	item := func(id, priority, summary, reasoning, sql string, statements ...int) map[string]any {
		var impacted []map[string]any
		for _, i := range statements {
			s := d1Statements[i]
			runs := math.Ceil(s.runs * 24 / 4)
			impacted = append(impacted, map[string]any{"query": s.sql, "metrics": map[string]any{"execution_count": runs, "total_rows_read": runs * s.read, "total_rows_written": runs * s.written, "p95_query_duration_ms": s.ms * 1.6}})
		}
		return map[string]any{"id": id, "database_id": D1DatabaseID, "database_name": "acme-prod", "generated_at": demoTime.Add(-7 * time.Hour), "query_window": map[string]any{"from": demoTime.Add(-32 * time.Hour), "to": demoTime.Add(-8 * time.Hour)},
			"type": "index_suggestion", "priority": priority, "summary": summary, "reasoning": reasoning, "suggestions": []map[string]any{{"kind": "index_creation", "sql": sql}}, "impacted_queries": impacted}
	}
	return []map[string]any{
		item("9f8a7b6c-5d4e-4a21-9234-6f7890abcdef", "high", "Create an index on events.user_id", "The query filters events by user_id and scans the whole table.", "CREATE INDEX idx_events_user_id ON events(user_id);", 0),
		item("2b1c9d3e-7f40-4c55-8d17-0a6e5b4c3d21", "low", "Create an index on events.kind", "Counting events of one kind reads every row.", "CREATE INDEX idx_events_kind ON events(kind);", 2),
	}
}

// d1Unbound reports whether sql has more parameters than values came with it.
func d1Unbound(sql string, values int) bool {
	quote := byte(0)
	for i := 0; i < len(sql); i++ {
		switch c := sql[i]; {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '\'' || c == '"':
			quote = c
		case c == '?':
			values--
		}
	}
	return values < 0
}

// explain is the plan of a SELECT from a table, or of a change of one: there are no indexes but the keys.
func (d *d1Database) explain(sql string) (any, d1Error) {
	at, word := d1Outside(sql+" ", " FROM ", "\nFROM ", "  FROM ", "UPDATE ", "INTO ")
	rows := [][]any{}
	if at >= 0 {
		name, rest := d1Name(sql[at+len(word):])
		t := d.table(name)
		if t == nil {
			return nil, d1Error("no such table: " + name)
		}
		plan := "SCAN " + t.name
		if i, _ := d1Outside(" "+rest, " WHERE ", "\nWHERE "); i >= 0 {
			if column, after := d1Name(rest[i+len("WHERE "):]); strings.HasPrefix(after, "=") {
				if c := t.column(column[strings.LastIndexByte(column, '.')+1:]); c >= 0 && t.columns[c].key == 1 {
					plan = "SEARCH " + t.name + " USING INTEGER PRIMARY KEY (rowid=?)"
				}
			}
		}
		rows = append(rows, []any{2, 0, 216, plan})
	}
	return d1Answer([]string{"id", "parent", "notused", "detail"}, rows, 0, 0), ""
}
