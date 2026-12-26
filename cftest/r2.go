package cftest

import (
	"bytes"
	"cmp"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

func init() { services = append(services, r2Data) }

var r2Name = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,61}[a-z0-9]$`)

// r2Class reports whether a request can name this storage class, or none.
func r2Class(class string) bool {
	return slices.Contains([]string{"", "Standard", "InfrequentAccess"}, class)
}

type r2Object struct {
	key, kind, class string
	size             int64
	body             []byte
	modified         time.Time
}

// content is the object's body, zeros where the demo has only a size.
func (o r2Object) content() []byte {
	if o.body != nil {
		return o.body
	}
	return make([]byte, o.size)
}

type r2Bucket struct {
	name, location, jurisdiction, class string
	created                             time.Time
	objects                             []r2Object
	devOn                               bool
	domains                             []map[string]any
	cors, lifecycle, locks              []any
	// notices are the event notifications, each with the name of the queue it goes to.
	notices []r2Notice
	jobs    map[string]*r2Job
	// catalog has Basin Catalog on, and cataloged says that it once was. tables are the catalog's.
	catalog, cataloged bool
	tables             []r2Table
	// sippy is what Cloudflare answers of the bucket's Sippy, nil while it is off.
	sippy map[string]any
}

type r2Notice struct {
	queue string
	rule  map[string]any
}

type r2Job struct {
	prefix, status string
	deleted        int64
}

func (j *r2Job) json(id string) map[string]any {
	return map[string]any{"id": id, "jobType": "prefixDelete", "status": j.status, "startTime": demoTime, "prefixDelete": map[string]any{"prefix": j.prefix, "deletedObjects": j.deleted, "isBucketClear": j.prefix == ""}}
}

// locked reports whether a lock rule keeps the object at key, if there is one.
func (b *r2Bucket) locked(key string) bool {
	i := slices.IndexFunc(b.objects, func(o r2Object) bool { return o.key == key })
	return i >= 0 && slices.ContainsFunc(b.locks, func(rule any) bool {
		m := rule.(map[string]any)
		prefix, _ := m["prefix"].(string)
		if m["enabled"] != true || !strings.HasPrefix(key, prefix) {
			return false
		}
		condition := m["condition"].(map[string]any)
		switch condition["type"] {
		case "Age":
			var seconds float64
			switch n := condition["maxAgeSeconds"].(type) {
			case float64:
				seconds = n
			case int:
				seconds = float64(n)
			}
			return demoTime.Sub(b.objects[i].modified).Seconds() < seconds
		case "Date":
			until, _ := time.Parse(time.RFC3339, condition["date"].(string))
			return demoTime.Before(until)
		}
		return true
	})
}

func (b *r2Bucket) put(o r2Object) {
	i, found := slices.BinarySearchFunc(b.objects, o.key, func(o r2Object, key string) int { return strings.Compare(o.key, key) })
	if found {
		b.objects[i] = o
		return
	}
	b.objects = slices.Insert(b.objects, i, o)
}

func (b *r2Bucket) json() map[string]any {
	return map[string]any{"name": b.name, "creation_date": b.created, "location": strings.ToUpper(b.location), "jurisdiction": b.jurisdiction, "storage_class": b.class}
}

// r2Picture is a small landscape, for a preview to show.
func r2Picture() []byte {
	const w, h = 320, 200
	m := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			c := color.RGBA{uint8(250 - y/2), uint8(170 - y/4), uint8(90 + y/2), 255}
			if dx, dy := x-232, y-56; dx*dx+dy*dy < 26*26 {
				c = color.RGBA{255, 236, 200, 255}
			}
			if y > 130+(x-110)*(x-110)/260 {
				c = color.RGBA{44, 72, 98, 255}
			}
			if y > 150+(x-250)*(x-250)/200 {
				c = color.RGBA{28, 50, 74, 255}
			}
			m.SetRGBA(x, y, c)
		}
	}
	var b bytes.Buffer
	_ = png.Encode(&b, m)
	return b.Bytes()
}

func r2Demo() []*r2Bucket {
	day := func(n int) time.Time { return demoTime.AddDate(0, 0, -n) }
	assets := &r2Bucket{name: "acme-assets", location: "weur", jurisdiction: "default", class: "Standard", created: day(412), devOn: true,
		domains: []map[string]any{{"domain": "cdn.example.com", "enabled": true, "minTLS": "1.2", "zoneId": ZoneID, "zoneName": "example.com", "status": map[string]any{"ownership": "active", "ssl": "active"}}},
		cors: []any{map[string]any{"id": "web", "allowed": map[string]any{"origins": []string{"https://example.com", "https://www.example.com"}, "methods": []string{"GET", "HEAD"}, "headers": []string{"range"}},
			"exposeHeaders": []string{"ETag"}, "maxAgeSeconds": 3600}},
		lifecycle: []any{
			map[string]any{"id": "Default Multipart Abort Rule", "enabled": true, "conditions": map[string]any{"prefix": ""}, "abortMultipartUploadsTransition": map[string]any{"condition": map[string]any{"type": "Age", "maxAge": 604800}}},
			map[string]any{"id": "Expire temporary files", "enabled": true, "conditions": map[string]any{"prefix": "tmp/"}, "deleteObjectsTransition": map[string]any{"condition": map[string]any{"type": "Age", "maxAge": 2592000}}},
		},
		locks: []any{map[string]any{"id": "Signed contracts", "enabled": true, "prefix": "legal/", "condition": map[string]any{"type": "Age", "maxAgeSeconds": 31536000}}}}
	add := func(b *r2Bucket, key, kind string, size int64, body string, age int) {
		o := r2Object{key: key, kind: kind, class: b.class, size: size, modified: day(age)}
		if body != "" {
			o.body, o.size = []byte(body), int64(len(body))
		}
		b.put(o)
	}
	picture := string(r2Picture())
	add(assets, "index.html", "text/html", 0, "<!doctype html>\n<html lang=\"en\">\n  <head>\n    <meta charset=\"utf-8\">\n    <title>Acme</title>\n    <link rel=\"stylesheet\" href=\"/css/site.css\">\n  </head>\n  <body>\n    <h1>Everything for the road ahead</h1>\n  </body>\n</html>\n", 3)
	add(assets, "robots.txt", "text/plain", 0, "User-agent: *\nDisallow: /tmp/\n", 90)
	add(assets, "catalogue 2026.pdf", "application/pdf", 18_743_296, "", 26)
	add(assets, "sunrise.png", "image/png", 0, picture, 12)
	add(assets, "css/site.css", "text/css", 0, "body {\n  margin: 0;\n  font: 16px/1.5 system-ui;\n}\n", 3)
	add(assets, "css/print.css", "text/css", 0, "nav { display: none }\n", 60)
	add(assets, "images/hero.png", "image/png", 0, picture, 12)
	add(assets, "images/logo.svg", "image/svg+xml", 0, "<svg xmlns=\"http://www.w3.org/2000/svg\" viewBox=\"0 0 32 32\"><circle cx=\"16\" cy=\"16\" r=\"14\" fill=\"#f6821f\"/></svg>\n", 200)
	add(assets, "images/products/boots.webp", "image/webp", 214_310, "", 40)
	add(assets, "images/products/tent.webp", "image/webp", 361_772, "", 40)
	add(assets, "tmp/draft #3 (50%)?.txt", "text/plain", 0, "Not final.\n", 1)
	add(assets, "tmp/été/日本語 メモ.txt", "text/plain", 0, "Notes from the Kyoto shoot.\n", 1)
	add(assets, "video/launch-teaser-final-cut-with-subtitles-and-music-1080p-for-the-spring-campaign.mp4", "video/mp4", 48_318_382, "", 9)

	backups := &r2Bucket{name: "acme-backups", location: "enam", jurisdiction: "default", class: "InfrequentAccess", created: day(300),
		sippy: map[string]any{"enabled": true, "source": map[string]any{"provider": "aws", "bucket": "acme-nightly", "region": "us-east-1"}, "destination": map[string]any{"provider": "r2", "account": AccountID, "bucket": "acme-backups", "accessKeyId": "7a1f0c62d95e4b38a40bd1e6f2c7935d"}}}
	for i := range 640 {
		add(backups, "db/"+demoTime.AddDate(0, 0, -i).Format("2006-01-02")+".sql.gz", "application/gzip", 2_100_000+int64(i%17)*31_337, "", i)
	}
	records := &r2Bucket{name: "acme-customer-records", location: "eeur", jurisdiction: "eu", class: "Standard", created: day(120)}
	add(records, "2026/contracts.csv", "text/csv", 0, "id,signed\n1,2026-03-01\n", 30)
	lake := &r2Bucket{name: "acme-lakehouse", location: "enam", jurisdiction: "default", class: "Standard", created: day(48), catalog: true, cataloged: true, tables: r2Tables()}
	add(lake, "__r2_data_catalog/0193f6a2/orders/data/00000-0-4f1c.parquet", "application/octet-stream", 7_340_032, "", 2)
	add(lake, "__r2_data_catalog/0193f6a2/orders/metadata/00001-9a7e.metadata.json", "application/json", 0, "{\"format-version\": 2, \"table-uuid\": \"0193f6a2-5d7e-7c11-a0f4-6b1f0c2d9e35\"}\n", 2)
	add(lake, "exports/orders.csv", "text/csv", 0, "id,total\n1,42.50\n", 2)
	empty := &r2Bucket{name: "staging", location: "wnam", jurisdiction: "default", class: "Standard", created: day(6)}
	return []*r2Bucket{assets, backups, records, lake, empty}
}

// r2Data answers the buckets of the account in every jurisdiction, and what is in them.
func r2Data(s *Server) {
	buckets := r2Demo()
	// A request about a bucket finds it only in the jurisdiction its header names, as Cloudflare's do.
	in := func(r *Request) string { return cmp.Or(r.Header.Get("cf-r2-jurisdiction"), "default") }
	find := func(r *Request, name string) *r2Bucket {
		for _, b := range buckets {
			if b.name == name && b.jurisdiction == in(r) {
				return b
			}
		}
		return nil
	}
	handle := func(method, path string, h func(*Request, *r2Bucket) Response) {
		s.Handle(method+" /accounts/{account}/r2/buckets/{bucket}"+path, func(r *Request) Response {
			b := find(r, r.PathValue("bucket"))
			if b == nil {
				return Refuse(http.StatusNotFound, 10006, "The specified bucket does not exist.")
			}
			return h(r, b)
		})
	}

	badClass := Refuse(http.StatusBadRequest, 10040, "The storage class you provided is not valid.")

	const lockedCode, lockedText = 10069, "Object is protected by a bucket lock rule and cannot be modified or deleted."
	locked := Refuse(http.StatusConflict, lockedCode, lockedText)

	// guarded refuses a change that asks whether Basin Catalog is on, where it is; one that does not ask goes through.
	guarded := func(h func(*Request, *r2Bucket) Response) func(*Request, *r2Bucket) Response {
		return func(r *Request, b *r2Bucket) Response {
			if b.catalog && r.Header.Get("cf-r2-data-catalog-check") == "true" {
				return Refuse(http.StatusConflict, 10081, "Data catalog is enabled for this bucket.")
			}
			return h(r, b)
		}
	}

	s.Handle("GET /accounts/{account}/r2/buckets", func(r *Request) Response {
		if strings.HasPrefix(in(r), "fedramp") {
			return Refuse(http.StatusForbidden, 10042, "This jurisdiction is not available to the account.")
		}
		list := []map[string]any{}
		for _, b := range buckets {
			if b.jurisdiction == in(r) {
				// A list has only these two.
				list = append(list, map[string]any{"name": b.name, "creation_date": b.created})
			}
		}
		return Result(map[string]any{"buckets": list})
	})
	s.Handle("POST /accounts/{account}/r2/buckets", func(r *Request) Response {
		var body struct{ Name, LocationHint, StorageClass string }
		r.Decode(&body)
		switch {
		case !r2Name.MatchString(body.Name):
			return Refuse(http.StatusBadRequest, 10005, "The specified bucket name is not valid.")
		case body.LocationHint != "" && !slices.Contains([]string{"apac", "eeur", "enam", "weur", "wnam", "oc"}, body.LocationHint):
			return Refuse(http.StatusBadRequest, 10040, "The location hint you provided is not valid.")
		case !r2Class(body.StorageClass):
			return badClass
		}
		if find(r, body.Name) != nil {
			return Refuse(http.StatusConflict, 10073, "The bucket you tried to create already exists, and you own it.")
		}
		b := &r2Bucket{name: body.Name, location: cmp.Or(body.LocationHint, "weur"), jurisdiction: in(r), class: cmp.Or(body.StorageClass, "Standard"), created: demoTime}
		buckets = append(buckets, b)
		return Result(b.json())
	})
	handle("GET", "", func(_ *Request, b *r2Bucket) Response { return Result(b.json()) })
	handle("PATCH", "", func(r *Request, b *r2Bucket) Response {
		class := r.Header.Get("cf-r2-storage-class")
		if !r2Class(class) {
			return badClass
		}
		b.class = cmp.Or(class, b.class)
		return Result(b.json())
	})
	handle("DELETE", "", func(_ *Request, b *r2Bucket) Response {
		if len(b.objects) > 0 {
			return Refuse(http.StatusConflict, 10008, "The bucket you tried to delete is not empty.")
		}
		buckets = slices.DeleteFunc(buckets, func(o *r2Bucket) bool { return o == b })
		return Result(map[string]any{})
	})

	handle("GET", "/objects", r2List)
	missing := Refuse(http.StatusNotFound, 10007, "The specified key does not exist.")
	object := func(r *Request, b *r2Bucket) int {
		return slices.IndexFunc(b.objects, func(o r2Object) bool { return o.key == r.PathValue("key") })
	}
	handle("GET", "/objects/{key...}", func(r *Request, b *r2Bucket) Response {
		i := object(r, b)
		if i < 0 {
			return missing
		}
		return Raw(b.objects[i].kind, b.objects[i].content())
	})
	handle("PUT", "/objects/{key...}", guarded(func(r *Request, b *r2Bucket) Response {
		if r.ContentLength < 0 {
			return Refuse(http.StatusLengthRequired, 10033, "You must provide the Content-Length HTTP header.")
		}
		if len(r.PathValue("key")) > 1024 {
			return Refuse(http.StatusBadRequest, 10020, "The specified object name is not valid.")
		}
		if !r2Class(r.Header.Get("cf-r2-storage-class")) {
			return badClass
		}
		if b.locked(r.PathValue("key")) {
			return locked
		}
		o := r2Object{key: r.PathValue("key"), kind: r.Header.Get("Content-Type"), class: cmp.Or(r.Header.Get("cf-r2-storage-class"), b.class), size: int64(len(r.Body)), body: r.Body, modified: demoTime}
		b.put(o)
		return Result(map[string]any{"key": o.key, "etag": "9b2cf535f27731c974343645a3985328", "size": strconv.FormatInt(o.size, 10), "storage_class": o.class, "uploaded": o.modified, "version": "7e9b"})
	}))
	handle("DELETE", "/objects", guarded(func(r *Request, b *r2Bucket) Response {
		var keys []string
		r.Decode(&keys)
		if len(keys) < 1 || len(keys) > 1000 {
			return Refuse(http.StatusBadRequest, 10031, "Between 1 and 1000 object keys must be provided.")
		}
		var failed []map[string]any
		for _, key := range keys {
			i := slices.IndexFunc(b.objects, func(o r2Object) bool { return o.key == key })
			if i < 0 {
				failed = append(failed, map[string]any{"code": 10007, "message": "The specified key does not exist."})
				continue
			}
			if b.locked(key) {
				failed = append(failed, map[string]any{"code": lockedCode, "message": lockedText})
				continue
			}
			b.objects = slices.Delete(b.objects, i, i+1)
		}
		if len(failed) > 0 {
			return envelope(http.StatusOK, map[string]any{"success": false, "result": nil, "errors": failed})
		}
		return Result([]any{})
	}))
	handle("DELETE", "/objects/{key...}", guarded(func(r *Request, b *r2Bucket) Response {
		// The API's reference says of deleting objects that one can fail for not being there, unlike S3.
		i := object(r, b)
		if i < 0 {
			return missing
		}
		if b.locked(r.PathValue("key")) {
			return locked
		}
		b.objects = slices.Delete(b.objects, i, i+1)
		return Result(map[string]any{"key": r.PathValue("key")})
	}))

	handle("POST", "/jobs", guarded(func(r *Request, b *r2Bucket) Response {
		var body struct{ JobType, Prefix string }
		r.Decode(&body)
		if body.Prefix != "" && !strings.HasSuffix(body.Prefix, "/") {
			return Refuse(http.StatusBadRequest, 10012, "The prefix must end with a slash.")
		}
		// A bucket is not emptied while it has a lock rule; what the refusal says is not in the documentation.
		if body.Prefix == "" && len(b.locks) > 0 {
			return locked
		}
		if b.jobs == nil {
			b.jobs = map[string]*r2Job{}
		}
		id := s.ID()
		b.jobs[id] = &r2Job{prefix: body.Prefix, status: "ENQUEUED"}
		return Result(b.jobs[id].json(id))
	}))
	handle("GET", "/jobs/{job}", func(r *Request, b *r2Bucket) Response {
		id := r.PathValue("job")
		j := b.jobs[id]
		if j == nil {
			return Refuse(http.StatusNotFound, 10082, "The specified job does not exist.")
		}
		// Each question finds the job a step further on.
		switch j.status {
		case "ENQUEUED":
			j.status = "RUNNING"
		case "RUNNING":
			before := len(b.objects)
			b.objects = slices.DeleteFunc(b.objects, func(o r2Object) bool { return strings.HasPrefix(o.key, j.prefix) && !b.locked(o.key) })
			j.status, j.deleted = "COMPLETED", int64(before-len(b.objects))
		}
		return Result(j.json(id))
	})

	r2Settings(s, handle, guarded)
	r2Notices(s, buckets[0], find)
	r2Catalogs(s, find)
	r2Migration(s, find)
}

// r2Notices answers the event notifications of buckets, whose paths are apart from the rest of R2's. assets has one to start with.
func r2Notices(s *Server, assets *r2Bucket, find func(r *Request, name string) *r2Bucket) {
	assets.notices = []r2Notice{{queue: "image-uploads", rule: map[string]any{"ruleId": "8f3f1a52-6c0e-4d0b-9f57-2b7c5e90a1d4", "createdAt": demoTime.AddDate(0, -2, 0), "actions": []any{"PutObject", "CopyObject", "CompleteMultipartUpload"}, "prefix": "images/", "suffix": ".jpg", "description": "Thumbnails"}}}
	handle := func(method, path string, h func(r *Request, b *r2Bucket, queue string) Response) {
		s.Handle(method+" /accounts/{account}/event_notifications/r2/{bucket}/configuration"+path, func(r *Request) Response {
			b := find(r, r.PathValue("bucket"))
			if b == nil {
				return Refuse(http.StatusNotFound, 10006, "The specified bucket does not exist.")
			}
			_, queue := s.queue(r.PathValue("account"), r.PathValue("queue"))
			if queue == "" && r.PathValue("queue") != "" {
				return Refuse(http.StatusNotFound, 11001, "The specified queue does not exist.")
			}
			return h(r, b, queue)
		})
	}
	text := func(rule map[string]any, key string) string { t, _ := rule[key].(string); return t }
	// clash reports whether an event could match both rules.
	clash := func(a, b map[string]any) bool {
		both := slices.ContainsFunc(a["actions"].([]any), func(action any) bool { return slices.Contains(b["actions"].([]any), action) })
		p, q, x, y := text(a, "prefix"), text(b, "prefix"), text(a, "suffix"), text(b, "suffix")
		return both && (strings.HasPrefix(p, q) || strings.HasPrefix(q, p)) && (strings.HasSuffix(x, y) || strings.HasSuffix(y, x))
	}
	handle("GET", "", func(r *Request, b *r2Bucket, _ string) Response {
		list := []map[string]any{}
		for _, n := range b.notices {
			i := slices.IndexFunc(list, func(q map[string]any) bool { return q["queueName"] == n.queue })
			if i < 0 {
				id, _ := s.queue(r.PathValue("account"), n.queue)
				i, list = len(list), append(list, map[string]any{"queueId": id, "queueName": n.queue, "rules": []any{}})
			}
			list[i]["rules"] = append(list[i]["rules"].([]any), n.rule)
		}
		return Result(map[string]any{"bucketName": b.name, "queues": list})
	})
	handle("PUT", "/queues/{queue}", func(r *Request, b *r2Bucket, queue string) Response {
		var body struct{ Rules []map[string]any }
		r.Decode(&body)
		added := []r2Notice{}
		for _, rule := range body.Rules {
			actions, _ := rule["actions"].([]any)
			if len(actions) == 0 || slices.ContainsFunc(actions, func(a any) bool {
				return !slices.Contains([]any{"PutObject", "CopyObject", "DeleteObject", "CompleteMultipartUpload", "LifecycleDeletion"}, a)
			}) {
				return Refuse(http.StatusBadRequest, 11017, "The rules you provided did not validate against our published schema.")
			}
			// What the refusal says is not in the reference, only that there is one.
			if slices.ContainsFunc(append(slices.Clone(b.notices), added...), func(n r2Notice) bool { return clash(n.rule, rule) }) {
				return Refuse(http.StatusConflict, 11020, "The rule overlaps an existing event notification rule of this bucket.")
			}
			rule["ruleId"], rule["createdAt"] = s.ID(), demoTime
			added = append(added, r2Notice{queue, rule})
		}
		b.notices = append(b.notices, added...)
		return Result(map[string]any{})
	})
	handle("DELETE", "/queues/{queue}", func(r *Request, b *r2Bucket, queue string) Response {
		var body struct{ RuleIDs []string }
		r.Decode(&body)
		before := len(b.notices)
		// Without IDs all of the queue's go.
		b.notices = slices.DeleteFunc(b.notices, func(n r2Notice) bool {
			return n.queue == queue && (len(body.RuleIDs) == 0 || slices.Contains(body.RuleIDs, n.rule["ruleId"].(string)))
		})
		if len(b.notices) == before {
			return Refuse(http.StatusNotFound, 11018, "The specified event notification rule does not exist.")
		}
		return Result(map[string]any{})
	})
}

// r2List lists a bucket's keys as Cloudflare does: a page is so many keys and folders together.
func r2List(r *Request, b *r2Bucket) Response {
	q := r.URL.Query()
	prefix, delimiter, after := q.Get("prefix"), q.Get("delimiter"), q.Get("cursor")
	limit, err := strconv.Atoi(q.Get("per_page"))
	if err != nil {
		limit = 20
	}
	if limit < 1 || limit > 1000 {
		return Refuse(http.StatusBadRequest, 10031, "per_page must be between 1 and 1000.")
	}
	objects, folders, last, truncated := []map[string]any{}, []string{}, "", false
	for _, o := range b.objects {
		rest, ok := strings.CutPrefix(o.key, prefix)
		if !ok {
			continue
		}
		entry, isFolder := o.key, false
		if head, _, found := strings.Cut(rest, delimiter); delimiter != "" && found {
			entry, isFolder = prefix+head+delimiter, true
		}
		if entry <= after || entry == last {
			continue
		}
		if len(objects)+len(folders) == limit {
			truncated = true
			break
		}
		if last = entry; isFolder {
			folders = append(folders, entry)
			continue
		}
		objects = append(objects, map[string]any{"key": o.key, "size": o.size, "etag": "9b2cf535f27731c974343645a3985328", "last_modified": o.modified, "storage_class": o.class, "http_metadata": map[string]any{"contentType": o.kind}, "custom_metadata": map[string]any{}})
	}
	info := map[string]any{"per_page": limit, "delimited": folders, "is_truncated": truncated}
	if truncated {
		info["cursor"] = last
	}
	return envelope(http.StatusOK, map[string]any{"result": objects, "result_info": info})
}

// r2Settings answers the domains and rules of a bucket, and how much is in it.
func r2Settings(s *Server, handle func(method, path string, h func(*Request, *r2Bucket) Response), guarded func(func(*Request, *r2Bucket) Response) func(*Request, *r2Bucket) Response) {
	dev := func(b *r2Bucket) Response {
		return Result(map[string]any{"bucketId": "0113a9e4549cf9b1ff1bf56e04da0cef", "domain": "pub-0113a9e4549cf9b1ff1bf56e04da0cef.r2.dev", "enabled": b.devOn})
	}
	handle("GET", "/domains/managed", func(_ *Request, b *r2Bucket) Response { return dev(b) })
	handle("PUT", "/domains/managed", func(r *Request, b *r2Bucket) Response {
		var body struct{ Enabled bool }
		r.Decode(&body)
		b.devOn = body.Enabled
		return dev(b)
	})
	domain := func(r *Request, b *r2Bucket) int {
		return slices.IndexFunc(b.domains, func(d map[string]any) bool { return d["domain"] == r.PathValue("domain") })
	}
	noDomain := Refuse(http.StatusNotFound, 10053, "The specified domain is not connected to this bucket.")
	handle("GET", "/domains/custom", func(_ *Request, b *r2Bucket) Response {
		return Result(map[string]any{"domains": append([]map[string]any{}, b.domains...)})
	})
	handle("POST", "/domains/custom", func(r *Request, b *r2Bucket) Response {
		var body struct {
			Domain, ZoneID string
			Enabled        *bool
		}
		r.Decode(&body)
		if body.Domain == "" || body.ZoneID == "" || body.Enabled == nil {
			return Refuse(http.StatusBadRequest, 10040, "A custom domain needs its name, its zone and whether it is enabled.")
		}
		if slices.ContainsFunc(b.domains, func(d map[string]any) bool { return d["domain"] == body.Domain }) {
			return Refuse(http.StatusConflict, 10052, "The domain is already connected to a bucket.")
		}
		b.domains = append(b.domains, map[string]any{"domain": body.Domain, "enabled": *body.Enabled, "minTLS": "1.0", "zoneId": body.ZoneID, "zoneName": "example.com", "status": map[string]any{"ownership": "pending", "ssl": "initializing"}})
		return Result(map[string]any{"domain": body.Domain, "enabled": *body.Enabled})
	})
	handle("PUT", "/domains/custom/{domain}", func(r *Request, b *r2Bucket) Response {
		i := domain(r, b)
		if i < 0 {
			return noDomain
		}
		r.Decode(&b.domains[i])
		return Result(map[string]any{"domain": r.PathValue("domain"), "enabled": b.domains[i]["enabled"]})
	})
	handle("DELETE", "/domains/custom/{domain}", func(r *Request, b *r2Bucket) Response {
		i := domain(r, b)
		if i < 0 {
			return noDomain
		}
		b.domains = slices.Delete(b.domains, i, i+1)
		return Result(map[string]any{"domain": r.PathValue("domain")})
	})

	type object = map[string]any
	// rules reads the rules of a request, refusing one that valid does not take.
	rules := func(r *Request, valid func(rule object) bool) ([]any, bool) {
		var body struct{ Rules []any }
		if json.Unmarshal(r.Body, &body) != nil {
			return nil, false
		}
		return body.Rules, !slices.ContainsFunc(body.Rules, func(rule any) bool {
			m, ok := rule.(object)
			return !ok || !valid(m)
		})
	}
	validCORS := func(rule object) bool {
		allowed, _ := rule["allowed"].(object)
		_, origins := allowed["origins"].([]any)
		methods, ok := allowed["methods"].([]any)
		return origins && ok && !slices.ContainsFunc(methods, func(m any) bool { return !slices.Contains([]any{"GET", "PUT", "POST", "DELETE", "HEAD"}, m) })
	}
	// timed reports whether a transition, if there is one, says when: after an age or, unless byAge, on a date.
	timed := func(transition any, byAge bool) bool {
		if transition == nil {
			return true
		}
		t, _ := transition.(object)
		condition, _ := t["condition"].(object)
		switch condition["type"] {
		case "Age":
			age, ok := condition["maxAge"].(float64)
			return ok && age == math.Trunc(age)
		case "Date":
			date, _ := condition["date"].(string)
			_, err := time.Parse(time.RFC3339, date)
			return !byAge && err == nil
		}
		return false
	}
	validLifecycle := func(rule object) bool {
		id, _ := rule["id"].(string)
		_, enabled := rule["enabled"].(bool)
		conditions, _ := rule["conditions"].(object)
		_, prefix := conditions["prefix"].(string)
		classes, _ := rule["storageClassTransitions"].([]any)
		return id != "" && enabled && prefix && timed(rule["abortMultipartUploadsTransition"], true) && timed(rule["deleteObjectsTransition"], false) && !slices.ContainsFunc(classes, func(t any) bool {
			m, _ := t.(object)
			return m["storageClass"] != "InfrequentAccess" || !timed(t, false)
		})
	}
	malformed := Refuse(http.StatusBadRequest, 10040, "The rules you provided did not validate against our published schema.")
	handle("GET", "/cors", func(_ *Request, b *r2Bucket) Response {
		if len(b.cors) == 0 {
			return Refuse(http.StatusNotFound, 10059, "The CORS configuration does not exist.")
		}
		return Result(map[string]any{"rules": b.cors})
	})
	handle("PUT", "/cors", func(r *Request, b *r2Bucket) Response {
		list, ok := rules(r, validCORS)
		if !ok {
			return malformed
		}
		b.cors = list
		return Result(map[string]any{})
	})
	handle("DELETE", "/cors", func(_ *Request, b *r2Bucket) Response {
		b.cors = nil
		return Result(map[string]any{})
	})
	handle("GET", "/lifecycle", func(_ *Request, b *r2Bucket) Response {
		return Result(map[string]any{"rules": append([]any{}, b.lifecycle...)})
	})
	handle("PUT", "/lifecycle", guarded(func(r *Request, b *r2Bucket) Response {
		ids := map[string]bool{}
		// The API's reference calls a rule's id unique.
		list, ok := rules(r, func(rule object) bool {
			id, _ := rule["id"].(string)
			known := ids[id]
			ids[id] = true
			return !known && validLifecycle(rule)
		})
		if !ok {
			return malformed
		}
		b.lifecycle = list
		return Result(map[string]any{})
	}))

	validLock := func(rule object) bool {
		id, _ := rule["id"].(string)
		_, enabled := rule["enabled"].(bool)
		condition, _ := rule["condition"].(object)
		age, timed := condition["maxAgeSeconds"].(float64)
		date, _ := condition["date"].(string)
		_, err := time.Parse(time.RFC3339, date)
		return id != "" && enabled && (condition["type"] == "Age" && timed && age == math.Trunc(age) || condition["type"] == "Date" && err == nil || condition["type"] == "Indefinite")
	}
	handle("GET", "/lock", func(_ *Request, b *r2Bucket) Response {
		return Result(map[string]any{"rules": append([]any{}, b.locks...)})
	})
	handle("PUT", "/lock", func(r *Request, b *r2Bucket) Response {
		list, ok := rules(r, validLock)
		if !ok || len(list) > 1000 {
			return malformed
		}
		b.locks = list
		return Result(map[string]any{})
	})

	r2Metrics(s)
}

// r2Load is what a bucket of the demo is asked for in an hour, and how much it holds now.
type r2Load struct {
	written, listed, read, checked, deleted float64
	down, up                                float64
	objects, size                           int64
	// cold is the part of them in Infrequent Access.
	cold float64
}

// r2Metrics answers the analytics of the demo's buckets, by the names Cloudflare has for them there.
func r2Metrics(s *Server) {
	loads := map[string]r2Load{
		"acme-assets":              {written: 6, listed: 34, read: 3_870, checked: 212, deleted: 2, down: 2_140_000_000, up: 31_000_000, objects: 48_213, size: 91_268_055_040, cold: 0.2},
		"acme-backups":             {written: 1.4, listed: 2, checked: 4, up: 2_350_000, objects: 640, size: 1_503_238_553},
		"acme-lakehouse":           {written: 18, listed: 7, read: 164, checked: 31, down: 38_000_000, up: 7_340_032, objects: 3, size: 7_340_132},
		"eu_acme-customer-records": {listed: 1.2, read: 2.6, objects: 1, size: 25},
	}
	answer := func(key string, groups []any) Response {
		body, _ := json.Marshal(map[string]any{"data": map[string]any{"viewer": map[string]any{"accounts": []any{map[string]any{key: groups}}}}, "errors": nil})
		return Raw("application/json", body)
	}
	type object = map[string]any
	// numbers answers a dataset with the groups value makes of each hour or day: hours is how many a group is about, ago how many days back.
	numbers := func(value func(l r2Load, hours, shape, ago float64, i int) []object) Handler {
		return func(r *Request) Response {
			var in struct {
				Query     string
				Variables struct{ Bucket, From, To string }
			}
			r.Decode(&in)
			l, ok := loads[in.Variables.Bucket]
			groups := []any{}
			dimension, step, layout := "datetimeHour", time.Hour, time.RFC3339
			if !strings.Contains(in.Query, dimension) {
				step, layout = 24*time.Hour, time.DateOnly
			}
			from, _ := time.Parse(time.RFC3339, in.Variables.From)
			to, _ := time.Parse(time.RFC3339, in.Variables.To)
			if to.Sub(from) > 31*24*time.Hour {
				return Raw("application/json", []byte(`{"data":null,"errors":[{"message":"cannot request a time range wider than 31 days"}]}`))
			}
			for i, at := 0, from.Truncate(step); ok && !at.After(to); i, at = i+1, at.Add(step) {
				// Busy by day and calm by night, and never twice the same.
				shape := 0.55 + 0.35*math.Sin(float64(at.Hour()-9)*math.Pi/12) + 0.1*float64(i*7%10)/10
				for _, g := range value(l, step.Hours(), shape, to.Sub(at).Hours()/24, i) {
					dimensions, _ := g["dimensions"].(object)
					if dimensions == nil {
						dimensions = object{}
					}
					// Asked for together, the classes are one group with the measure of the largest.
					if class, ok := dimensions["storageClass"]; ok && class != "Standard" && !strings.Contains(in.Query, "storageClass") {
						continue
					}
					dimensions["time"] = at.Format(layout)
					g["dimensions"] = dimensions
					groups = append(groups, g)
				}
			}
			return answer("groups", groups)
		}
	}
	s.HandleGraphQL("r2OperationsAdaptiveGroups", numbers(func(l r2Load, hours, shape, _ float64, _ int) []object {
		var out []object
		for _, a := range []struct {
			name string
			n    float64
		}{{"PutObject", l.written}, {"ListObjects", l.listed}, {"GetObject", l.read}, {"HeadObject", l.checked}, {"DeleteObject", l.deleted}} {
			if n := int(math.Round(a.n * hours * shape)); n > 0 {
				out = append(out, object{"dimensions": object{"actionType": a.name}, "sum": object{"requests": n}})
			}
		}
		return out
	}))
	s.HandleGraphQL("r2BandwidthUsageAdaptiveGroups", numbers(func(l r2Load, hours, shape, _ float64, _ int) []object {
		if l.down+l.up == 0 {
			return nil
		}
		return []object{{"sum": object{"bytesDownload": int64(l.down * hours * shape), "bytesUpload": int64(l.up * hours * shape)}}}
	}))
	held := numbers(func(l r2Load, _, _, ago float64, i int) []object {
		if i%5 == 2 {
			// An hour can pass without a measure.
			return nil
		}
		// It has grown to what it is now.
		part := 1 - 0.006*max(ago, 0)
		class := func(name string, share float64) object {
			return object{"dimensions": object{"storageClass": name}, "max": object{"objectCount": int64(math.Ceil(float64(l.objects) * part * share)), "payloadSize": int64(float64(l.size) * part * share), "metadataSize": int64(float64(l.objects) * 180 * part * share)}}
		}
		if l.cold == 0 {
			return []object{class("Standard", 1)}
		}
		return []object{class("Standard", 1-l.cold), class("InfrequentAccess", l.cold)}
	})
	s.HandleGraphQL("r2StorageAdaptiveGroups", func(r *Request) Response {
		var q struct {
			Query     string
			Variables struct{ Bucket, From string }
		}
		r.Decode(&q)
		if q.Variables.From != "" {
			return held(r)
		}
		groups := []any{}
		if l, ok := loads[q.Variables.Bucket]; ok {
			measure := func(class string, objects, size int64) {
				groups = append(groups, object{"max": object{"objectCount": objects, "payloadSize": size, "metadataSize": objects * 180}, "dimensions": object{"datetime": demoTime, "storageClass": class}})
			}
			objects, size := int64(float64(l.objects)*l.cold), int64(float64(l.size)*l.cold)
			measure("Standard", l.objects-objects, l.size-size)
			// Asked for together, the classes are one group with the measure of the largest.
			if l.cold > 0 && strings.Contains(q.Query, "storageClass") {
				measure("InfrequentAccess", objects, size)
			}
		}
		return answer("r2StorageAdaptiveGroups", groups)
	})
}
