package cftest

import (
	"crypto/md5"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

func init() { services = append(services, d1Data) }

// D1DatabaseID is the demo's main D1 database, acme-prod, D1LegacyID one whose tables have names no one should give, and D1ForgottenID one deleted too long ago to come back.
const (
	D1DatabaseID  = "7c2f0d3a-91b4-4e55-8a6d-2f1c0b9e4d10"
	D1LegacyID    = "3e8a5b7c-0f42-4c9d-b1e6-9d7f6a2c8e33"
	D1ForgottenID = "c4f7e210-58ab-4b6e-a3d9-0e1f8b7c6d25"
)

// d1Column and d1Table hold rows as SQLite does: a cell is nil, an int64, a float64, a string or a []byte.
type d1Column struct {
	name, typ string
	notNull   bool
	fallback  string
	key       int
	unique    bool
	generated bool
	// expression is what a generated column holds.
	expression string
}

type d1Table struct {
	name, sql    string
	view         bool
	withoutRowID bool
	columns      []d1Column
	rows         [][]any
	// ids are the rows' rowids.
	ids []int64
}

func (t *d1Table) column(name string) int {
	return slices.IndexFunc(t.columns, func(c d1Column) bool { return strings.EqualFold(c.name, name) })
}

func (t *d1Table) clone() *d1Table {
	c := *t
	c.ids, c.columns = slices.Clone(t.ids), slices.Clone(t.columns)
	c.rows = make([][]any, len(t.rows))
	for i, r := range t.rows {
		c.rows[i] = slices.Clone(r)
	}
	return &c
}

type d1Database struct {
	info map[string]any
	// deleted is when it was deleted, zero for one that is there.
	deleted time.Time
	tables  map[string]*d1Table
	// writes counts the changes, which bookmarks count too. states are what bookmarks name.
	writes int
	states map[string]map[string]*d1Table
	start  map[string]*d1Table
}

func d1Clone(tables map[string]*d1Table) map[string]*d1Table {
	c := map[string]*d1Table{}
	for k, t := range tables {
		c[k] = t.clone()
	}
	return c
}

func (d *d1Database) bookmark(tables map[string]*d1Table, at int64) string {
	b := fmt.Sprintf("%08x-%08x-00005072-%032x", at, d.writes, 0x5be11117bf38d7+at)
	if d.states[b] == nil {
		d.states[b] = d1Clone(tables)
	}
	return b
}

func (d *d1Database) table(name string) *d1Table { return d.tables[strings.ToLower(name)] }

// d1Error is what D1 answers to a statement SQLite refuses.
type d1Error string

// d1Data answers D1. It is no SQL engine: it knows the statements the d1 package sends, a few a user is likely to try, and the errors D1 has for others.
func d1Data(s *Server) {
	made := func(id, name, version string, created time.Time, tables ...*d1Table) *d1Database {
		d := &d1Database{info: map[string]any{"uuid": id, "name": name, "version": version, "created_at": created, "jurisdiction": nil, "read_replication": map[string]any{"mode": "disabled"}},
			tables: map[string]*d1Table{}, states: map[string]map[string]*d1Table{}}
		for _, t := range tables {
			d.tables[strings.ToLower(t.name)] = t
		}
		d.start = d1Clone(d.tables)
		return d
	}
	databases := []*d1Database{
		made(D1DatabaseID, "acme-prod", "production", demoTime.AddDate(-1, 2, 3), d1Shop()...),
		made("a1d94e02-6b3f-4f17-9c58-e07b5d21f6aa", "acme-staging", "production", demoTime.AddDate(0, -5, 0), d1Shop()[1:]...),
		made(D1LegacyID, "legacy-import", "production", demoTime.AddDate(0, -1, -9), d1Legacy()...),
		made("5b06c8d1-2e7a-4d3b-8f94-6c1a0e9b7d52", "scratch", "production", demoTime.AddDate(0, 0, -6)),
	}
	databases[2].info["jurisdiction"] = "eu"
	find := func(r *Request) *d1Database {
		for _, d := range databases {
			if d.info["uuid"] == r.PathValue("db") {
				return d
			}
		}
		return nil
	}
	show := func(d *d1Database) map[string]any {
		m := maps.Clone(d.info)
		size := 12288
		for _, t := range d.tables {
			size += 4096 * (1 + len(t.rows)*len(t.columns)/40)
		}
		m["file_size"], m["num_tables"] = size, len(d.tables)
		return m
	}
	const path = "/accounts/{account}/d1/database"
	handle := func(pattern string, h func(d *d1Database, r *Request) Response) {
		method, rest, _ := strings.Cut(pattern, " ")
		s.Handle(method+" "+path+"/{db}"+rest, func(r *Request) Response {
			d := find(r)
			if d == nil {
				return Refuse(http.StatusNotFound, 7404, "The database "+r.PathValue("db")+" could not be found")
			}
			return h(d, r)
		})
	}

	s.Handle("GET "+path, func(r *Request) Response {
		list := []map[string]any{}
		for _, d := range databases {
			if r.PathValue("account") == AccountID && strings.Contains(d.info["name"].(string), r.URL.Query().Get("name")) {
				m := show(d)
				delete(m, "read_replication")
				list = append(list, m)
			}
		}
		return Page(r, list)
	})
	s.Handle("POST "+path, func(r *Request) Response {
		var in struct {
			Name, Jurisdiction string
			Hint               string `json:"primary_location_hint"`
		}
		r.Decode(&in)
		if !d1Nameable.MatchString(in.Name) || in.Jurisdiction != "" && !slices.Contains([]string{"eu", "fedramp", "us"}, in.Jurisdiction) || in.Hint != "" && !slices.Contains([]string{"wnam", "enam", "weur", "eeur", "apac", "oc"}, in.Hint) {
			return Refuse(http.StatusBadRequest, 7400, "The request is malformed.")
		}
		for _, d := range databases {
			if d.info["name"] == in.Name {
				return Refuse(http.StatusBadRequest, 7502, "A database with that name already exists")
			}
		}
		id := s.ID()
		d := made(id[:8]+"-"+id[8:12]+"-4"+id[13:16]+"-8"+id[17:20]+"-"+id[20:], in.Name, "production", demoTime)
		if in.Jurisdiction != "" {
			d.info["jurisdiction"] = in.Jurisdiction
		}
		databases = append(databases, d)
		return Result(show(d))
	})
	handle("GET ", func(d *d1Database, _ *Request) Response { return Result(show(d)) })
	// deleted are the databases Cloudflare still keeps, the first since longer than it does.
	deleted := []*d1Database{made(D1ForgottenID, "acme-2025", "production", demoTime.AddDate(-1, 0, 0))}
	deleted[0].deleted = demoTime.AddDate(0, 0, -8)
	handle("DELETE ", func(d *d1Database, _ *Request) Response {
		databases = slices.DeleteFunc(databases, func(o *d1Database) bool { return o == d })
		d.deleted = demoTime
		deleted = append(deleted, d)
		return Result(nil)
	})
	s.Handle("POST "+path+"/{db}/undelete", func(r *Request) Response {
		var in struct {
			Name string `json:"new_name"`
		}
		r.Decode(&in)
		if d := find(r); d != nil {
			if in.Name != "" && in.Name != d.info["name"] {
				return Refuse(http.StatusBadRequest, 7400, "The database is not deleted")
			}
			return Result(show(d))
		}
		i := slices.IndexFunc(deleted, func(d *d1Database) bool {
			return d.info["uuid"] == r.PathValue("db") && demoTime.Sub(d.deleted) <= 7*24*time.Hour
		})
		if i < 0 {
			return Refuse(http.StatusNotFound, 7404, "The database "+r.PathValue("db")+" could not be found")
		}
		d := deleted[i]
		if in.Name == "" {
			in.Name = d.info["name"].(string)
		}
		if !d1Nameable.MatchString(in.Name) {
			return Refuse(http.StatusBadRequest, 7400, "The request is malformed.")
		}
		if slices.ContainsFunc(databases, func(o *d1Database) bool { return o.info["name"] == in.Name }) {
			return Refuse(http.StatusBadRequest, 7502, "A database with that name already exists")
		}
		deleted = slices.Delete(deleted, i, i+1)
		d.info["name"], d.deleted = in.Name, time.Time{}
		// Its past ends here.
		d.states, d.start = map[string]map[string]*d1Table{}, d1Clone(d.tables)
		databases = append(databases, d)
		return Result(show(d))
	})
	handle("PATCH ", func(d *d1Database, r *Request) Response {
		var in struct {
			Replication struct{ Mode string } `json:"read_replication"`
		}
		r.Decode(&in)
		if !slices.Contains([]string{"auto", "disabled"}, in.Replication.Mode) {
			return Refuse(http.StatusBadRequest, 7400, "The request is malformed.")
		}
		d.info["read_replication"] = map[string]any{"mode": in.Replication.Mode}
		return Result(show(d))
	})

	handle("POST /raw", func(d *d1Database, r *Request) Response {
		var in struct {
			SQL    string `json:"sql"`
			Params []any  `json:"params"`
		}
		r.Decode(&in)
		statements := d1Split(in.SQL)
		if len(statements) == 0 {
			return Refuse(http.StatusBadRequest, 7500, "No SQL statements detected.")
		}
		before, writes := d1Clone(d.tables), d.writes
		answers := []any{}
		for _, sql := range statements {
			if d1Unbound(sql, len(in.Params)) {
				return Refuse(http.StatusBadRequest, 7500, "Wrong number of parameter bindings for SQL query.")
			}
			a, refused := d.run(sql, in.Params)
			if refused != "" {
				// The statements of a request are one transaction.
				d.tables, d.writes = before, writes
				return Refuse(http.StatusBadRequest, 7500, string(refused)+": SQLITE_ERROR")
			}
			answers = append(answers, a)
		}
		return Result(answers)
	})

	handle("POST /export", func(d *d1Database, r *Request) Response {
		var in struct {
			Bookmark string `json:"current_bookmark"`
			Dump     struct {
				NoData   bool     `json:"no_data"`
				NoSchema bool     `json:"no_schema"`
				Tables   []string `json:"tables"`
			} `json:"dump_options"`
		}
		r.Decode(&in)
		at := d.bookmark(d.tables, demoTime.Unix())
		status, answer := http.StatusAccepted, map[string]any{"type": "export", "success": true, "at_bookmark": at, "status": "active", "messages": []string{"Generating the dump"}}
		if in.Bookmark == at {
			status = http.StatusOK
			file := d.info["name"].(string) + ".sql"
			answer["status"], answer["messages"] = "complete", []string{"Uploaded part 1"}
			answer["result"] = map[string]any{"filename": file, "signed_url": base + "/signed/d1/" + base64.RawURLEncoding.EncodeToString(d.dump(in.Dump.NoSchema, in.Dump.NoData, in.Dump.Tables)) + "/" + file}
		}
		return envelope(status, map[string]any{"result": answer})
	})
	// uploads are the files to import by their name, and importing how each import under way ends, by its bookmark.
	uploads, importing := map[string][]byte{}, map[string]map[string]any{}
	handle("POST /import", func(d *d1Database, r *Request) Response {
		var in struct {
			Action, Etag, Filename string
			Bookmark               string `json:"current_bookmark"`
		}
		r.Decode(&in)
		answer := map[string]any{"type": "import", "success": true}
		switch in.Action {
		case "init":
			in.Filename = d.info["uuid"].(string) + "." + in.Etag + ".sql"
			if uploads[in.Filename] == nil {
				answer["filename"], answer["upload_url"] = in.Filename, base+"/signed/d1/"+in.Filename
				return Result(answer)
			}
		case "ingest":
			if sum := md5.Sum(uploads[in.Filename]); uploads[in.Filename] == nil || hex.EncodeToString(sum[:]) != in.Etag {
				return Refuse(http.StatusBadRequest, 7400, "The uploaded file could not be found")
			}
		case "poll":
			if end := importing[in.Bookmark]; end != nil {
				return Result(end)
			}
			return Result(map[string]any{"type": "import", "success": false, "error": "Not currently importing anything."})
		default:
			return Refuse(http.StatusBadRequest, 7400, "The request is malformed.")
		}
		at := d.bookmark(d.tables, demoTime.Unix())
		answer["status"], answer["at_bookmark"], answer["messages"] = "active", at, []string{"Processed 0 queries."}
		importing[at] = d.ingest(uploads[in.Filename])
		return Result(answer)
	})
	s.Handle("PUT /signed/d1/{file}", func(r *Request) Response {
		uploads[r.PathValue("file")] = r.Body
		resp := Raw("text/plain", nil)
		resp.Header = http.Header{"Etag": {fmt.Sprintf(`"%x"`, md5.Sum(r.Body))}}
		return resp
	})
	// What the export's signed URL answers, which stands outside the API and takes no credentials.
	s.Handle("GET /signed/d1/{data}/{file}", func(r *Request) Response {
		data, _ := base64.RawURLEncoding.DecodeString(r.PathValue("data"))
		return Raw("application/sql", data)
	})

	handle("GET /time_travel/bookmark", func(d *d1Database, r *Request) Response {
		at, tables := demoTime.Unix(), d.tables
		if text := r.URL.Query().Get("timestamp"); text != "" {
			t, err := time.Parse(time.RFC3339Nano, text)
			if err != nil {
				return Refuse(http.StatusBadRequest, 7400, "Invalid timestamp")
			}
			at, tables = t.Unix(), d.start
		}
		return Result(map[string]any{"bookmark": d.bookmark(tables, at)})
	})
	handle("POST /time_travel/restore", func(d *d1Database, r *Request) Response {
		b := r.URL.Query().Get("bookmark")
		tables := d.states[b]
		if tables == nil {
			return Refuse(http.StatusBadRequest, 7400, "Invalid bookmark")
		}
		previous := d.bookmark(d.tables, demoTime.Unix())
		d.tables = d1Clone(tables)
		d.writes++
		return Result(map[string]any{"bookmark": d.bookmark(d.tables, demoTime.Unix()), "previous_bookmark": previous, "message": "Restored to bookmark " + b})
	})

	// loads are how busy the databases are, which the others are not at all.
	loads := map[string]float64{"acme-prod": 1, "acme-staging": 0.04}
	numbers := func(value func(d *d1Database, i int, load, ago float64) map[string]any, whole ...map[string]any) Handler {
		return func(r *Request) Response {
			var in struct {
				Variables struct{ Account, Database string }
			}
			r.Decode(&in)
			for _, d := range databases {
				if busy := loads[d.info["name"].(string)]; busy > 0 && d.info["uuid"] == in.Variables.Database && in.Variables.Account == AccountID {
					return metricGroups(r, func(i int, load, ago float64) []map[string]any {
						if g := value(d, i, load*busy, ago); g != nil {
							return []map[string]any{g}
						}
						return nil
					}, whole...)
				}
			}
			return metricGroups(r, func(int, float64, float64) []map[string]any { return nil })
		}
	}
	latency := func(ms float64) map[string]any { return map[string]any{"queryBatchTimeMsP90": ms} }
	s.HandleGraphQL("d1AnalyticsAdaptiveGroups", numbers(func(_ *d1Database, i int, load, _ float64) map[string]any {
		reads, writes := math.Round(5200*load), math.Round(1000*load)
		return map[string]any{"sum": map[string]any{"readQueries": reads, "writeQueries": writes, "rowsRead": reads*400 + float64(i%3)*24000, "rowsWritten": writes * 4}, "quantiles": latency(1.8 + float64(i*5%7)/3)}
	}, map[string]any{"quantiles": latency(2.71)}))
	s.HandleGraphQL("d1StorageAdaptiveGroups", numbers(func(d *d1Database, i int, _, ago float64) map[string]any {
		if i%5 == 2 && ago > 0 {
			// Not every hour has a reading.
			return nil
		}
		// It has grown to what it is now.
		return map[string]any{"max": map[string]any{"databaseSizeBytes": math.Round(float64(show(d)["file_size"].(int)) * (1 - 0.005*ago))}}
	}))
	s.HandleGraphQL("d1QueriesAdaptiveGroups", func(r *Request) Response {
		var in struct {
			Variables struct{ Account, Database string }
		}
		r.Decode(&in)
		for _, d := range databases {
			if d.info["uuid"] == in.Variables.Database && in.Variables.Account == AccountID {
				return d1Insights(r, loads[d.info["name"].(string)])
			}
		}
		return d1Insights(r, 0)
	})
	s.Handle("GET /accounts/{account}/d1/insights/recommendations", func(r *Request) Response {
		list := d1Recommended()
		if q := r.URL.Query().Get("database_id"); r.PathValue("account") != AccountID || q != "" && !slices.Contains(strings.Split(q, ","), D1DatabaseID) {
			list = []map[string]any{}
		}
		return envelope(http.StatusOK, map[string]any{"result": map[string]any{"recommendations": map[string]any{"items": list}}, "result_info": map[string]any{"next_cursor": nil}})
	})
}

// d1Shop are the tables of a small shop.
func d1Shop() []*d1Table {
	names := []string{"Ada Park", "Bruno Costa", "Chiara Conti", "Dev Mehta", "Elif Kaya", "Farid Nasser", "Grace O'Neil", "Hana Mori", "Ivo Novak", "Jun Watanabe"}
	plans := []string{"free", "pro", "free", "team", "free"}
	users := &d1Table{name: "users", sql: "CREATE TABLE users (\n  id INTEGER PRIMARY KEY,\n  email TEXT NOT NULL UNIQUE,\n  name TEXT,\n  plan TEXT NOT NULL DEFAULT 'free',\n  credits REAL NOT NULL DEFAULT 0,\n  avatar BLOB,\n  created_at INTEGER NOT NULL\n)",
		columns: []d1Column{{name: "id", typ: "INTEGER", key: 1}, {name: "email", typ: "TEXT", notNull: true, unique: true}, {name: "name", typ: "TEXT"}, {name: "plan", typ: "TEXT", notNull: true, fallback: "'free'"},
			{name: "credits", typ: "REAL", notNull: true, fallback: "0"}, {name: "avatar", typ: "BLOB"}, {name: "created_at", typ: "INTEGER", notNull: true}}}
	for i := range 240 {
		name := names[i%len(names)]
		first, _, _ := strings.Cut(strings.ToLower(name), " ")
		row := []any{int64(i + 1), fmt.Sprintf("%s%d@example.com", first, i+1), any(name), plans[i%len(plans)], float64(i*37%500) / 4, nil, demoTime.Unix() - int64(86400*(240-i))}
		if i%7 == 3 {
			row[2] = nil
		}
		if i%4 == 0 {
			row[5] = []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a, byte(i), 0, 0, 0}
		}
		users.rows, users.ids = append(users.rows, row), append(users.ids, int64(i+1))
	}
	// Snowflake IDs lose their last digits in JavaScript's numbers.
	events := &d1Table{name: "events", sql: "CREATE TABLE events (\n  id INTEGER PRIMARY KEY,\n  user_id INTEGER REFERENCES users (id),\n  kind TEXT NOT NULL,\n  payload TEXT\n)",
		columns: []d1Column{{name: "id", typ: "INTEGER", key: 1}, {name: "user_id", typ: "INTEGER"}, {name: "kind", typ: "TEXT", notNull: true}, {name: "payload", typ: "TEXT"}}}
	kinds := []string{"signup", "login", "export", "upgrade"}
	for i := range int64(36) {
		id := int64(1157920892373161954) + i*4194305
		payload := fmt.Sprintf(`{"ip":"203.0.113.%d","agent":"acme-cli/2.4"}`, i+10)
		if i == 2 {
			payload = `{"rows":[` + strings.Repeat(`"0123456789",`, 150) + `"end"]}`
		}
		events.rows, events.ids = append(events.rows, []any{id, i%12 + 1, kinds[i%4], payload}), append(events.ids, id)
	}
	items := &d1Table{name: "order_items", withoutRowID: true, sql: "CREATE TABLE order_items (\n  order_id INTEGER NOT NULL,\n  sku TEXT NOT NULL,\n  quantity INTEGER NOT NULL DEFAULT 1,\n  price REAL NOT NULL,\n  total REAL GENERATED ALWAYS AS (quantity * price),\n  PRIMARY KEY (order_id, sku)\n) WITHOUT ROWID",
		columns: []d1Column{{name: "order_id", typ: "INTEGER", notNull: true, key: 1}, {name: "sku", typ: "TEXT", notNull: true, key: 2}, {name: "quantity", typ: "INTEGER", notNull: true, fallback: "1"}, {name: "price", typ: "REAL", notNull: true}, {name: "total", typ: "REAL", generated: true, expression: "quantity * price"}}}
	for i := range int64(24) {
		quantity, price := i%3+1, 4.5+float64(i%5)*3
		items.rows, items.ids = append(items.rows, []any{1001 + i/3, []string{"MUG-01", "TEE-M", "CAP-RED"}[i%3], quantity, price, float64(quantity) * price}), append(items.ids, i+1)
	}
	active := &d1Table{name: "paying_users", view: true, sql: "CREATE VIEW paying_users AS SELECT id, email, plan FROM users WHERE plan <> 'free'", columns: []d1Column{{name: "id", typ: "INTEGER"}, {name: "email", typ: "TEXT"}, {name: "plan", typ: "TEXT"}}}
	for i, r := range users.rows {
		if r[3] != "free" {
			active.rows, active.ids = append(active.rows, []any{r[0], r[1], r[3]}), append(active.ids, int64(i+1))
		}
	}
	migrations := &d1Table{name: "d1_migrations", sql: "CREATE TABLE d1_migrations(\n\t\tid         INTEGER PRIMARY KEY AUTOINCREMENT,\n\t\tname       TEXT UNIQUE,\n\t\tapplied_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP NOT NULL\n)",
		columns: []d1Column{{name: "id", typ: "INTEGER", key: 1}, {name: "name", typ: "TEXT", unique: true}, {name: "applied_at", typ: "TIMESTAMP", notNull: true, fallback: "CURRENT_TIMESTAMP"}},
		rows:    [][]any{{int64(1), "0001_init.sql", "2026-02-04 09:30:00"}, {int64(2), "0002_events.sql", "2026-06-18 14:02:11"}}, ids: []int64{1, 2}}
	return []*d1Table{migrations, events, items, active, users}
}

