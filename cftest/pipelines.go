package cftest

import (
	"cmp"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

func init() { services = append(services, pipelinesData) }

var (
	pipelineName  = regexp.MustCompile(`^[A-Za-z0-9_]{1,128}$`)
	pipelineReads = regexp.MustCompile(`(?i)\bFROM\s+(\w+)`)
	pipelineInto  = regexp.MustCompile(`(?i)\bINSERT\s+INTO\s+(\w+)`)
)

// pipelinesData answers Basin Pipelines: the pipelines, their streams and their sinks. What Cloudflare says when it refuses one is not in its reference.
func pipelinesData(s *Server) {
	type object = map[string]any
	lists := map[string][]object{}
	// IDs of its own leave those of the other services as they are.
	last := 0
	add := func(kind, name string, days int, o object) object {
		last++
		o["id"], o["name"], o["created_at"], o["modified_at"] = "5e0b7c1d9a3f4e62b8d1c07fa94e6"+strconv.Itoa(100+last), name, demoTime.AddDate(0, 0, -days), demoTime.AddDate(0, 0, -days)
		lists[kind] = append(lists[kind], o)
		return o
	}
	stream := func(o object) object {
		o["version"], o["endpoint"] = 1, "https://"+o["id"].(string)+".ingest.cloudflare.com"
		return o
	}
	stream(add("streams", "clickstream", 44, object{"format": object{"type": "json"}, "http": object{"enabled": true, "authentication": true, "cors": object{"origins": []string{"https://example.com", "https://shop.example.com"}}}, "worker_binding": object{"enabled": true},
		"schema": object{"fields": []object{{"name": "user_id", "type": "string", "required": true}, {"name": "event_type", "type": "string", "required": true}, {"name": "at", "type": "timestamp", "unit": "millisecond", "required": true}, {"name": "amount", "type": "float64", "required": false}, {"name": "tags", "type": "list", "required": false, "items": object{"type": "string"}}}}}))
	stream(add("streams", "app_logs", 90, object{"format": object{"type": "json", "unstructured": true}, "http": object{"enabled": false, "authentication": false}, "worker_binding": object{"enabled": true}, "schema": nil}))
	add("sinks", "clicks_table", 44, object{"type": "basin_catalog", "format": object{"type": "parquet", "compression": "zstd"}, "config": object{"account_id": AccountID, "bucket": "acme-lakehouse", "namespace": "web", "table_name": "page_views", "rolling_policy": object{"interval_seconds": 300}}})
	add("sinks", "logs_archive", 90, object{"type": "r2", "format": object{"type": "json", "compression": "gzip"}, "config": object{"account_id": AccountID, "bucket": "acme-backups", "jurisdiction": "default", "path": "logs", "partitioning": object{"time_pattern": "year=%Y/month=%m/day=%d"}, "rolling_policy": object{"interval_seconds": 600, "file_size_bytes": 104857600}}})
	add("pipelines", "clicks_to_lakehouse", 44, object{"status": "running", "outdated": false, "sql": "INSERT INTO clicks_table\nSELECT user_id, event_type, at\nFROM clickstream\nWHERE event_type = 'page_view'"})
	add("pipelines", "logs_to_archive", 90, object{"status": "failed", "failure_reason": "Sink logs_archive refused the write: the access key has expired.", "outdated": true, "sql": "INSERT INTO logs_archive SELECT * FROM app_logs"})

	named := func(kind, name string) object {
		if i := slices.IndexFunc(lists[kind], func(o object) bool { return o["name"] == name }); i >= 0 {
			return lists[kind][i]
		}
		return nil
	}
	// tables are the streams and sinks that sql names, or what is wrong with it.
	tables := func(sql string) ([]object, *Response) {
		refuse := func(why string) ([]object, *Response) {
			r := Refuse(http.StatusBadRequest, 1000, why)
			return nil, &r
		}
		var list []object
		into, reads := pipelineInto.FindAllStringSubmatch(sql, -1), pipelineReads.FindAllStringSubmatch(sql, -1)
		if len(into) == 0 || len(reads) == 0 {
			return refuse("Invalid SQL: expected INSERT INTO <sink> SELECT … FROM <stream>")
		}
		for _, part := range []struct {
			kind, table string
			found       [][]string
		}{{"streams", "stream", reads}, {"sinks", "sink", into}} {
			for _, m := range part.found {
				o := named(part.kind, m[1])
				if o == nil {
					return refuse("Invalid SQL: table '" + m[1] + "' not found")
				}
				if !slices.ContainsFunc(list, func(t object) bool { return t["id"] == o["id"] }) {
					list = append(list, object{"id": o["id"], "name": o["name"], "type": part.table, "version": 1, "latest": 1})
				}
			}
		}
		return list, nil
	}

	const base = "/accounts/{account}/pipelines/v1/"
	for _, kind := range []string{"pipelines", "streams", "sinks"} {
		on := func(method, path string, do func(r *Request, at int) Response) {
			s.Handle(method+" "+base+kind+"/{id}"+path, func(r *Request) Response {
				at := slices.IndexFunc(lists[kind], func(o object) bool { return o["id"] == r.PathValue("id") })
				if at < 0 || r.PathValue("account") != AccountID {
					return Refuse(http.StatusNotFound, 1002, strings.TrimSuffix(kind, "s")+" not found")
				}
				return do(r, at)
			})
		}
		s.Handle("GET "+base+kind, func(r *Request) Response {
			list := []object{}
			if r.PathValue("account") == AccountID {
				for _, o := range lists[kind] {
					o = maps.Clone(o)
					// The list tells less of a pipeline than the pipeline itself.
					delete(o, "failure_reason")
					delete(o, "outdated")
					list = append(list, o)
				}
			}
			return Page(r, list)
		})
		on("GET", "", func(_ *Request, at int) Response {
			o := object{}
			for k, v := range lists[kind][at] {
				o[k] = v
			}
			if kind == "pipelines" {
				o["tables"], _ = tables(o["sql"].(string))
			}
			return Result(o)
		})
		on("DELETE", "", func(_ *Request, at int) Response {
			gone := lists[kind][at]
			lists[kind] = slices.Delete(lists[kind], at, at+1)
			if kind == "streams" {
				lists["pipelines"] = slices.DeleteFunc(lists["pipelines"], func(p object) bool {
					return slices.ContainsFunc(pipelineReads.FindAllStringSubmatch(p["sql"].(string), -1), func(m []string) bool { return m[1] == gone["name"] })
				})
			}
			return Result(nil)
		})
		s.Handle("POST "+base+kind, func(r *Request) Response {
			var o object
			r.Decode(&o)
			name, _ := o["name"].(string)
			switch {
			case !pipelineName.MatchString(name):
				return Refuse(http.StatusBadRequest, 1001, "The name must contain only letters, numbers, and underscores")
			case named(kind, name) != nil:
				return Refuse(http.StatusConflict, 1003, "A "+strings.TrimSuffix(kind, "s")+" with this name already exists")
			case len(lists[kind]) >= 20:
				return Refuse(http.StatusBadRequest, 1004, "The account has reached its limit of 20 "+kind)
			}
			switch kind {
			case "pipelines":
				sql, _ := o["sql"].(string)
				if _, refused := tables(sql); refused != nil {
					return *refused
				}
				o["status"], o["outdated"] = "running", false
			case "sinks":
				config, _ := o["config"].(object)
				bucket, _ := config["bucket"].(string)
				if bucket == "" || bucket == "missing" {
					return Refuse(http.StatusBadRequest, 1005, "The bucket does not exist or the credentials cannot write to it")
				}
				// No answer has what the sink writes with.
				delete(config, "credentials")
				delete(config, "token")
				if config["rolling_policy"] == nil {
					config["rolling_policy"] = object{"interval_seconds": 300}
				}
				format, _ := o["format"].(object)
				if format["type"] == "parquet" {
					format["compression"] = cmp.Or(format["compression"], any("zstd"))
				}
			}
			add(kind, name, 0, o)
			if kind == "streams" {
				stream(o)
			}
			return Result(o)
		})
		if kind == "pipelines" {
			on("POST", "/update_tables", func(_ *Request, at int) Response {
				p := lists[kind][at]
				p["status"], p["outdated"] = "running", false
				delete(p, "failure_reason")
				return Result(p)
			})
		}
	}
}
