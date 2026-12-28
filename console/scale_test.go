package console_test

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/console"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// grow makes n items of what s answers at path, with id and name of their own; the last is called scale-<n-1>.
func grow(t *testing.T, s *cftest.Server, path string, n int, id, name string) []map[string]any {
	t.Helper()
	var few []map[string]any
	if err := s.Session().JSON(t.Context(), http.MethodGet, path, nil, nil, &few); err != nil || len(few) == 0 {
		t.Fatalf("%s: the demo has %d, %v", path, len(few), err)
	}
	all := make([]map[string]any, n)
	for i := range all {
		all[i] = maps.Clone(few[i%len(few)])
		all[i][id] = fmt.Sprintf("%032d", i)
		all[i][name] = fmt.Sprintf("scale-%05d", i)
	}
	return all
}

// TestLargeAccount opens each service's list in an account that has far more than the demo: every item is there, only the rows in view are built, and no request is made for each row.
func TestLargeAccount(t *testing.T) {
	headless(t)
	const account = "/accounts/{account}/"
	// page is how many items a request brings, 0 for an endpoint that has no pages.
	for service, c := range map[string]struct {
		path, id, name, row string
		n, page             int
	}{
		"zones":          {"/zones", "id", "name", "zone", 3000, 50},
		"registrar":      {account + "registrar/registrations", "domain_name", "domain_name", "domain", 1000, 50},
		"webanalytics":   {account + "rum/site_info/list", "site_tag", "host", "site", 1000, 100},
		"workers":        {account + "workers/scripts", "id", "id", "script", 1000, 0},
		"durableobjects": {account + "workers/durable_objects/namespaces", "id", "name", "namespace", 2000, 1000},
		"workflows":      {account + "workflows", "id", "name", "workflow", 500, 100},
		"containers":     {account + "containers/applications", "id", "name", "app", 500, 0},
		"pages":          {account + "pages/projects", "id", "name", "project", 300, 10},
		"queues":         {account + "queues", "queue_id", "queue_name", "queue", 1000, 100},
		"k2":             {account + "k2/streams", "id", "name", "stream", 500, 100},
		"flagship":       {account + "flagship/apps", "id", "name", "app", 500, 0},
		"r2":             {account + "r2/buckets", "id", "name", "bucket", 1000, 1000},
		"d1":             {account + "d1/database", "uuid", "name", "database", 2000, 100},
		"kv":             {account + "storage/kv/namespaces", "id", "title", "namespace", 1000, 100},
		"hyperdrive":     {account + "hyperdrive/configs", "id", "name", "config", 500, 100},
		"vectorize":      {account + "vectorize/v2/indexes", "name", "name", "index", 500, 0},
		"pipelines":      {account + "pipelines/v1/pipelines", "id", "name", "pipeline", 500, 100},
		"aisearch":       {account + "ai-search/namespaces/default/instances", "id", "id", "instance", 1000, 100},
		"access":         {account + "access/apps", "id", "name", "app", 1000, 100},
		"gateway":        {account + "gateway/rules", "id", "name", "policy", 500, 0},
		"tunnels":        {account + "cfd_tunnel", "id", "name", "tunnel", 500, 100},
		"vpc":            {account + "connectivity/directory/services", "service_id", "name", "service", 1000, 100},
		"turnstile":      {account + "challenges/widgets", "sitekey", "name", "widget", 1000, 100},
		"members":        {account + "members", "id", "email", "member", 500, 50},
		"lists":          {account + "rules/lists", "id", "name", "list", 1000, 0},
		"securitycenter": {account + "security-center/insights", "id", "subject", "insight", 3000, 1000},
		"tokens":         {"/user/tokens", "id", "name", "token", 500, 50},
		"notifications":  {account + "alerting/v3/policies", "id", "name", "policy", 1000, 0},
	} {
		t.Run(service, func(t *testing.T) {
			s := cftest.Demo()
			var all []map[string]any
			if service == "r2" {
				all = make([]map[string]any, c.n)
				for i := range all {
					all[i] = map[string]any{"name": fmt.Sprintf("scale-%05d", i), "creation_date": "2026-01-02T03:04:05Z"}
				}
			} else if service == "securitycenter" {
				all = make([]map[string]any, c.n)
				for i := range all {
					all[i] = map[string]any{"id": fmt.Sprintf("%032d", i), "issue_class": "a_record_dangling", "severity": "Low", "subject": fmt.Sprintf("scale-%05d", i)}
				}
			} else {
				all = grow(t, s, strings.Replace(c.path[1:], "{account}", cftest.AccountID, 1), c.n, c.id, c.name)
			}
			s.Handle("GET "+c.path, func(r *cftest.Request) cftest.Response {
				switch {
				case service == "r2" && r.Header.Get("cf-r2-jurisdiction") != "" && r.Header.Get("cf-r2-jurisdiction") != "default":
					return cftest.Result(map[string]any{"buckets": []any{}})
				case service == "r2":
					var body struct {
						Result []json.RawMessage `json:"result"`
					}
					_ = json.Unmarshal(cftest.Page(r, all).Body, &body)
					return cftest.Result(map[string]any{"buckets": body.Result})
				case service == "securitycenter":
					var body struct {
						Result []json.RawMessage `json:"result"`
					}
					_ = json.Unmarshal(cftest.Page(r, all).Body, &body)
					return cftest.Result(map[string]any{"count": len(all), "issues": body.Result})
				case c.page == 0:
					return cftest.Result(all)
				}
				return cftest.Page(r, all)
			})
			services := console.Services()
			view := services[slices.IndexFunc(services, func(v console.Service) bool { return v.ID == service })].View
			before := len(s.Requests())

			began := time.Now()
			ses := s.Session()
			app := start(t, 1000, console.View{Session: ses, Services: []console.Service{{ID: service, Section: words("S"), Title: words("T"), Icon: services[0].Icon,
				View: func(*session.Session, session.Account) core.Node {
					return view(ses, session.Account{ID: cftest.AccountID, Name: "Acme Labs"})
				}}}})
			rows := "id:" + c.row + " >> role:button"
			app.WaitUntil(30*time.Second, func() bool { return len(app.Query(rows)) > 0 })
			opened := time.Since(began)
			app.Advance(time.Second)
			asked, limit := len(s.Requests())-before, 40
			if c.page > 0 {
				limit += c.n / c.page
			}
			if asked > limit {
				t.Errorf("%s: %d requests for %d rows", service, asked, c.n)
			}
			// A row can hold a button of its own.
			if built := len(app.QueryMounted(rows)); built > 200 {
				t.Errorf("%s: %d rows are built", service, built)
			}

			began = time.Now()
			app.Scroll("id:"+c.row, 2000)
			scrolled := time.Since(began)
			last := fmt.Sprintf("scale-%05d", c.n-1)
			began = time.Now()
			app.Type("id:search", "9")
			typed := time.Since(began)
			app.Clear("id:search")
			app.Type("id:search", last)
			app.WaitFor("id:"+c.row+" >> text:"+last, wait)
			t.Logf("%s: %d rows opened in %v with %d requests, scrolled in %v, a key took %v", service, c.n, opened, asked, scrolled, typed)
		})
	}
}