// d1Legacy are tables whose names and columns need care: quotes, keywords, semicolons and a column that hides the rowid.
func d1Legacy() []*d1Table {
	return []*d1Table{
		{name: `Q4 "final"; DROP TABLE users; --`, sql: `CREATE TABLE "Q4 ""final""; DROP TABLE users; --" ("rowid" TEXT, "select" TEXT, "amount ("" $)" NUMERIC, note)`,
			columns: []d1Column{{name: "rowid", typ: "TEXT"}, {name: "select", typ: "TEXT"}, {name: `amount (" $)`, typ: "NUMERIC"}, {name: "note"}},
			rows:    [][]any{{"A-1", "north", int64(1200), "it's fine"}, {"A-1", "south", 830.25, nil}, {nil, "Robert'); DROP TABLE students;--", int64(0), int64(7)}}, ids: []int64{1, 2, 5}},
		{name: "empty table", sql: `CREATE TABLE "empty table" (id INTEGER PRIMARY KEY)`, columns: []d1Column{{name: "id", typ: "INTEGER", key: 1}}},
	}
}

// d1Quote is SQLite's quote().
func d1Quote(v any) string {
	switch v := v.(type) {
	case int64:
		return strconv.FormatInt(v, 10)
	case float64:
		s := strconv.FormatFloat(v, 'g', 15, 64)
		if !strings.ContainsAny(s, ".e") {
			s += ".0"
		}
		return s
	case string:
		return "'" + strings.ReplaceAll(v, "'", "''") + "'"
	case []byte:
		return "X'" + strings.ToUpper(hex.EncodeToString(v)) + "'"
	}
	return "NULL"
}

