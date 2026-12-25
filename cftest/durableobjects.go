package cftest

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

func init() { services = append(services, durableObjectsData) }

// DurableObjectsID is the demo's namespace of chat rooms, whose objects keep their data in SQLite, and DurableObjectsLegacyID one of the older key-value storage.
const (
	DurableObjectsID       = "8c1f0a77f1b14d6f9a5ad2b1c7e60d11"
	DurableObjectsLegacyID = "4d2be05f7c3a4e1c8b96a0f5d3172c84"
)

// durableNamespace is a namespace and how busy it is: load is its requests in a busy hour, bytes what it holds.
type durableNamespace struct {
	id, script, class string
	sqlite            bool
	objects           []map[string]any
	load              float64
	bytes             float64
	// databases are the objects' by ID, made as they are first asked for.
	databases map[string]*d1Database
}

// durableID is the ID of an object by its name, the same each run.
func durableID(namespace, name string) string {
	sum := sha256.Sum256([]byte(namespace + "/" + name))
	return hex.EncodeToString(sum[:])
}

// durableObjectsData answers Durable Objects. The first account has some to start with.
func durableObjectsData(s *Server) {
	made := func(id, script, class string, sqlite bool, objects int, load, bytes float64) *durableNamespace {
		ns := &durableNamespace{id: id, script: script, class: class, sqlite: sqlite, load: load, bytes: bytes, databases: map[string]*d1Database{}}
		for i := range objects {
			name := "room-" + strconv.Itoa(i+1)
			if i == 0 {
				name = "lobby"
			}
			ns.objects = append(ns.objects, map[string]any{"id": durableID(id, name), "hasStoredData": i%9 != 4})
		}
		slices.SortFunc(ns.objects, func(a, b map[string]any) int { return strings.Compare(a["id"].(string), b["id"].(string)) })
		return ns
	}
	namespaces := []*durableNamespace{
		made(DurableObjectsID, "acme-api", "ChatRoom", true, 1240, 2600, 3.4e8),
		made("b7a90c3e5d1f4826a3c4e9f016d8752b", "acme-api", "RateLimiter", true, 48, 4100, 2.1e6),
		made("e05c64d92b8a4f73915d7ab3c2f8061e", "docs-search", "IndexLock", true, 0, 0, 0),
		made(DurableObjectsLegacyID, "webhooks", "DeliveryState", false, 36, 85, 5.2e7),
	}
	find := func(account, id string) *durableNamespace {
		if account != AccountID {
			return nil
		}
		i := slices.IndexFunc(namespaces, func(ns *durableNamespace) bool { return ns.id == id })
		if i < 0 {
			return nil
		}
		return namespaces[i]
	}
	missing := Refuse(http.StatusNotFound, 10066, "Durable Object namespace not found.")
	const base = "/accounts/{account}/workers/durable_objects/namespaces"
	in := func(h func(r *Request, ns *durableNamespace) Response) Handler {
		return func(r *Request) Response {
			ns := find(r.PathValue("account"), r.PathValue("ns"))
			if ns == nil {
				return missing
			}
			return h(r, ns)
		}
	}

	s.Handle("GET "+base, func(r *Request) Response {
		list := []map[string]any{}
		for _, ns := range namespaces {
			if r.PathValue("account") == AccountID {
				list = append(list, map[string]any{"id": ns.id, "name": ns.script + "_" + ns.class, "script": ns.script, "class": ns.class, "use_sqlite": ns.sqlite})
			}
		}
		return Page(r, list)
	})
	s.Handle("GET "+base+"/{ns}/objects", in(func(r *Request, ns *durableNamespace) Response {
		limit := 1000
		if text := r.URL.Query().Get("limit"); text != "" {
			limit, _ = strconv.Atoi(text)
			if limit < 10 || limit > 10000 {
				return Refuse(http.StatusBadRequest, 10022, "limit must be between 10 and 10000")
			}
		}
		start := 0
		if after := r.URL.Query().Get("cursor"); after != "" {
			start = 1 + slices.IndexFunc(ns.objects, func(o map[string]any) bool { return "after-"+o["id"].(string)[:16] == after })
			if start == 0 {
				return Refuse(http.StatusBadRequest, 10022, "invalid cursor")
			}
		}
		end := min(start+limit, len(ns.objects))
		info := map[string]any{"count": end - start, "cursor": ""}
		if end < len(ns.objects) {
			info["cursor"] = "after-" + ns.objects[end-1]["id"].(string)[:16]
		}
		return envelope(http.StatusOK, map[string]any{"result": append([]map[string]any{}, ns.objects[start:end]...), "result_info": info})
	}))

	// target is the ID that a request names an object by.
	target := func(ns *durableNamespace, id, name, jurisdiction string) (string, *Response) {
		if (id == "") == (name == "") {
			r := Refuse(http.StatusBadRequest, 10021, "Provide either durable_object_id or durable_object_name.")
			return "", &r
		}
		if id != "" {
			if _, err := hex.DecodeString(id); err != nil || len(id) != 64 {
				r := Refuse(http.StatusBadRequest, 10021, "Invalid Durable Object ID.")
				return "", &r
			}
			return strings.ToLower(id), nil
		}
		switch jurisdiction {
		case "none":
			return durableID(ns.id, name), nil
		case "eu", "us", "fedramp":
			return durableID(ns.id, jurisdiction+":"+name), nil
		}
		r := Refuse(http.StatusBadRequest, 10021, "durable_object_name must be paired with a jurisdiction.")
		return "", &r
	}
	notSQLite := Refuse(http.StatusForbidden, 10064, "This Durable Object namespace is not backed by SQLite.")
	stored := func(ns *durableNamespace, id string) bool {
		return slices.ContainsFunc(ns.objects, func(o map[string]any) bool { return o["id"] == id && o["hasStoredData"] == true })
	}

	s.Handle("POST "+base+"/{ns}/query/v2", in(func(r *Request, ns *durableNamespace) Response {
		var in struct {
			ID           string `json:"durable_object_id"`
			Name         string `json:"durable_object_name"`
			Jurisdiction string `json:"jurisdiction"`
			Queries      []struct {
				SQL    string `json:"sql"`
				Params []any  `json:"params"`
			} `json:"queries"`
		}
		r.Decode(&in)
		if !ns.sqlite {
			return notSQLite
		}
		id, refused := target(ns, in.ID, in.Name, in.Jurisdiction)
		if refused != nil {
			return *refused
		}
		if len(in.Queries) == 0 {
			return Refuse(http.StatusBadRequest, 10021, "queries must not be empty.")
		}
		db := ns.databases[id]
		if db == nil {
			db = &d1Database{tables: map[string]*d1Table{}, states: map[string]map[string]*d1Table{}}
			if stored(ns, id) {
				for _, t := range durableRoom() {
					db.tables[t.name] = t
				}
			}
			ns.databases[id] = db
		}
		answer := map[string]any{}
		results := []map[string]any{}
		for _, q := range in.Queries {
			a, refused := db.run(q.SQL, q.Params)
			if refused != "" {
				answer["error"] = string(refused) + ": SQLITE_ERROR"
				break
			}
			one := a.(map[string]any)
			cells, meta := one["results"].(map[string]any), one["meta"].(map[string]any)
			results = append(results, map[string]any{"columns": cells["columns"], "rows": cells["rows"], "meta": map[string]any{"rows_read": meta["rows_read"], "rows_written": meta["rows_written"]}})
		}
		answer["results"] = results
		return Result(answer)
	}))
	s.Handle("GET "+base+"/{ns}/export", in(func(r *Request, ns *durableNamespace) Response {
		q := r.URL.Query()
		if !ns.sqlite {
			return notSQLite
		}
		id, refused := target(ns, q.Get("durable_object_id"), q.Get("durable_object_name"), q.Get("jurisdiction"))
		if refused != nil {
			return *refused
		}
		if text := q.Get("timestamp"); text != "" {
			at, err := time.Parse(time.RFC3339, text)
			if err != nil || at.After(time.Now()) || at.Before(time.Now().Add(-30*24*time.Hour)) {
				return Refuse(http.StatusBadRequest, 10021, "timestamp must be an RFC 3339 time within the past 30 days.")
			}
		}
		if !stored(ns, id) {
			return Refuse(http.StatusNotFound, 10065, "This Durable Object has no stored data.")
		}
		resp := Raw("application/zip", durableArchive(map[string][]byte{"main.sqlite": durableEmpty(), "main.sqlite-wal": nil, "BOOKMARK.txt": []byte("0000007b-0000b26e-00001538-0c3e87bb37b3db5cc52eedb93cd3b96b")}))
		resp.Header = http.Header{"Content-Disposition": {`attachment; filename="` + id + `.zip"`}}
		return resp
	}))

	numbers := func(value func(ns *durableNamespace, share, shape float64, i int) map[string]any) Handler {
		return func(r *Request) Response {
			var in struct {
				Query     string
				Variables struct{ Account, Namespace, Object, From, To string }
			}
			r.Decode(&in)
			groups := []map[string]any{}
			if ns := find(in.Variables.Account, in.Variables.Namespace); ns != nil && ns.load > 0 {
				share := 1.0
				if in.Variables.Object != "" {
					share = 0.02
				}
				dimension, step, layout := "datetimeHour", time.Hour, time.RFC3339
				if !strings.Contains(in.Query, dimension) {
					step, layout, share = 24*time.Hour, time.DateOnly, share*17
				}
				start, _ := time.Parse(time.RFC3339, in.Variables.From)
				end, _ := time.Parse(time.RFC3339, in.Variables.To)
				for i := 0; !start.Add(time.Duration(i) * step).After(end); i++ {
					at := start.Add(time.Duration(i) * step)
					// Busy by day and calm by night, and never twice the same.
					shape := 0.55 + 0.35*math.Sin(float64(at.Hour()-9)*math.Pi/12) + 0.1*float64(i*7%10)/10
					g := value(ns, share, shape, i)
					if g == nil {
						continue
					}
					dimensions, _ := g["dimensions"].(map[string]any)
					if dimensions == nil {
						dimensions = map[string]any{}
					}
					dimensions["time"] = at.Format(layout)
					g["dimensions"] = dimensions
					groups = append(groups, g)
				}
			}
			body, _ := json.Marshal(map[string]any{"data": map[string]any{"viewer": map[string]any{"accounts": []any{map[string]any{"groups": groups}}}}, "errors": nil})
			return Raw("application/json", body)
		}
	}
	s.HandleGraphQL("durableObjectsInvocationsAdaptiveGroups", numbers(func(ns *durableNamespace, share, shape float64, i int) map[string]any {
		requests := int(ns.load * share * shape)
		failed := requests / 300
		if i%24 == 15 {
			failed = requests / 8
		}
		return map[string]any{"sum": map[string]any{"requests": requests, "errors": failed}}
	}))
	s.HandleGraphQL("durableObjectsPeriodicGroups", numbers(func(ns *durableNamespace, share, shape float64, _ int) map[string]any {
		return map[string]any{"sum": map[string]any{"duration": ns.load * share * shape * 0.0137}}
	}))
	s.HandleGraphQL("durableObjectsSqlStorageGroups", numbers(func(ns *durableNamespace, _, _ float64, i int) map[string]any {
		if !ns.sqlite || i%5 == 2 {
			// It is measured about every hour and a half.
			return nil
		}
		return map[string]any{"max": map[string]any{"storedBytes": int64(ns.bytes * (0.9 + float64(i)*0.004))}}
	}))
	s.HandleGraphQL("durableObjectsStorageGroups", numbers(func(ns *durableNamespace, _, _ float64, i int) map[string]any {
		if ns.sqlite {
			return nil
		}
		return map[string]any{"dimensions": map[string]any{"namespaceIds": []string{ns.id, "0f6d2c1be97a4d5083b2f4c6a81e7d39"}}, "max": map[string]any{"storedBytes": int64(ns.bytes * (0.9 + float64(i)*0.004))}}
	}))
}

