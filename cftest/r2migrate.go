package cftest

import (
	"cmp"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

// r2Migration answers Sippy of the buckets and the jobs of Super Slurper. A secret of "wrong" opens no store. What Cloudflare says when it refuses one of these is not in its reference, but for the code of a bucket without Sippy.
func r2Migration(s *Server, find func(r *Request, name string) *r2Bucket) {
	type object = map[string]any
	text := func(v any, key string) string { o, _ := v.(object); t, _ := o[key].(string); return t }
	// filled says whether o has a value for each of keys.
	filled := func(o any, keys ...string) bool {
		return !slices.ContainsFunc(keys, func(k string) bool { return text(o, k) == "" })
	}

	sippy := func(method string, h func(*Request, *r2Bucket) Response) {
		s.Handle(method+" /accounts/{account}/r2/buckets/{bucket}/sippy", func(r *Request) Response {
			b := find(r, r.PathValue("bucket"))
			if b == nil {
				return Refuse(http.StatusNotFound, 10006, "The specified bucket does not exist.")
			}
			return h(r, b)
		})
	}
	sippy("GET", func(_ *Request, b *r2Bucket) Response {
		if b.sippy == nil {
			return Refuse(http.StatusNotFound, 10007, "The specified key does not exist.")
		}
		return Result(b.sippy)
	})
	sippy("PUT", func(r *Request, b *r2Bucket) Response {
		var in struct{ Source, Destination object }
		r.Decode(&in)
		needs := map[string][]string{"aws": {"bucket", "region", "accessKeyId", "secretAccessKey"}, "gcs": {"bucket", "clientEmail", "privateKey"}, "s3": {"bucketUrl", "accessKeyId", "secretAccessKey"}, "azure": {"container", "accountName", "accountKey"}}[text(in.Source, "provider")]
		if needs == nil || !filled(in.Source, needs...) || text(in.Destination, "provider") != "r2" || !filled(in.Destination, "accessKeyId", "secretAccessKey") {
			return Refuse(http.StatusBadRequest, 10040, "The Sippy configuration is not valid.")
		}
		if text(in.Source, "secretAccessKey") == "wrong" {
			return Refuse(http.StatusBadRequest, 10043, "Cannot access the source bucket with the provided credentials.")
		}
		source := object{}
		for _, k := range []string{"provider", "bucket", "region", "bucketUrl", "container"} {
			if v := in.Source[k]; v != nil {
				source[k] = v
			}
		}
		b.sippy = object{"enabled": true, "source": source, "destination": object{"provider": "r2", "account": r.PathValue("account"), "bucket": b.name, "accessKeyId": in.Destination["accessKeyId"]}}
		return Result(b.sippy)
	})
	sippy("DELETE", func(_ *Request, b *r2Bucket) Response {
		b.sippy = nil
		return Result(object{"enabled": false})
	})

	type job struct {
		about                          object
		objects, copied, skips, failed int64
	}
	var jobs []*job
	add := func(ago time.Duration, status string, source object, target string, counts ...int64) {
		j := &job{about: object{"id": fmt.Sprintf("5f1c0a7e-3b52-4d86-9a40-%012d", len(jobs)+1), "createdAt": demoTime.Add(-ago).Format(time.RFC3339), "finishedAt": nil, "overwrite": false, "status": status, "source": source,
			"target": object{"vendor": "r2", "bucket": target, "jurisdiction": "default"}}, objects: counts[0], copied: counts[1], skips: counts[2], failed: counts[3]}
		if status == "aborted" || status == "completed" {
			j.about["finishedAt"] = demoTime.Add(-ago + 3*time.Hour).Format(time.RFC3339)
		}
		jobs = append(jobs, j)
	}
	add(25*time.Minute, "running", object{"vendor": "s3", "bucket": "acme-media-archive", "endpoint": nil, "keys": nil, "pathPrefix": "video/"}, "acme-assets", 48_210, 31_977, 212, 4)
	add(6*24*time.Hour, "completed", object{"vendor": "gcs", "bucket": "acme-exports", "keys": nil, "pathPrefix": nil}, "acme-lakehouse", 9_120, 9_120, 0, 0)
	add(40*24*time.Hour, "aborted", object{"vendor": "s3", "bucket": "old-backups", "endpoint": "https://s3.eu-central-003.backblazeb2.com", "keys": nil, "pathPrefix": nil}, "acme-backups", 120_000, 8_411, 0, 37)

	const all = "/accounts/{account}/slurper/"
	// store refuses a store that is not told whole.
	store := func(o object, vendors ...string) *Response {
		vendor, secret := text(o, "vendor"), o["secret"]
		whole := filled(secret, "accessKeyId", "secretAccessKey")
		if vendor == "gcs" {
			whole = filled(secret, "clientEmail", "privateKey")
		}
		if !slices.Contains(vendors, vendor) || !filled(o, "bucket") || !whole || o["endpoint"] != nil && !strings.HasPrefix(text(o, "endpoint"), "https://") {
			no := Refuse(http.StatusBadRequest, 1001, "Invalid request body")
			return &no
		}
		return nil
	}
	works := func(r *Request, o object) bool {
		if text(o["secret"], "secretAccessKey") == "wrong" {
			return false
		}
		if text(o, "vendor") != "r2" {
			return true
		}
		r.Header.Set("cf-r2-jurisdiction", cmp.Or(text(o, "jurisdiction"), "default"))
		return find(r, text(o, "bucket")) != nil
	}
	for side, vendors := range map[string][]string{"source": {"s3", "gcs", "r2"}, "target": {"r2"}} {
		s.Handle("PUT "+all+side+"/connectivity-precheck", func(r *Request) Response {
			var in object
			r.Decode(&in)
			if no := store(in, vendors...); no != nil {
				return *no
			}
			if !works(r, in) {
				return Result(object{"connectivityStatus": "error"})
			}
			return Result(object{"connectivityStatus": "success"})
		})
	}
	s.Handle("GET "+all+"jobs", func(r *Request) Response {
		q := r.URL.Query()
		from, _ := strconv.Atoi(q.Get("offset"))
		limit, _ := strconv.Atoi(q.Get("limit"))
		list := []object{}
		for _, j := range jobs[min(from, len(jobs)):min(from+cmp.Or(limit, 20), len(jobs))] {
			list = append(list, j.about)
		}
		return Result(list)
	})
	s.Handle("POST "+all+"jobs", func(r *Request) Response {
		var in struct {
			Overwrite      *bool
			Source, Target object
		}
		r.Decode(&in)
		if no := store(in.Source, "s3", "gcs", "r2"); no != nil {
			return *no
		}
		if no := store(in.Target, "r2"); no != nil {
			return *no
		}
		delete(in.Source, "secret")
		delete(in.Source, "region")
		id := s.ID()
		jobs = append([]*job{{about: object{"id": id, "createdAt": time.Now().UTC().Format(time.RFC3339), "finishedAt": nil, "overwrite": in.Overwrite == nil || *in.Overwrite, "status": "running", "source": in.Source,
			"target": object{"vendor": "r2", "bucket": in.Target["bucket"], "jurisdiction": in.Target["jurisdiction"]}}}}, jobs...)
		return Result(object{"id": id})
	})
	one := func(method, path string, h func(*job) Response) {
		s.Handle(method+" "+all+"jobs/{job}"+path, func(r *Request) Response {
			for _, j := range jobs {
				if j.about["id"] == r.PathValue("job") {
					return h(j)
				}
			}
			return Refuse(http.StatusNotFound, 1002, "Job not found")
		})
	}
	one("GET", "", func(j *job) Response { return Result(j.about) })
	one("GET", "/progress", func(j *job) Response {
		return Result(object{"id": j.about["id"], "createdAt": j.about["createdAt"], "status": j.about["status"], "objects": j.objects, "transferredObjects": j.copied, "skippedObjects": j.skips, "failedObjects": j.failed})
	})
	for path, change := range map[string]struct {
		from []string
		to   string
	}{"/pause": {[]string{"running"}, "paused"}, "/resume": {[]string{"paused"}, "running"}, "/abort": {[]string{"running", "paused"}, "aborted"}} {
		one("PUT", path, func(j *job) Response {
			if !slices.Contains(change.from, text(j.about, "status")) {
				return Refuse(http.StatusConflict, 1003, "The job cannot change from its current status")
			}
			j.about["status"] = change.to
			if change.to == "aborted" {
				j.about["finishedAt"] = time.Now().UTC().Format(time.RFC3339)
			}
			return Result("")
		})
	}
}