// d1JSON is a cell as D1 sends it: an integer went through a JavaScript number, a blob is a list.
func d1JSON(v any) any {
	switch v := v.(type) {
	case int64:
		return json.Number(strconv.FormatFloat(float64(v), 'f', -1, 64))
	case []byte:
		list := make([]int, len(v))
		for i, b := range v {
			list[i] = int(b)
		}
		return list
	}
	return v
}

// d1Outside is where any of words first stands outside quotes and parentheses in sql, and which one, -1 without one.
func d1Outside(sql string, words ...string) (int, string) {
	depth, quote := 0, byte(0)
	for i := 0; i < len(sql); i++ {
		c := sql[i]
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			}
			continue
		case c == '\'' || c == '"':
			quote = c
			continue
		case c == '(':
			depth++
		case c == ')':
			depth--
		}
		if depth != 0 {
			continue
		}
		for _, w := range words {
			if len(sql)-i >= len(w) && strings.EqualFold(sql[i:i+len(w)], w) {
				return i, w
			}
		}
	}
	return -1, ""
}

// d1Parts splits s at every sep outside quotes and parentheses.
func d1Parts(s, sep string) []string {
	var parts []string
	for {
		i, _ := d1Outside(s, sep)
		if i < 0 {
			return append(parts, strings.TrimSpace(s))
		}
		parts, s = append(parts, strings.TrimSpace(s[:i])), s[i+len(sep):]
	}
}