// durableRoom are the tables of a chat room.
func durableRoom() []*d1Table {
	messages := &d1Table{name: "messages", sql: "CREATE TABLE messages (\n  id INTEGER PRIMARY KEY,\n  author TEXT NOT NULL,\n  body TEXT NOT NULL,\n  sent_at INTEGER NOT NULL,\n  edited_at INTEGER\n)",
		columns: []d1Column{{name: "id", typ: "INTEGER", key: 1}, {name: "author", typ: "TEXT", notNull: true}, {name: "body", typ: "TEXT", notNull: true}, {name: "sent_at", typ: "INTEGER", notNull: true}, {name: "edited_at", typ: "INTEGER"}}}
	lines := [][2]string{{"mika", "Deploy is out, watching the error rate"}, {"jonas", "Looks flat so far"}, {"ada", "One retry storm from the queue at 09:12, already drained"}, {"mika", "Good. I will close the incident at noon"}}
	for i := range int64(24) {
		l := lines[i%4]
		row := []any{i + 1, l[0], l[1], demoTime.Unix() - 60*(24-i), nil}
		if i%6 == 2 {
			row[4] = demoTime.Unix() - 60*(24-i) + 20
		}
		messages.rows, messages.ids = append(messages.rows, row), append(messages.ids, i+1)
	}
	members := &d1Table{name: "members", sql: "CREATE TABLE members (\n  name TEXT PRIMARY KEY,\n  joined_at INTEGER NOT NULL\n)", columns: []d1Column{{name: "name", typ: "TEXT", key: 1}, {name: "joined_at", typ: "INTEGER", notNull: true}},
		rows: [][]any{{"ada", demoTime.Unix() - 86400}, {"jonas", demoTime.Unix() - 7200}, {"mika", demoTime.Unix() - 5400}}, ids: []int64{1, 2, 3}}
	return []*d1Table{messages, members}
}

