package cftest

import (
	"cmp"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

func init() { services = append(services, analyticsEngineData) }

// enginePoint is a stored data point by the names of its columns: a string, a float64 or a time.Time each.
type enginePoint map[string]any

// engineColumns are the columns that every dataset has, in their order.
var engineColumns = func() []string {
	columns := []string{"dataset", "timestamp", "_sample_interval", "index1"}
	for _, kind := range []string{"blob", "double"} {
		for i := range 20 {
			columns = append(columns, kind+strconv.Itoa(i+1))
		}
	}
	return columns
}()

// engineData has the data points that three Workers wrote in the last eight days, the last first.
func engineData(now time.Time) map[string][]enginePoint {
	sets := map[string][]enginePoint{}
	write := func(dataset string, i int, every time.Duration, index string, blobs []string, doubles ...float64) {
		p := enginePoint{"dataset": dataset, "timestamp": now.Add(-time.Duration(i)*every - time.Duration(i*i%37)*time.Second), "_sample_interval": 1.0, "index1": index}
		if index == "acme-shop" {
			// The busiest index is the one that is sampled.
			p["_sample_interval"] = 10.0
		}
		for _, c := range engineColumns[4:] {
			if strings.HasPrefix(c, "blob") {
				p[c] = ""
			} else {
				p[c] = 0.0
			}
		}
		for j, blob := range blobs {
			p["blob"+strconv.Itoa(j+1)] = blob
		}
		for j, double := range doubles {
			p["double"+strconv.Itoa(j+1)] = double
		}
		sets[dataset] = append(sets[dataset], p)
	}
	tenants, countries := []string{"acme-shop", "northwind", "acme-shop", "globex"}, []string{"DE", "US", "JP", "FR", "BR"}
	for i := range 600 {
		path, status := []string{"/v1/orders", "/v1/products", "/v1/cart"}[i%3], 200.0
		if i%29 == 7 {
			status = 503
		}
		write("api_events", i, 19*time.Minute, tenants[i%4], []string{path, []string{"GET", "POST"}[i%7/5], countries[i*i%5]}, 12.5+float64(i*7%83), status)
	}
	for i := range 90 {
		write("checkout_steps", i, 2*time.Hour, "shop.example.com", []string{[]string{"cart", "address", "payment", "done"}[i%4], countries[i%5]}, 19.9+float64(i%6)*10)
	}
	for i := range 140 {
		write("page_speed", i, 80*time.Minute, "www.example.com", []string{[]string{"/", "/pricing", "/docs"}[i%3], []string{"mobile", "desktop"}[i%2]}, 900+float64(i*31%700))
	}
	return sets
}

var (
	engineSelect   = regexp.MustCompile(`(?i)^SELECT (.+?)(?: FROM (\S+))?(?: WHERE (.+?))?(?: GROUP BY (.+?))?(?: ORDER BY (.+?))?(?: LIMIT (\d+|ALL))?$`)
	engineAlias    = regexp.MustCompile(`(?i)^(.+) AS (\w+)$`)
	engineCall     = regexp.MustCompile(`^(\w+)\((.*)\)$`)
	engineInterval = regexp.MustCompile(`(?i)INTERVAL '(\d+)' (DAY|HOUR|MINUTE)$`)
	engineCompare  = regexp.MustCompile(`^(\w+) ?(>=|<=|!=|=|>|<) ?(.+)$`)
	engineComment  = regexp.MustCompile(`--[^\n]*`)
)

// engineLong is a time an INTERVAL names, 0 for one it does not.
func engineLong(s string) time.Duration {
	m := engineInterval.FindStringSubmatch(s)
	if m == nil {
		return 0
	}
	n, _ := strconv.Atoi(m[1])
	return time.Duration(n) * map[string]time.Duration{"DAY": 24 * time.Hour, "HOUR": time.Hour, "MINUTE": time.Minute}[strings.ToUpper(m[2])]
}

// engineValue is what an expression has for a group of data points, with the type that the engine gives it.
func engineValue(expr string, points []enginePoint) (value any, kind string, err error) {
	if parts := d1Parts(expr, " / "); len(parts) == 2 {
		a, _, errA := engineValue(parts[0], points)
		b, _, errB := engineValue(parts[1], points)
		x, okA := a.(float64)
		y, okB := b.(float64)
		if err := cmp.Or(errA, errB); err != nil || !okA || !okB {
			return nil, "", cmp.Or(err, fmt.Errorf("cannot divide %s", expr))
		}
		if y == 0 {
			return nil, "Float64", nil
		}
		return x / y, "Float64", nil
	}
	if n, err := strconv.ParseFloat(expr, 64); err == nil {
		return n, "Float64", nil
	}
	if text, ok := strings.CutPrefix(expr, "'"); ok && strings.HasSuffix(text, "'") {
		return strings.TrimSuffix(text, "'"), "String", nil
	}
	if slices.Contains(engineColumns, expr) {
		kind = "String"
		switch {
		case expr == "timestamp":
			kind = "DateTime"
		case expr == "_sample_interval":
			kind = "UInt32"
		case strings.HasPrefix(expr, "double"):
			kind = "Float64"
		}
		if len(points) == 0 {
			return nil, kind, nil
		}
		return points[0][expr], kind, nil
	}
	call := engineCall.FindStringSubmatch(expr)
	if call == nil {
		return nil, "", fmt.Errorf("unknown column: %s", expr)
	}
	switch name := strings.ToUpper(call[1]); name {
	case "COUNT":
		return float64(len(points)), "UInt64", nil
	case "TOSTARTOFINTERVAL":
		long := engineLong(call[2])
		if !strings.HasPrefix(call[2], "timestamp,") || long == 0 {
			break
		}
		if len(points) == 0 {
			return nil, "DateTime", nil
		}
		return points[0]["timestamp"].(time.Time).Truncate(long), "DateTime", nil
	case "SUM", "AVG", "MIN", "MAX":
		kind = "Float64"
		if name == "SUM" && call[2] == "_sample_interval" {
			kind = "UInt64"
		}
		sum, least, most := 0.0, math.Inf(1), math.Inf(-1)
		for _, p := range points {
			n := 1.0
			for _, factor := range d1Parts(call[2], "*") {
				x, ok := p[factor].(float64)
				if !ok {
					return nil, "", fmt.Errorf("%s takes numbers, not %s", name, factor)
				}
				n *= x
			}
			sum, least, most = sum+n, min(least, n), max(most, n)
		}
		if len(points) == 0 {
			return nil, kind, nil
		}
		return map[string]float64{"SUM": sum, "AVG": sum / float64(len(points)), "MIN": least, "MAX": most}[name], kind, nil
	}
	return nil, "", fmt.Errorf("unknown function: %s", call[1])
}

// engineMatches reports whether p is what every part of where asks for.
func engineMatches(where string, p enginePoint, now time.Time) (bool, error) {
	for _, part := range d1Parts(where, " AND ") {
		m := engineCompare.FindStringSubmatch(part)
		if m == nil || p[m[1]] == nil {
			return false, fmt.Errorf("unknown condition: %s", part)
		}
		by := 0
		switch have := p[m[1]].(type) {
		case time.Time:
			long := engineLong(m[3])
			if !strings.HasPrefix(strings.ToUpper(m[3]), "NOW() - ") || long == 0 {
				return false, fmt.Errorf("unknown time: %s", m[3])
			}
			by = have.Compare(now.Add(-long))
		case float64:
			n, err := strconv.ParseFloat(m[3], 64)
			if err != nil {
				return false, fmt.Errorf("%s is a number", m[1])
			}
			by = cmp.Compare(have, n)
		case string:
			by = strings.Compare(have, strings.Trim(m[3], "'"))
		}
		if !map[string]bool{">=": by >= 0, "<=": by <= 0, "!=": by != 0, "=": by == 0, ">": by > 0, "<": by < 0}[m[2]] {
			return false, nil
		}
	}
	return true, nil
}

// engineRun answers one statement as FORMAT JSON does.
func engineRun(sets map[string][]enginePoint, sql string, now time.Time) (Response, error) {
	type column struct {
		Name string `json:"name"`
		Type string `json:"type"`
	}
	answer := func(columns []column, rows []map[string]any) (Response, error) {
		// There is no envelope around the answer.
		body, err := json.Marshal(map[string]any{"meta": columns, "data": append([]map[string]any{}, rows...), "rows": len(rows)})
		return Raw("application/json", body), err
	}
	if strings.EqualFold(sql, "SHOW TABLES") {
		rows := []map[string]any{}
		for name := range sets {
			rows = append(rows, map[string]any{"dataset": name, "type": "dataset"})
		}
		return answer([]column{{"dataset", "String"}, {"type", "String"}}, rows)
	}
	m := engineSelect.FindStringSubmatch(sql)
	if m == nil {
		return Response{}, fmt.Errorf("only SELECT and SHOW statements are supported, not: %s", sql)
	}
	points := []enginePoint{{}}
	if m[2] != "" {
		name, quoted := strings.CutPrefix(m[2], `"`)
		name = strings.TrimSuffix(name, `"`)
		if !quoted && strings.Contains(name, "-") {
			return Response{}, fmt.Errorf("unexpected token: -")
		}
		all, ok := sets[name]
		if !ok {
			return Response{}, fmt.Errorf("unknown table: %s", m[2])
		}
		points = slices.Clone(all)
	}
	if m[3] != "" {
		kept := []enginePoint{}
		for _, p := range points {
			ok, err := engineMatches(m[3], p, now)
			if err != nil {
				return Response{}, err
			}
			if ok {
				kept = append(kept, p)
			}
		}
		points = kept
	}
	names, exprs := []string{}, map[string]string{}
	aggregates := false
	for _, item := range d1Parts(m[1], ",") {
		if item == "*" {
			for _, c := range engineColumns {
				names, exprs[c] = append(names, c), c
			}
			continue
		}
		name, expr := item, item
		if as := engineAlias.FindStringSubmatch(item); as != nil {
			expr, name = as[1], as[2]
		}
		names, exprs[name] = append(names, name), expr
		upper := strings.ToUpper(expr)
		aggregates = aggregates || slices.ContainsFunc([]string{"COUNT(", "SUM(", "AVG(", "MIN(", "MAX("}, func(f string) bool { return strings.Contains(upper, f) })
	}
	expr := func(name string) string { return cmp.Or(exprs[name], name) }
	groups := [][]enginePoint{}
	switch {
	case m[4] != "":
		at := map[string]int{}
		for _, p := range points {
			key := ""
			for _, by := range d1Parts(m[4], ",") {
				v, _, err := engineValue(expr(by), []enginePoint{p})
				if err != nil {
					return Response{}, err
				}
				key += fmt.Sprint(v) + "\n"
			}
			i, ok := at[key]
			if !ok {
				i = len(groups)
				at[key], groups = i, append(groups, nil)
			}
			groups[i] = append(groups[i], p)
		}
	case aggregates:
		groups = append(groups, points)
	default:
		for _, p := range points {
			groups = append(groups, []enginePoint{p})
		}
	}
	if m[5] != "" {
		by, down := strings.CutSuffix(strings.TrimSuffix(m[5], " ASC"), " DESC")
		if _, _, err := engineValue(expr(by), nil); err != nil {
			return Response{}, err
		}
		slices.SortStableFunc(groups, func(a, b []enginePoint) int {
			x, _, _ := engineValue(expr(by), a)
			y, _, _ := engineValue(expr(by), b)
			order := 0
			switch x := x.(type) {
			case time.Time:
				order = x.Compare(y.(time.Time))
			case float64:
				order = cmp.Compare(x, y.(float64))
			case string:
				order = strings.Compare(x, y.(string))
			}
			if down {
				return -order
			}
			return order
		})
	}
	if n, err := strconv.Atoi(m[6]); err == nil {
		groups = groups[:min(n, len(groups))]
	}
	columns, rows := make([]column, len(names)), make([]map[string]any, len(groups))
	for i, name := range names {
		_, kind, err := engineValue(exprs[name], nil)
		if err != nil {
			return Response{}, err
		}
		columns[i] = column{name, kind}
	}
	for i, group := range groups {
		rows[i] = map[string]any{}
		for j, name := range names {
			v, _, err := engineValue(exprs[name], group)
			if err != nil {
				return Response{}, err
			}
			if at, ok := v.(time.Time); ok {
				v = at.UTC().Format(time.DateTime)
			} else if n, ok := v.(float64); ok && columns[j].Type == "UInt64" {
				// Whole numbers of 64 bits come as strings, since JavaScript would round them.
				v = strconv.FormatFloat(n, 'f', 0, 64)
			}
			rows[i][name] = v
		}
	}
	return answer(columns, rows)
}

// analyticsEngineData answers the SQL of Workers Analytics Engine, as much of it as its examples need: one table, conditions joined by AND, sums and groups.
func analyticsEngineData(s *Server) {
	// Hundreds of rows, which few that start a server ask for.
	sets := sync.OnceValue(func() map[string][]enginePoint { return engineData(time.Now()) })
	s.Handle("POST /accounts/{account}/analytics_engine/sql", func(r *Request) Response {
		var now map[string][]enginePoint
		if r.PathValue("account") == AccountID {
			now = sets()
		}
		sql := strings.Join(strings.Fields(engineComment.ReplaceAllString(string(r.Body), "")), " ")
		sql, asked := strings.CutSuffix(sql, " FORMAT JSON")
		resp, err := engineRun(now, sql, time.Now())
		if err == nil && !asked {
			err = fmt.Errorf("cftest answers only as JSON")
		}
		if err != nil {
			// The engine puts no envelope around a refusal.
			return Response{Status: http.StatusUnprocessableEntity, ContentType: "text/plain", Body: []byte("Input was invalid: " + err.Error() + "\n")}
		}
		return resp
	})
}