func d1Split(sql string) []string {
	var lines []string
	for line := range strings.Lines(sql) {
		if !strings.HasPrefix(strings.TrimSpace(line), "--") {
			lines = append(lines, line)
		}
	}
	return slices.DeleteFunc(d1Parts(strings.Join(lines, ""), ";"), func(s string) bool { return s == "" })
}

// d1Name reads the identifier s starts with, in quotes or not, and returns what follows.
func d1Name(s string) (name, rest string) {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, `"`) {
		end := strings.IndexFunc(s, func(r rune) bool { return strings.ContainsRune(" \n\t(),;", r) })
		if end < 0 {
			end = len(s)
		}
		return s[:end], strings.TrimSpace(s[end:])
	}
	for i := 1; i < len(s); i++ {
		if s[i] != '"' {
			continue
		}
		if i+1 < len(s) && s[i+1] == '"' {
			i++
			continue
		}
		return strings.ReplaceAll(s[1:i], `""`, `"`), strings.TrimSpace(s[i+1:])
	}
	return s, ""
}

func d1Meta(read, written int, changed bool) map[string]any {
	duration := 0.18 + float64(read)*0.0031 + float64(written)*0.02
	return map[string]any{"served_by": "v3-prod", "served_by_region": "WEUR", "served_by_colo": "LHR", "served_by_primary": true, "changed_db": changed, "changes": written, "duration": math.Round(duration*1e4) / 1e4,
		"last_row_id": 0, "rows_read": read, "rows_written": written, "size_after": 98304, "timings": map[string]any{"sql_duration_ms": math.Round(duration*1e4) / 1e4}}
}