// durableEmpty is an SQLite database without tables, in the 4096 bytes of its one page.
func durableEmpty() []byte {
	page := make([]byte, 4096)
	copy(page, "SQLite format 3\x00")
	// The page's size, WAL for reading and writing, and the payload fractions that are the only ones allowed.
	copy(page[16:], []byte{0x10, 0x00, 2, 2, 0, 64, 32, 32})
	put := func(at int, v uint32) { binary.BigEndian.PutUint32(page[at:], v) }
	// The file's counter and length in pages, the schema's format and the text encoding, UTF-8.
	put(24, 1)
	put(28, 1)
	put(44, 4)
	put(56, 1)
	put(92, 1)
	put(96, 3046000)
	// The root of the schema's table: a leaf without cells, whose content starts at the page's end.
	copy(page[100:], []byte{0x0d, 0, 0, 0, 0, 0x10, 0x00, 0})
	return page
}

// durableArchive is a zip of files, stored without compression as the real one is.
func durableArchive(files map[string][]byte) []byte {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for _, name := range []string{"main.sqlite", "main.sqlite-wal", "BOOKMARK.txt", "INCOMPLETE.txt"} {
		data, ok := files[name]
		if !ok {
			continue
		}
		w, err := z.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store, Modified: demoTime})
		if err == nil {
			_, err = w.Write(data)
		}
		if err != nil {
			panic(fmt.Sprintf("cftest: %v", err))
		}
	}
	if err := z.Close(); err != nil {
		panic(fmt.Sprintf("cftest: %v", err))
	}
	return b.Bytes()
}
