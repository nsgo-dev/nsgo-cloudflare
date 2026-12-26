package cftest

import (
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

// r2Table is a table of a bucket's catalog, in the namespace whose path is joined with dots.
type r2Table struct {
	namespace, name  string
	created, updated time.Time
}

// r2Tables are those of acme-lakehouse.
func r2Tables() []r2Table {
	day := func(n int) time.Time { return demoTime.AddDate(0, 0, -n) }
	return []r2Table{
		{"sales", "customers", day(47), day(3)},
		{"sales", "orders", day(47), demoTime.Add(-40 * time.Minute)},
		{"sales.emea", "returns", day(12), time.Time{}},
		{"web", "page_views", day(30), demoTime.Add(-3 * time.Minute)},
	}
}

// r2Catalogs answers Basin Catalog of the buckets.
func r2Catalogs(s *Server, find func(r *Request, name string) *r2Bucket) {
	// What Cloudflare says about a bucket without a catalog is not in the reference.
	none := Refuse(http.StatusNotFound, 40401, "Data catalog not found for this bucket.")
	handle := func(method, path string, h func(*Request, *r2Bucket) Response) {
		s.Handle(method+" /accounts/{account}/basin-catalog/{bucket}"+path, func(r *Request) Response {
			b := find(r, r.PathValue("bucket"))
			if b == nil {
				return Refuse(http.StatusNotFound, 10006, "The specified bucket does not exist.")
			}
			return h(r, b)
		})
	}
	about := func(r *Request, b *r2Bucket) map[string]any {
		return map[string]any{"id": "0193f6a2-1b7c-7d20-9a55-3f6d8f0b7e14", "bucket": b.name, "name": r.PathValue("account") + "_" + b.name, "catalog_uri": "https://catalog.cloudflarestorage.com/" + r.PathValue("account") + "/" + b.name}
	}
	handle("GET", "", func(r *Request, b *r2Bucket) Response {
		if !b.catalog && !b.cataloged {
			return none
		}
		got := about(r, b)
		got["status"], got["credential_status"], got["jurisdiction"] = "inactive", "absent", "default"
		if b.catalog {
			got["status"] = "active"
		}
		return Result(got)
	})
	handle("POST", "/enable", func(r *Request, b *r2Bucket) Response {
		b.catalog, b.cataloged = true, true
		return Result(about(r, b))
	})
	handle("POST", "/disable", func(_ *Request, b *r2Bucket) Response {
		if !b.catalog {
			return none
		}
		b.catalog = false
		return Result(nil)
	})

	// page is the part of list a request asks for, with the token of the next.
	page := func(r *Request, n int) (from, to int, next any) {
		size, _ := strconv.Atoi(r.URL.Query().Get("page_size"))
		if size < 1 {
			size = 100
		}
		from, _ = strconv.Atoi(r.URL.Query().Get("page_token"))
		if to = from + size; to >= n {
			return min(from, n), n, nil
		}
		return from, to, strconv.Itoa(to)
	}
	handle("GET", "/namespaces", func(r *Request, b *r2Bucket) Response {
		if !b.catalog {
			return none
		}
		parent := strings.ReplaceAll(r.URL.Query().Get("parent"), "\x1f", ".")
		var list [][]string
		for _, t := range b.tables {
			rest := t.namespace
			if parent != "" {
				var ok bool
				if rest, ok = strings.CutPrefix(rest, parent+"."); !ok {
					continue
				}
			}
			child, _, _ := strings.Cut(rest, ".")
			path := strings.Split(strings.TrimPrefix(parent+"."+child, "."), ".")
			if !slices.ContainsFunc(list, func(n []string) bool { return slices.Equal(n, path) }) {
				list = append(list, path)
			}
		}
		from, to, next := page(r, len(list))
		return Result(map[string]any{"namespaces": append([][]string{}, list[from:to]...), "details": nil, "next_page_token": next})
	})
	handle("GET", "/namespaces/{namespace}/tables", func(r *Request, b *r2Bucket) Response {
		if !b.catalog {
			return none
		}
		namespace := strings.ReplaceAll(r.PathValue("namespace"), "\x1f", ".")
		tables := slices.DeleteFunc(slices.Clone(b.tables), func(t r2Table) bool { return t.namespace != namespace })
		if !slices.ContainsFunc(b.tables, func(t r2Table) bool { return t.namespace == namespace || strings.HasPrefix(t.namespace, namespace+".") }) {
			return Refuse(http.StatusNotFound, 40402, "The namespace does not exist.")
		}
		from, to, next := page(r, len(tables))
		identifiers, details := []any{}, []any{}
		for _, t := range tables[from:to] {
			id := map[string]any{"name": t.name, "namespace": strings.Split(t.namespace, ".")}
			at := "s3://" + b.name + "/__r2_data_catalog/0193f6a2/" + t.name
			about := map[string]any{"identifier": id, "table_uuid": "0193f6a2-5d7e-7c11-a0f4-6b1f0c2d9e35", "created_at": t.created, "updated_at": nil, "location": at, "metadata_location": at + "/metadata/00001-9a7e.metadata.json"}
			if !t.updated.IsZero() {
				about["updated_at"] = t.updated
			}
			identifiers, details = append(identifiers, id), append(details, about)
		}
		return Result(map[string]any{"identifiers": identifiers, "details": details, "next_page_token": next})
	})
}