func d1Answer(columns []string, rows [][]any, read, written int) map[string]any {
	if columns == nil {
		columns = []string{}
	}
	if rows == nil {
		rows = [][]any{}
	}
	return map[string]any{"success": true, "results": map[string]any{"columns": columns, "rows": rows}, "meta": d1Meta(read, written, written > 0)}
}

// d1Nameable is what a database can be called.
var d1Nameable = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]*$`)

// d1Verbs start the statements SQLite knows.
var d1Verbs = []string{"SELECT", "INSERT", "UPDATE", "DELETE", "CREATE", "DROP", "ALTER", "PRAGMA", "WITH", "REPLACE", "EXPLAIN", "VALUES", "ANALYZE", "REINDEX", "VACUUM", "BEGIN", "COMMIT", "ROLLBACK"}

// ingest runs an imported file, and is what its last poll answers.
func (d *d1Database) ingest(file []byte) map[string]any {
	before, writes := d1Clone(d.tables), d.writes
	statements := d1Split(string(file))
	for _, sql := range statements {
		if _, refused := d.run(sql, nil); refused != "" {
			d.tables, d.writes = before, writes
			return map[string]any{"type": "import", "success": false, "status": "error", "error": string(refused) + ": SQLITE_ERROR", "messages": []string{}}
		}
	}
	meta := d1Meta(len(statements), d.writes-writes, true)
	return map[string]any{"type": "import", "success": true, "status": "complete", "messages": []string{fmt.Sprintf("Processed %d queries.", len(statements))},
		"result": map[string]any{"num_queries": len(statements), "final_bookmark": d.bookmark(d.tables, demoTime.Unix()), "meta": meta}}
}

func (d *d1Database) run(sql string, params []any) (any, d1Error) {
	for strings.HasPrefix(sql, "--") {
		_, sql, _ = strings.Cut(sql, "\n")
		sql = strings.TrimSpace(sql)
	}
	verb, rest := d1Name(sql)
	upper := strings.ToUpper(verb)
	if !slices.Contains(d1Verbs, upper) {
		return nil, d1Error(fmt.Sprintf("near %q: syntax error at offset 0", verb))
	}
	unknown := func(name string) d1Error { return d1Error("no such table: " + name) }
	switch upper {
	case "PRAGMA":
		return d.pragma(rest)
	case "EXPLAIN":
		if plan, ok := strings.CutPrefix(strings.ToUpper(rest), "QUERY PLAN "); ok {
			return d.explain(rest[len(rest)-len(plan):])
		}
	case "SELECT":
		if strings.HasPrefix(rest, "name, type, sql FROM sqlite_master") {
			var rows [][]any
			for _, k := range slices.Sorted(maps.Keys(d.tables)) {
				t := d.tables[k]
				rows = append(rows, []any{t.name, d1Kind(t), t.sql})
			}
			return d1Answer([]string{"name", "type", "sql"}, rows, len(rows)*2, 0), ""
		}
		return d.selectRows(rest, params)
	case "UPDATE":
		name, rest := d1Name(rest)
		t := d.table(name)
		if t == nil {
			return nil, unknown(name)
		}
		return d.update(t, rest, params)
	case "DELETE":
		name, rest := d1Name(strings.TrimPrefix(strings.TrimPrefix(rest, "from "), "FROM "))
		t := d.table(name)
		if t == nil {
			return nil, unknown(name)
		}
		rest = strings.TrimSpace(strings.TrimPrefix(rest, "AS t"))
		where, returning := d1Where(rest)
		at, err := t.match(where, &params)
		if err != "" {
			return nil, err
		}
		if !returning {
			at = d1All(t, where)
			if at == nil {
				return nil, "not authorized"
			}
		}
		for _, i := range slices.Backward(at) {
			t.rows, t.ids = slices.Delete(t.rows, i, i+1), slices.Delete(t.ids, i, i+1)
		}
		d.writes += len(at)
		return d1Returning(at, returning), ""
	case "CREATE":
		return d.create(rest)
	case "ALTER":
		return d.alter(rest)
	case "INSERT":
		name, rest := d1Name(strings.TrimPrefix(strings.TrimPrefix(rest, "into "), "INTO "))
		t := d.table(name)
		if t == nil {
			return nil, unknown(name)
		}
		return d.insert(t, rest, params)
	case "DROP":
		what, rest := d1Name(rest)
		name, _ := d1Name(rest)
		if t := d.table(name); t == nil || !strings.EqualFold(what, d1Kind(t)) {
			return nil, d1Error("no such " + strings.ToLower(what) + ": " + name)
		}
		if t := d.table(name); len(t.rows) > 0 && slices.ContainsFunc(slices.Collect(maps.Values(d.tables)), func(o *d1Table) bool {
			return o != t && len(o.rows) > 0 && d1Names(name).MatchString(o.sql) && strings.Contains(strings.ToUpper(o.sql), "REFERENCES")
		}) {
			return nil, "FOREIGN KEY constraint failed"
		}
		delete(d.tables, strings.ToLower(name))
		d.writes++
		return d1Answer(nil, nil, 1, 2), ""
	}
	return nil, "not authorized"
}

func d1Kind(t *d1Table) string {
	if t.view {
		return "view"
	}
	return "table"
}

func d1Flag(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

func (d *d1Database) pragma(rest string) (any, d1Error) {
	if rest == "table_list" {
		rows := [][]any{{"main", "_cf_KV", "table", 2, 1, 0}, {"main", "sqlite_schema", "table", 5, 0, 0}, {"temp", "sqlite_temp_schema", "table", 5, 0, 0}}
		for _, k := range slices.Sorted(maps.Keys(d.tables)) {
			t := d.tables[k]
			rows = append(rows, []any{"main", t.name, d1Kind(t), len(t.columns), d1Flag(t.withoutRowID), 0})
		}
		return d1Answer([]string{"schema", "name", "type", "ncol", "wr", "strict"}, rows, 0, 0), ""
	}
	if strings.HasPrefix(strings.ToLower(rest), "defer_foreign_keys") || strings.HasPrefix(strings.ToLower(rest), "foreign_keys") {
		return d1Answer(nil, nil, 0, 0), ""
	}
	name, ok := strings.CutPrefix(rest, "table_xinfo(")
	if !ok {
		return nil, "not authorized"
	}
	name, _ = d1Name(name)
	var rows [][]any
	if t := d.table(name); t != nil {
		for i, c := range t.columns {
			var fallback any
			if c.fallback != "" {
				fallback = c.fallback
			}
			rows = append(rows, []any{i, c.name, c.typ, d1Flag(c.notNull), fallback, c.key, 2 * d1Flag(c.generated)})
		}
	}
	return d1Answer([]string{"cid", "name", "type", "notnull", "dflt_value", "pk", "hidden"}, rows, 0, 0), ""
}

// selectRows answers the table browser's SELECTs, SELECT * with a LIMIT, and a count by a column.
func (d *d1Database) selectRows(rest string, params []any) (any, d1Error) {
	from, word := d1Outside(rest, " FROM ", "\nFROM ")
	if from < 0 {
		if n, err := strconv.ParseInt(rest, 10, 64); err == nil {
			return d1Answer([]string{rest}, [][]any{{n}}, 0, 0), ""
		}
		return nil, "not authorized"
	}
	what := strings.TrimSpace(rest[:from])
	name, after := d1Name(rest[from+len(word):])
	t := d.table(name)
	if t == nil {
		return nil, d1Error("no such table: " + name)
	}
	quoted := strings.HasPrefix(after, "AS t")
	if quoted {
		after = strings.TrimSpace(strings.TrimPrefix(after, "AS t"))
	}
	limit, offset := len(t.rows), 0
	if i, _ := d1Outside(after, "LIMIT "); i >= 0 {
		n, more, _ := strings.Cut(after[i+len("LIMIT "):], " OFFSET ")
		limit, _ = strconv.Atoi(strings.TrimSpace(n))
		offset, _ = strconv.Atoi(more)
		after = strings.TrimSpace(after[:i])
	}
	switch {
	case quoted:
		at := []int{}
		for i := range t.rows {
			at = append(at, i)
		}
		if where, ok := strings.CutPrefix(after, "WHERE "); ok {
			after = ""
			if i, _ := d1Outside(where, " ORDER BY "); i >= 0 {
				where, after = where[:i], where[i+1:]
			}
			var err d1Error
			if at, err = t.match(where, &params); err != "" {
				return nil, err
			}
		}
		if order, ok := strings.CutPrefix(after, "ORDER BY "); ok {
			first := d1Parts(order, ",")[0]
			column, down := strings.CutSuffix(first, " DESC")
			slices.SortStableFunc(at, func(a, b int) int {
				c := d1Compare(t.cell(a, column), t.cell(b, column))
				if down {
					c = -c
				}
				return c
			})
		}
		return t.quoted(d1Parts(what, ","), at[min(offset, len(at)):min(offset+limit, len(at))]), ""
	case after != "" && strings.HasPrefix(strings.ToUpper(after), "GROUP BY "):
		by := t.column(strings.TrimSpace(after[len("GROUP BY "):]))
		if by < 0 {
			return nil, d1Error("no such column: " + strings.TrimSpace(after[len("GROUP BY "):]))
		}
		counts := map[string]int{}
		for _, r := range t.rows {
			counts[fmt.Sprint(r[by])]++
		}
		var rows [][]any
		for _, k := range slices.Sorted(maps.Keys(counts)) {
			rows = append(rows, []any{k, counts[k]})
		}
		title := "count(*)"
		if _, as, ok := strings.Cut(what, " AS "); ok {
			title = as
		}
		return d1Answer([]string{t.columns[by].name, title}, rows, len(t.rows), 0), ""
	case strings.HasPrefix(strings.ToUpper(after), "ORDER BY "):
		by, _ := d1Name(after[len("ORDER BY "):])
		i := t.column(by)
		if i < 0 {
			return nil, d1Error("no such column: " + by)
		}
		t = t.clone()
		slices.SortStableFunc(t.rows, func(a, b []any) int { return d1Compare(a[i], b[i]) })
	case after != "":
		return nil, "not authorized"
	case strings.EqualFold(what, "count(*)"):
		return d1Answer([]string{what}, [][]any{{len(t.rows)}}, len(t.rows), 0), ""
	}
	// Bare columns, or all of them.
	var titles []string
	var at []int
	for _, term := range d1Parts(what, ",") {
		if term == "*" {
			for i, c := range t.columns {
				titles, at = append(titles, c.name), append(at, i)
			}
			continue
		}
		column, more := d1Name(term)
		i := t.column(column)
		if i < 0 || more != "" {
			return nil, d1Error(fmt.Sprintf("no such column: %s at offset %d", term, len("SELECT ")+strings.Index(rest, term)))
		}
		titles, at = append(titles, t.columns[i].name), append(at, i)
	}
	var rows [][]any
	for _, r := range t.rows[:min(limit, len(t.rows))] {
		cells := make([]any, len(at))
		for i, c := range at {
			cells[i] = d1JSON(r[c])
		}
		rows = append(rows, cells)
	}
	return d1Answer(titles, rows, len(rows), 0), ""
}

// cell is the value of t."name" or of a rowid in row i.
func (t *d1Table) cell(i int, term string) any {
	name := strings.TrimPrefix(term, "t.")
	if bare := t.column(name); bare >= 0 {
		return t.rows[i][bare]
	}
	if !strings.HasPrefix(name, `"`) {
		return t.ids[i]
	}
	name, _ = d1Name(name)
	return t.rows[i][t.column(name)]
}

// quoted answers terms, each quote(x) or the longer one that cuts x, for the rows at.
func (t *d1Table) quoted(terms []string, at []int) any {
	rows := make([][]any, len(at))
	for i, r := range at {
		for _, term := range terms {
			column, cut := strings.CutPrefix(term, "CASE WHEN length(")
			if !cut {
				column = strings.TrimPrefix(term, "quote(")
			}
			if strings.HasPrefix(column, `t."`) {
				name, _ := d1Name(column[2:])
				column = `t."` + strings.ReplaceAll(name, `"`, `""`) + `"`
			} else {
				column, _, _ = strings.Cut(column, ")")
			}
			v := t.cell(r, column)
			text := d1Quote(v)
			if s, ok := v.(string); ok && cut && len(s) > 1000 {
				text = strconv.Itoa(len(s)) + ":" + d1Quote(s[:1000])
			}
			rows[i] = append(rows[i], text)
		}
	}
	return d1Answer(terms, rows, len(at), 0)
}

// d1Where is the condition of rest, and whether the statement answers its rows.
func d1Where(rest string) (string, bool) {
	rest, returning := strings.CutSuffix(rest, " RETURNING 1")
	return strings.TrimPrefix(strings.TrimSpace(rest), "WHERE "), returning
}

func d1All(t *d1Table, where string) []int {
	if where != "" {
		return nil
	}
	at := make([]int, len(t.rows))
	for i := range at {
		at[i] = i
	}
	return at
}

func d1Returning(at []int, returning bool) any {
	if !returning {
		return d1Answer(nil, nil, len(at), len(at))
	}
	rows := make([][]any, len(at))
	for i := range at {
		rows[i] = []any{1}
	}
	return d1Answer([]string{"1"}, rows, len(at), len(at))
}

// d1Holds are the comparisons match knows, by how the left side stands to the right one.
var d1Holds = map[string]func(order int) bool{
	" = ": func(o int) bool { return o == 0 }, " IS ": func(o int) bool { return o == 0 }, " <> ": func(o int) bool { return o != 0 }, " IS NOT ": func(o int) bool { return o != 0 },
	" < ": func(o int) bool { return o < 0 }, " <= ": func(o int) bool { return o <= 0 }, " > ": func(o int) bool { return o > 0 }, " >= ": func(o int) bool { return o >= 0 },
}

// match are the rows for which every condition of where holds. It knows only the conditions the d1 package writes.
func (t *d1Table) match(where string, params *[]any) ([]int, d1Error) {
	if !strings.HasPrefix(where, "t.") && !strings.HasPrefix(where, "instr(") {
		return nil, ""
	}
	var terms []func(row int) bool
	for _, part := range d1Parts(where, " AND ") {
		i, op := d1Outside(part, " IS NOT ", " IS ", " = ", " <> ", " < ", " <= ", " > ", " >= ")
		if i < 0 {
			return nil, "not authorized"
		}
		column, value := part[:i], d1Value(part[i+len(op):], params)
		if text, ok := strings.CutPrefix(column, "instr(lower("); ok {
			column = strings.TrimSuffix(text, "), lower(?))")
			sought, _ := d1Value("?", params).(string)
			first := op == " = "
			terms = append(terms, func(row int) bool {
				v := t.cell(row, column)
				at := strings.Index(strings.ToLower(fmt.Sprint(v)), strings.ToLower(sought))
				return v != nil && (at == 0 || at > 0 && !first)
			})
			continue
		}
		if name, ok := strings.CutPrefix(column, `t."`); ok {
			if name, _ = d1Name(`"` + name); t.column(name) < 0 {
				return nil, d1Error("no such column: t." + name)
			}
			value = t.columns[t.column(name)].store(value)
		}
		terms = append(terms, func(row int) bool {
			v := t.cell(row, column)
			// Only IS compares with NULL.
			return d1Holds[op](d1Compare(v, value)) && (v != nil && value != nil || strings.HasPrefix(op, " IS "))
		})
	}
	var at []int
	for i := range t.rows {
		if !slices.ContainsFunc(terms, func(holds func(int) bool) bool { return !holds(i) }) {
			at = append(at, i)
		}
	}
	return at, ""
}

// d1Value is what a term the d1 package binds stands for.
func d1Value(term string, params *[]any) any {
	term = strings.TrimSpace(term)
	if v, ok := d1Literal(term); ok || !strings.Contains(term, "?") || len(*params) == 0 {
		return v
	}
	text, _ := (*params)[0].(string)
	*params = (*params)[1:]
	switch term {
	case "CAST(? AS INTEGER)":
		n, _ := strconv.ParseInt(text, 10, 64)
		return n
	case "CAST(? AS REAL)":
		f, _ := strconv.ParseFloat(text, 64)
		return f
	}
	return text
}

// store is v as a column of type typ keeps it.
func (c d1Column) store(v any) any {
	text, ok := v.(string)
	if !ok || c.typ == "" || c.typ == "TEXT" || c.typ == "BLOB" {
		return v
	}
	if n, err := strconv.ParseInt(text, 10, 64); err == nil && c.typ != "REAL" {
		return n
	}
	if f, err := strconv.ParseFloat(text, 64); err == nil {
		return f
	}
	return v
}

func (d *d1Database) update(t *d1Table, rest string, params []any) (any, d1Error) {
	rest = strings.TrimSpace(strings.TrimPrefix(rest, "AS t"))
	if len(rest) < 4 || !strings.EqualFold(rest[:4], "SET ") {
		word, _ := d1Name(rest)
		return nil, d1Error(fmt.Sprintf("near %q: syntax error", word))
	}
	rest = rest[4:]
	where := ""
	if i, _ := d1Outside(rest, " WHERE "); i >= 0 {
		rest, where = rest[:i], rest[i+1:]
	}
	type change struct {
		column int
		value  any
	}
	var changes []change
	for _, part := range d1Parts(rest, ",") {
		name, value := d1Name(part)
		i := t.column(name)
		if i < 0 {
			return nil, d1Error("no such column: " + name)
		}
		changes = append(changes, change{i, t.columns[i].store(d1Value(strings.TrimPrefix(value, "="), &params))})
	}
	where, returning := d1Where(where)
	at, err := t.match(where, &params)
	if err != "" {
		return nil, err
	}
	if !returning {
		if at = d1All(t, where); at == nil {
			return nil, "not authorized"
		}
	}
	for _, i := range at {
		for _, c := range changes {
			if c.value == nil && t.columns[c.column].notNull {
				return nil, d1Error("NOT NULL constraint failed: " + t.name + "." + t.columns[c.column].name)
			}
			t.rows[i][c.column] = c.value
			if err := t.check(t.rows[i], i); err != "" {
				return nil, err
			}
			if id, ok := c.value.(int64); ok && t.columns[c.column].key > 0 && !t.withoutRowID {
				t.ids[i] = id
			}
		}
	}
	d.writes += len(at)
	return d1Returning(at, returning), ""
}

// d1Compare orders values as SQLite does: NULL, numbers, texts, blobs.
func d1Compare(a, b any) int {
	rank := func(v any) (int, float64, string) {
		switch v := v.(type) {
		case nil:
			return 0, 0, ""
		case int64:
			return 1, float64(v), ""
		case float64:
			return 1, v, ""
		case string:
			return 2, 0, v
		case []byte:
			return 3, 0, string(v)
		}
		return 4, 0, ""
	}
	if x, ok := a.(int64); ok {
		if y, ok := b.(int64); ok {
			return int(d1Flag(x > y) - d1Flag(x < y))
		}
	}
	ar, an, as := rank(a)
	br, bn, bs := rank(b)
	switch {
	case ar != br:
		return ar - br
	case an != bn:
		return int(d1Flag(an > bn) - d1Flag(an < bn))
	}
	return strings.Compare(as, bs)
}

func (d *d1Database) dump(noSchema, noData bool, only []string) []byte {
	b := strings.Builder{}
	b.WriteString("PRAGMA defer_foreign_keys=TRUE;\n")
	names := slices.Sorted(maps.Keys(d.tables))
	// A view comes after what it shows.
	slices.SortStableFunc(names, func(a, b string) int { return int(d1Flag(d.tables[a].view) - d1Flag(d.tables[b].view)) })
	for _, k := range names {
		t := d.tables[k]
		if len(only) > 0 && !slices.Contains(only, t.name) {
			continue
		}
		if !noSchema {
			b.WriteString(t.sql + ";\n")
		}
		if noData || t.view {
			continue
		}
		for _, r := range t.rows {
			var cells []string
			for i, v := range r {
				if !t.columns[i].generated {
					cells = append(cells, d1Quote(v))
				}
			}
			fmt.Fprintf(&b, "INSERT INTO %s VALUES(%s);\n", `"`+strings.ReplaceAll(t.name, `"`, `""`)+`"`, strings.Join(cells, ","))
		}
	}
	return []byte(b.String())
}
