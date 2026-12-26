package cftest

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"mime"
	"mime/multipart"
	"net"
	"net/http"
	"net/textproto"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

func init() { services = append(services, workersData) }

// workersDemo is a script of the demo and all that hangs on it.
type workersDemo struct {
	fields      map[string]any
	compat      string
	flags       []string
	placement   map[string]any
	limits      map[string]any
	bindings    []map[string]any
	exports     map[string]any // what the newest version says of its exports
	modules     []workersModule
	uploaded    map[string][]workersModule // those of versions uploaded and not yet deployed, by their IDs
	versions    []map[string]any           // the newest first
	deployments []map[string]any           // the newest first
	crons       []string
	ran         []string // the triggers that were there all along
	dev         map[string]any
	routes      []map[string]any
	// secretAt is the number of the version that last changed a secret; an older one is not deployed without force.
	secretAt int
	// observability is what is recorded of its runs, nil when it was never set.
	observability map[string]any
	// tails are the Tail Workers that get the events of its runs.
	tails []any
	// stored returns its stored log lines, the newest first; nil when it has none.
	stored func() []map[string]any
	// load is the requests of its busiest hour, and one in every faulty of them fails.
	load   float64
	faulty int
}

type workersModule struct {
	name, contentType string
	content           []byte
}

const workersMain = `import { authenticate } from "./lib/auth.js";
import { json, notFound } from "./lib/http.js";

export default {
  async fetch(request, env, ctx) {
    const url = new URL(request.url);
    const user = await authenticate(request, env.AUTH);
    if (!user) return json({ error: "sign in first" }, 401);

    switch (url.pathname) {
      case "/v1/orders": {
        const { results } = await env.DB.prepare("SELECT id, total, created_at FROM orders WHERE customer = ? ORDER BY created_at DESC LIMIT 50")
          .bind(user.customer)
          .all();
        console.log("orders", { customer: user.customer, count: results.length });
        return json(results);
      }
      case "/v1/profile":
        return json(await env.PROFILES.get(user.id, "json"));
    }
    return notFound(url.pathname);
  },

  async scheduled(event, env, ctx) {
    ctx.waitUntil(env.JOBS.send({ kind: "digest", at: event.scheduledTime }));
  },
};
`

const workersAuth = `/** Returns the signed-in user, or null for a missing or expired session. */
export async function authenticate(request, auth) {
  const token = request.headers.get("Authorization")?.replace("Bearer ", "");
  if (!token) return null;
  const answer = await auth.fetch("https://auth/verify", { headers: { "X-Session": token } });
  return answer.ok ? answer.json() : null;
}
`

const workersHTTP = `export const json = (body, status = 200) =>
  new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });

export const notFound = (path) => json({ error: "nothing at " + path }, 404);
`

// workersData answers the scripts of the first account: acme-api has something of everything.
func workersData(s *Server) {
	const author, subdomain = "ada@example.com", "acme-labs"
	module := func(name, content string) workersModule {
		return workersModule{name, "application/javascript+module", []byte(content)}
	}
	addVersion := func(d *workersDemo, at time.Time, source, trigger, message string) map[string]any {
		number := 1
		if len(d.versions) > 0 {
			number = d.versions[0]["number"].(int) + 1
		}
		notes := map[string]any{"workers/triggered_by": trigger}
		if message != "" {
			notes["workers/message"] = message
		}
		bound := []map[string]any{}
		for _, b := range d.bindings {
			bound = append(bound, b)
		}
		// A Worker with a Durable Object of its own has no URLs for its versions.
		implements := slices.ContainsFunc(bound, func(b map[string]any) bool { return b["type"] == "durable_object_namespace" && b["script_name"] == nil })
		v := map[string]any{"id": s.uuid(), "number": number, "annotations": notes,
			"metadata": map[string]any{"author_email": author, "author_id": "5f1c2d3e", "created_on": at, "modified_on": at, "source": source, "hasPreview": !implements},
			"resources": map[string]any{"bindings": bound, "script": map[string]any{"etag": s.ID(), "handlers": d.fields["handlers"], "last_deployed_from": source},
				"script_runtime": map[string]any{"compatibility_date": d.compat, "compatibility_flags": d.flags, "usage_model": "standard", "limits": d.limits}}}
		if d.exports != nil {
			v["resources"].(map[string]any)["script_runtime"].(map[string]any)["exports"] = d.exports
		}
		d.versions = append([]map[string]any{v}, d.versions...)
		return v
	}
	deploy := func(d *workersDemo, at time.Time, source, message string, shares ...map[string]any) map[string]any {
		notes := map[string]any{"workers/triggered_by": "deployment"}
		if message != "" {
			notes["workers/message"] = message
		}
		one := map[string]any{"id": s.uuid(), "author_email": author, "created_on": at, "source": source, "strategy": "percentage", "annotations": notes, "versions": shares}
		d.deployments = append([]map[string]any{one}, d.deployments...)
		d.fields["modified_on"] = at
		return one
	}
	share := func(v map[string]any, percentage float64) map[string]any {
		return map[string]any{"version_id": v["id"], "percentage": percentage}
	}
	changeSecret := func(d *workersDemo) {
		v := addVersion(d, time.Now().UTC(), "api", "secret", "")
		d.secretAt = v["number"].(int)
		deploy(d, time.Now().UTC(), "api", "", share(v, 100))
	}
	script := func(name string, age time.Duration, load float64, handlers []string, bindings []map[string]any, modules ...workersModule) *workersDemo {
		at := demoTime.Add(-age)
		d := &workersDemo{compat: "2026-11-02", flags: []string{"nodejs_compat"}, placement: map[string]any{"mode": "smart"}, bindings: bindings, modules: modules, load: load, faulty: 400, crons: []string{}, routes: []map[string]any{}, dev: map[string]any{"enabled": true, "previews_enabled": false},
			fields: map[string]any{"id": name, "tag": workersTag(name), "etag": s.ID(), "handlers": handlers, "usage_model": "standard", "created_on": at.AddDate(0, -7, 0), "modified_on": at,
				"compatibility_date": "2026-11-02", "last_deployed_from": "wrangler", "logpush": false, "has_modules": true, "has_assets": false}}
		if len(modules) == 0 {
			d.modules = []workersModule{module("index.js", "export default {\n  async fetch(request, env) {\n    return new Response(\"Hello from "+name+"\");\n  },\n};\n")}
		}
		deploy(d, at, "wrangler", "", share(addVersion(d, at, "wrangler", "upload", ""), 100))
		workersObserved(d)
		return d
	}

	api := script("acme-api", 0, 2800, []string{"fetch", "scheduled"}, []map[string]any{
		{"type": "service", "name": "AUTH", "service": "auth", "environment": "production"},
		{"type": "d1", "name": "DB", "id": "7f3c1a52-0f0b-4a8e-9c57-2c5b7a9d1e42", "database_id": "7f3c1a52-0f0b-4a8e-9c57-2c5b7a9d1e42"},
		{"type": "kv_namespace", "name": "PROFILES", "namespace_id": "0f2ac74b498b48028cb68387c421e279"},
		{"type": "r2_bucket", "name": "UPLOADS", "bucket_name": "customer-uploads"},
		{"type": "queue", "name": "JOBS", "queue_name": "acme-jobs"},
		{"type": "durable_object_namespace", "name": "ROOMS", "class_name": "ChatRoom", "namespace_id": "8c1f0a77f1b14d6f9a5ad2b1c7e60d11"},
		{"type": "analytics_engine", "name": "EVENTS", "dataset": "api_events"},
		{"type": "ai", "name": "AI"},
		{"type": "plain_text", "name": "REGION", "text": "eu"},
		{"type": "json", "name": "LIMITS", "json": map[string]any{"perMinute": 120, "burst": 20}},
		{"type": "secret_text", "name": "SESSION_KEY"},
		{"type": "secret_text", "name": "STRIPE_SECRET"},
	}, module("index.js", workersMain), module("lib/auth.js", workersAuth), module("lib/http.js", workersHTTP),
		workersModule{"resize.wasm", "application/wasm", []byte("\x00asm\x01\x00\x00\x00demo")})
	api.versions, api.deployments = nil, nil
	api.limits = map[string]any{"cpu_ms": 200, "subrequests": 500}
	messages := []string{"Add /v1/orders", "Fix pagination of orders", "", "Read profiles from KV", "Send the digest through the queue", "", "Limit bursts per customer", "Upgrade the runtime", "", "Return 404 as JSON"}
	const builds = 31
	for i := range builds {
		at := demoTime.Add(-time.Duration(builds-1-i) * 31 * time.Hour)
		if i == 20 {
			v := addVersion(api, at, "dash", "secret", "")
			api.secretAt = v["number"].(int)
			deploy(api, at, "dash", "", share(v, 100))
			continue
		}
		v := addVersion(api, at, "wrangler", "upload", messages[i%len(messages)])
		switch i {
		case builds - 1:
			// The newest is being tried with a tenth of the traffic.
			deploy(api, at, "wrangler", "Try orders by cursor", share(api.versions[1], 90), share(v, 10))
		default:
			deploy(api, at, "wrangler", messages[i%len(messages)], share(v, 100))
		}
	}
	api.crons = []string{"*/30 * * * *", "0 6 * * MON"}
	api.ran = api.crons
	api.routes = []map[string]any{{"id": s.ID(), "pattern": "example.com/api/*", "script": "acme-api"}}

	scripts := []*workersDemo{
		api,
		script("auth", 26*time.Hour, 2600, []string{"fetch"}, []map[string]any{{"type": "secret_text", "name": "SIGNING_KEY"}}),
		script("docs-search", 4*24*time.Hour, 260, []string{"fetch"}, []map[string]any{{"type": "vectorize", "name": "INDEX", "index_name": "docs"}, {"type": "ai", "name": "AI"}}),
		script("image-resizer", 12*24*time.Hour, 600, []string{"fetch"}, []map[string]any{{"type": "images", "name": "IMAGES"}}),
		script("order-queue", 40*24*time.Hour, 120, []string{"queue"}, []map[string]any{}),
		script("webhooks", 95*24*time.Hour, 45, []string{"fetch", "email"}, []map[string]any{}),
	}
	// It takes the events of docs-search.
	scripts[4].fields["handlers"] = []string{"queue", "tail"}
	scripts[2].tails = []any{map[string]any{"service": "order-queue"}}
	scripts[5].faulty = 9
	scripts[3].dev["previews_enabled"] = true
	// They are many, and few tests ask for them.
	api.stored = sync.OnceValue(func() []map[string]any {
		return workersStored(s, "acme-api", "api.example.com", api.versions[1]["id"].(string), workersRuns)
	})
	auth := scripts[1]
	// Its answers are about who asks, so the cache stays out of them.
	auth.exports = map[string]any{"default": map[string]any{"type": "worker", "cache": map[string]any{"enabled": false}}}
	auth.versions[0]["resources"].(map[string]any)["script_runtime"].(map[string]any)["exports"] = auth.exports
	auth.stored = sync.OnceValue(func() []map[string]any {
		return workersStored(s, "auth", "auth."+subdomain+".workers.dev", auth.versions[0]["id"].(string), []func(string) map[string]any{workersRequest("GET", "/verify", 200, "JP", 1, nil), workersRequest("GET", "/verify", 401, "US", 1, []map[string]any{{"level": "warn", "message": []any{"session expired"}}})})
	})
	domains := []map[string]any{{"id": s.ID(), "hostname": "api.example.com", "service": "acme-api", "zone_id": ZoneID, "zone_name": "example.com", "environment": "production", "enabled": true, "previews_enabled": false}}

	assets := &workersAssets{stored: map[string]bool{}, waiting: map[string]map[string]bool{}, done: map[string]bool{}}
	missing := Refuse(http.StatusNotFound, 10007, "This Worker does not exist on your account.")
	find := func(name string) *workersDemo {
		i := slices.IndexFunc(scripts, func(d *workersDemo) bool { return d.fields["id"] == name })
		if i < 0 {
			return nil
		}
		return scripts[i]
	}
	// on answers a path of a script of the first account; the other has none.
	on := func(pattern string, h func(r *Request, d *workersDemo) Response) {
		method, path, _ := strings.Cut(pattern, " ")
		s.Handle(method+" /accounts/{account}/workers/scripts/{script}"+path, func(r *Request) Response {
			if d := find(r.PathValue("script")); d != nil && r.PathValue("account") == AccountID {
				return h(r, d)
			}
			return missing
		})
	}

	s.Handle("GET /accounts/{account}/workers/scripts", func(r *Request) Response {
		all := []map[string]any{}
		if r.PathValue("account") == AccountID {
			for _, d := range scripts {
				one := map[string]any{"routes": d.routes}
				for k, v := range d.fields {
					one[k] = v
				}
				all = append(all, one)
			}
		}
		return Result(all)
	})
	s.Handle("PUT /accounts/{account}/workers/scripts/{script}", func(r *Request) Response {
		metadata, modules, err := workersUpload(r)
		if err != nil {
			return Refuse(http.StatusBadRequest, 10021, err.Error())
		}
		d := find(r.PathValue("script"))
		bound, err := workersBindings(metadata, d)
		if err != nil {
			return Refuse(http.StatusBadRequest, 10057, err.Error())
		}
		if a := metadata.Assets; a != nil {
			if !assets.done[a.JWT] {
				return Refuse(http.StatusBadRequest, 10021, "The assets' completion token is not valid.")
			}
			delete(assets.done, a.JWT)
		}
		if d == nil {
			d = script(r.PathValue("script"), 0, 0, []string{"fetch"}, []map[string]any{}, modules...)
			d.versions, d.deployments = nil, nil
			d.dev["enabled"] = false
			d.fields["created_on"] = time.Now().UTC()
			scripts = append(scripts, d)
		}
		d.modules, d.bindings, d.exports, d.flags = modules, bound, metadata.Exports, append([]string{}, metadata.CompatibilityFlags...)
		d.compat = cmp.Or(metadata.CompatibilityDate, d.compat)
		d.fields["compatibility_date"], d.fields["last_deployed_from"] = d.compat, "api"
		d.fields["has_assets"], d.fields["has_modules"] = metadata.Assets != nil || metadata.KeepAssets && d.fields["has_assets"] == true, len(modules) > 0
		deploy(d, time.Now().UTC(), "api", "", share(addVersion(d, time.Now().UTC(), "api", "upload", ""), 100))
		return Result(d.fields)
	})
	s.Handle("POST /accounts/{account}/workers/scripts/{script}/assets-upload-session", func(r *Request) Response {
		return assets.open(s, r)
	})
	s.Handle("POST /accounts/{account}/workers/assets/upload", func(r *Request) Response { return assets.store(s, r) })
	on("DELETE ", func(r *Request, d *workersDemo) Response {
		name := r.PathValue("script")
		for _, other := range scripts {
			if other != d && r.URL.Query().Get("force") != "true" && slices.ContainsFunc(other.bindings, func(b map[string]any) bool { return b["service"] == name }) {
				return Refuse(http.StatusBadRequest, 10064, "Cannot delete this Worker: "+other.fields["id"].(string)+" is bound to it.")
			}
		}
		scripts = slices.DeleteFunc(scripts, func(o *workersDemo) bool { return o == d })
		domains = slices.DeleteFunc(domains, func(m map[string]any) bool { return m["service"] == name })
		return Result(nil)
	})
	on("GET /settings", func(_ *Request, d *workersDemo) Response { return Result(d.settings()) })
	on("PATCH /settings", func(r *Request, d *workersDemo) Response {
		if refused := workersChange(r, d, func(name string) bool { return find(name) != nil }); refused != nil {
			return *refused
		}
		d.fields["last_deployed_from"] = "api"
		deploy(d, time.Now().UTC(), "api", "", share(addVersion(d, time.Now().UTC(), "api", "upload", ""), 100))
		return Result(d.settings())
	})
	workersSettings(on)
	workersDestinations(s)
	workersDispatch(s)
	workersPreviews(s, subdomain, func(name string) bool { return find(name) != nil })
	workersTelemetry(s, func() []*workersDemo { return scripts })
	on("GET /content/v2", func(_ *Request, d *workersDemo) Response {
		if len(d.modules) == 0 {
			return Raw("application/javascript", nil)
		}
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		for _, m := range d.modules {
			part, _ := form.CreatePart(textproto.MIMEHeader{"Content-Disposition": {multipart.FileContentDisposition(m.name, m.name)}, "Content-Type": {m.contentType}})
			_, _ = part.Write(m.content)
		}
		_ = form.Close()
		answer := Raw(form.FormDataContentType(), body.Bytes())
		answer.Header = http.Header{"Cf-Entrypoint": {d.modules[0].name}}
		return answer
	})

	on("GET /secrets", func(r *Request, d *workersDemo) Response {
		list := []map[string]any{}
		for _, b := range d.bindings {
			if t := b["type"]; t == "secret_text" || t == "secret_key" {
				list = append(list, map[string]any{"name": b["name"], "type": t})
			}
		}
		return Result(list)
	})
	stale := Refuse(http.StatusBadRequest, 10215, "Secret edit failed. You attempted to modify a secret, but the latest version of your Worker isn't currently deployed.")
	on("PUT /secrets", func(r *Request, d *workersDemo) Response {
		if !d.served() {
			return stale
		}
		var in struct{ Name, Text, Type string }
		r.Decode(&in)
		if in.Name == "" {
			return Refuse(http.StatusBadRequest, 10021, "A secret needs a name.")
		}
		i := slices.IndexFunc(d.bindings, func(b map[string]any) bool { return b["name"] == in.Name })
		if i >= 0 && d.bindings[i]["type"] != "secret_text" {
			return Refuse(http.StatusBadRequest, 10053, "Binding name '"+in.Name+"' already in use. Please use a different name and try again.")
		}
		one := map[string]any{"name": in.Name, "type": "secret_text"}
		if i < 0 {
			d.bindings = append(slices.Clone(d.bindings), one)
		}
		changeSecret(d)
		return Result(one)
	})
	on("PATCH /secrets-bulk", func(r *Request, d *workersDemo) Response {
		if !d.served() {
			return stale
		}
		var in struct {
			Secrets map[string]*struct{ Name, Text, Type string }
		}
		r.Decode(&in)
		if len(in.Secrets) > 100 {
			return Refuse(http.StatusBadRequest, 10021, "A request can change 100 secrets at most.")
		}
		bound := slices.Clone(d.bindings)
		for _, name := range slices.Sorted(maps.Keys(in.Secrets)) {
			i := slices.IndexFunc(bound, func(b map[string]any) bool { return b["name"] == name })
			if i >= 0 && bound[i]["type"] != "secret_text" {
				return Refuse(http.StatusBadRequest, 10053, "Binding name '"+name+"' already in use. Please use a different name and try again.")
			}
			switch secret := in.Secrets[name]; {
			case secret == nil:
				if i >= 0 {
					bound = slices.Delete(bound, i, i+1)
				}
			case len(secret.Text) > workersMaxText:
				return Refuse(http.StatusBadRequest, 10054, "Variable '"+name+"' exceeds the size limit of 5 KB.")
			case i < 0:
				bound = append(bound, map[string]any{"name": name, "type": "secret_text"})
			}
		}
		d.bindings = bound
		changeSecret(d)
		answer := map[string]any{}
		for _, b := range bound {
			if b["type"] == "secret_text" {
				answer[b["name"].(string)] = b
			}
		}
		return Result(answer)
	})
	on("DELETE /secrets/{secret}", func(r *Request, d *workersDemo) Response {
		if !d.served() {
			return stale
		}
		kept := slices.DeleteFunc(slices.Clone(d.bindings), func(b map[string]any) bool { return b["name"] == r.PathValue("secret") && b["type"] == "secret_text" })
		if len(kept) == len(d.bindings) {
			return Refuse(http.StatusNotFound, 10056, "Secret binding not found.")
		}
		d.bindings = kept
		changeSecret(d)
		return Result(nil)
	})

	on("GET /versions", func(r *Request, d *workersDemo) Response { return workersPage(r, "items", d.versions) })
	on("GET /versions/{version}", func(r *Request, d *workersDemo) Response {
		for _, v := range d.versions {
			if v["id"] == r.PathValue("version") {
				return Result(v)
			}
		}
		return Refuse(http.StatusNotFound, 10222, "The version could not be found.")
	})
	on("POST /versions", func(r *Request, d *workersDemo) Response {
		metadata, modules, err := workersUpload(r)
		if err != nil {
			return Refuse(http.StatusBadRequest, 10021, err.Error())
		}
		bound, err := workersBindings(metadata, d)
		if err != nil {
			return Refuse(http.StatusBadRequest, 10057, err.Error())
		}
		if metadata.KeepAssets && d.fields["has_assets"] != true {
			return Refuse(http.StatusBadRequest, 10021, "There are no static assets to keep.")
		}
		d.exports = metadata.Exports
		d.bindings, d.flags, d.compat = bound, append([]string{}, metadata.CompatibilityFlags...), cmp.Or(metadata.CompatibilityDate, d.compat)
		v := addVersion(d, time.Now().UTC(), "api", "upload", metadata.Annotations["workers/message"])
		if d.uploaded == nil {
			d.uploaded = map[string][]workersModule{}
		}
		d.uploaded[v["id"].(string)] = modules
		return Result(v)
	})
	on("GET /deployments", func(r *Request, d *workersDemo) Response { return workersPage(r, "deployments", d.deployments) })
	on("POST /deployments", func(r *Request, d *workersDemo) Response {
		var in struct {
			Versions []struct {
				ID         string  `json:"version_id"`
				Percentage float64 `json:"percentage"`
			}
			Annotations map[string]string
		}
		r.Decode(&in)
		shares, total := []map[string]any{}, 0.0
		for _, v := range in.Versions {
			i := slices.IndexFunc(d.versions, func(m map[string]any) bool { return m["id"] == v.ID })
			if i < 0 {
				return Refuse(http.StatusNotFound, 10222, "The version could not be found.")
			}
			if d.versions[i]["number"].(int) < d.secretAt && r.URL.Query().Get("force") != "true" {
				return Refuse(http.StatusBadRequest, 10220, "The secrets of this Worker have changed since version "+v.ID+" was created. Use force to deploy it with the secrets of now.")
			}
			shares, total = append(shares, share(d.versions[i], v.Percentage)), total+v.Percentage
		}
		if math.Abs(total-100) > 1e-6 {
			return Refuse(http.StatusBadRequest, 10021, "The percentages of a deployment must add up to 100.")
		}
		if modules := d.uploaded[in.Versions[0].ID]; modules != nil {
			d.modules = modules
		}
		return Result(deploy(d, time.Now().UTC(), "api", in.Annotations["workers/message"], shares...))
	})

	schedules := func(d *workersDemo) Response {
		list := []map[string]any{}
		for _, c := range d.crons {
			list = append(list, map[string]any{"cron": c, "created_on": demoTime, "modified_on": demoTime})
		}
		return Result(map[string]any{"schedules": list})
	}
	on("GET /schedules", func(_ *Request, d *workersDemo) Response { return schedules(d) })
	field := regexp.MustCompile(`^[0-9A-Za-z*/,#-]+$`)
	on("PUT /schedules", func(r *Request, d *workersDemo) Response {
		var in []struct{ Cron string }
		r.Decode(&in)
		crons := []string{}
		for _, c := range in {
			if fields := strings.Fields(c.Cron); len(fields) != 5 || slices.ContainsFunc(fields, func(f string) bool { return !field.MatchString(f) }) {
				return Refuse(http.StatusBadRequest, 10100, "invalid cron string: "+c.Cron)
			}
			crons = append(crons, c.Cron)
		}
		d.crons = crons
		return schedules(d)
	})
	on("GET /subdomain", func(_ *Request, d *workersDemo) Response { return Result(d.dev) })
	on("POST /subdomain", func(r *Request, d *workersDemo) Response {
		r.Decode(&d.dev)
		return Result(d.dev)
	})
	registered := subdomain
	taken := func(name string) bool { return name == "example" }
	s.Handle("GET /accounts/{account}/workers/subdomain", func(r *Request) Response {
		if r.PathValue("account") != AccountID || registered == "" {
			return Refuse(http.StatusNotFound, 10007, "This account has no workers.dev subdomain.")
		}
		return Result(map[string]any{"subdomain": registered})
	})
	s.Handle("PUT /accounts/{account}/workers/subdomain", func(r *Request) Response {
		var in struct{ Subdomain string }
		r.Decode(&in)
		switch {
		case registered != "":
			return Refuse(http.StatusBadRequest, 10036, "Account already has an associated subdomain.")
		case taken(in.Subdomain):
			return Refuse(http.StatusBadRequest, 10031, "This subdomain is unavailable.")
		}
		registered = in.Subdomain
		return Result(map[string]any{"subdomain": registered})
	})
	s.Handle("DELETE /accounts/{account}/workers/subdomain", func(r *Request) Response {
		if registered == "" {
			return Refuse(http.StatusNotFound, 10007, "This account has no workers.dev subdomain.")
		}
		registered = ""
		return Response{Status: http.StatusNoContent}
	})
	s.Handle("GET /accounts/{account}/workers/subdomains/{name}", func(r *Request) Response {
		if name := r.PathValue("name"); taken(name) || name == registered {
			return Refuse(http.StatusBadRequest, 10031, "This subdomain is unavailable.")
		}
		return Refuse(http.StatusNotFound, 10032, "This subdomain does not exist.")
	})
	s.Handle("GET /accounts/{account}/workers/domains", func(r *Request) Response {
		list := []map[string]any{}
		for _, m := range domains {
			if service := r.URL.Query().Get("service"); r.PathValue("account") == AccountID && (service == "" || m["service"] == service) {
				list = append(list, m)
			}
		}
		return Result(list)
	})
	s.Handle("PUT /accounts/{account}/workers/domains", func(r *Request) Response {
		m := map[string]any{"id": s.ID(), "environment": "production"}
		r.Decode(&m)
		// A hostname that is off is there for its previews.
		if m["enabled"] == false && m["previews_enabled"] != true {
			return Refuse(http.StatusBadRequest, 10021, "A domain needs enabled or previews_enabled.")
		}
		// The status, the code and the option are documented, the sentence is not.
		if i := slices.IndexFunc(domains, func(o map[string]any) bool { return o["hostname"] == m["hostname"] }); i >= 0 && domains[i]["service"] != m["service"] {
			return Refuse(http.StatusConflict, 100116, "Hostname '"+fmt.Sprint(m["hostname"])+"' leads to another Worker. Use the option 'override_existing_origin' to override.")
		} else if i >= 0 {
			domains[i]["enabled"], domains[i]["previews_enabled"] = m["enabled"], m["previews_enabled"]
			return Result(domains[i])
		}
		domains = append(domains, m)
		return Result(m)
	})
	s.Handle("DELETE /accounts/{account}/workers/domains/{domain}", func(r *Request) Response {
		domains = slices.DeleteFunc(domains, func(m map[string]any) bool { return m["id"] == r.PathValue("domain") })
		return Result(map[string]any{"id": r.PathValue("domain")})
	})
	s.Handle("POST /zones/{zone}/workers/routes", func(r *Request) Response {
		var in struct{ Pattern, Script string }
		r.Decode(&in)
		d := find(in.Script)
		if d == nil {
			return missing
		}
		for _, o := range scripts {
			if slices.ContainsFunc(o.routes, func(m map[string]any) bool { return m["pattern"] == in.Pattern }) {
				return Refuse(http.StatusConflict, 10020, "A route with the same pattern already exists.")
			}
		}
		one := map[string]any{"id": s.ID(), "pattern": in.Pattern, "script": in.Script}
		d.routes = append(d.routes, one)
		return Result(one)
	})
	s.Handle("DELETE /zones/{zone}/workers/routes/{route}", func(r *Request) Response {
		for _, d := range scripts {
			d.routes = slices.DeleteFunc(d.routes, func(m map[string]any) bool { return m["id"] == r.PathValue("route") })
		}
		return Result(map[string]any{"id": r.PathValue("route")})
	})

	s.HandleGraphQL("workersInvocationsAdaptive", func(r *Request) Response {
		var in struct {
			Query     string
			Variables struct{ Script, From, To string }
		}
		r.Decode(&in)
		d := find(in.Variables.Script)
		if d == nil {
			d = &workersDemo{}
		}
		hours, requests, failed := d.numbers(in.Variables.From, in.Variables.To)
		// group is runs that take a little longer the more of them there are.
		group := func(dimensions map[string]any, requests, failed int, slower float64) map[string]any {
			return map[string]any{"dimensions": dimensions, "sum": map[string]any{"requests": requests, "errors": failed, "subrequests": requests * 2},
				"quantiles": map[string]any{"cpuTimeP50": 2140 * slower, "cpuTimeP99": 18730 * slower, "wallTimeP50": 23600 * slower, "wallTimeP99": 412000 * slower}}
		}
		total, parts, outcomes := []map[string]any{}, []map[string]any{}, []map[string]any{}
		if requests > 0 {
			total = append(total, group(nil, requests, failed, 1))
			// Those whose client left count as neither.
			left := requests / 900
			for status, n := range map[string]int{"success": requests - failed - left, "clientDisconnected": left, "scriptThrewException": failed - failed/7, "exceededResources": failed / 7} {
				if n > 0 {
					outcomes = append(outcomes, map[string]any{"dimensions": map[string]any{"status": status}, "sum": map[string]any{"requests": n}})
				}
			}
		}
		most := 1
		for _, h := range hours {
			sum := h["sum"].(map[string]any)
			at, n, bad := h["dimensions"].(map[string]any)["datetimeHour"].(time.Time).Format(time.RFC3339), sum["requests"].(int), sum["errors"].(int)
			if strings.Contains(in.Query, "time: date }") {
				at = at[:len(time.DateOnly)]
			}
			if last := len(parts) - 1; last >= 0 && parts[last]["dimensions"].(map[string]any)["time"] == at {
				had := parts[last]["sum"].(map[string]any)
				n, bad, parts = n+had["requests"].(int), bad+had["errors"].(int), parts[:last]
			}
			most = max(most, n)
			parts = append(parts, group(map[string]any{"time": at}, n, bad, 0.8+0.3*float64(n)/float64(most)))
		}
		return workersGraph(map[string]any{"total": total, "parts": parts, "outcomes": outcomes})
	})
	workersCronRuns(s, find)
	workersBuilds(s)
	// The account's usage asks for both kinds of requests at once.
	s.HandleGraphQL("pagesFunctionsInvocationsAdaptiveGroups", func(r *Request) Response {
		var in struct {
			Variables struct{ Account, Midnight, From, To string }
		}
		r.Decode(&in)
		sum := func(n int) []map[string]any { return []map[string]any{{"sum": map[string]any{"requests": n}}} }
		today, rows := 0, []map[string]any{}
		if in.Variables.Account != AccountID {
			return workersGraph(map[string]any{"workers": rows, "pages": rows, "scripts": rows})
		}
		for _, d := range scripts {
			_, n, _ := d.numbers(in.Variables.Midnight, in.Variables.To)
			today += n
			if _, n, failed := d.numbers(in.Variables.From, in.Variables.To); n > 0 {
				rows = append(rows, map[string]any{"dimensions": map[string]any{"scriptName": d.fields["id"]}, "sum": map[string]any{"requests": n, "errors": failed}})
			}
		}
		return workersGraph(map[string]any{"workers": sum(today), "pages": sum(today / 40), "scripts": rows})
	})

	tails := map[string]bool{}
	on("POST /tails", func(r *Request, _ *workersDemo) Response {
		id := s.ID()
		tails[id] = true
		return Result(map[string]any{"id": id, "url": "wss://tail.cloudflare.invalid/" + url.PathEscape(r.PathValue("script")) + "/" + id, "expires_at": time.Now().Add(6 * time.Hour).UTC().Format(time.RFC3339)})
	})
	on("DELETE /tails/{tail}", func(r *Request, _ *workersDemo) Response {
		if !tails[r.PathValue("tail")] {
			return Refuse(http.StatusNotFound, 10057, "The tail could not be found.")
		}
		delete(tails, r.PathValue("tail"))
		return Result(nil)
	})
}

// uuid is an ID in the form of a version's, the same ones in the same order each run. Their first digits differ, as those are what people tell versions apart by.
func (s *Server) uuid() string {
	s.next++
	return fmt.Sprintf("%08x-%04x-4c1d-8a2b-%012x", uint32(s.next)*2654435761, s.next, s.next)
}

// workersPage is Page for the lists whose result is an object that holds the items under key.
func workersPage(r *Request, key string, items []map[string]any) Response {
	answer := Page(r, items)
	var body map[string]any
	_ = json.Unmarshal(answer.Body, &body)
	return envelope(http.StatusOK, map[string]any{"result": map[string]any{key: body["result"]}, "result_info": body["result_info"]})
}

type workersMetadata struct {
	MainModule         string           `json:"main_module"`
	CompatibilityDate  string           `json:"compatibility_date"`
	CompatibilityFlags []string         `json:"compatibility_flags"`
	Bindings           []map[string]any `json:"bindings"`
	Assets             *struct{ JWT string }
	KeepAssets         bool              `json:"keep_assets"`
	Annotations        map[string]string `json:"annotations"`
	Exports            map[string]any    `json:"exports"`
}

// workersBindings are those an upload asks for, with the inherited ones as d, which it replaces, has them.
func workersBindings(metadata workersMetadata, d *workersDemo) ([]map[string]any, error) {
	bound := []map[string]any{}
	for _, b := range metadata.Bindings {
		if metadata.MainModule == "" {
			return nil, errors.New("A Worker of static assets alone cannot have bindings.")
		}
		if b["type"] == "inherit" {
			i := -1
			if d != nil {
				i = slices.IndexFunc(d.bindings, func(had map[string]any) bool { return had["name"] == b["name"] })
			}
			if i < 0 {
				return nil, fmt.Errorf("There is no binding %q to inherit.", b["name"])
			}
			b = d.bindings[i]
		}
		bound = append(bound, b)
	}
	return bound, nil
}

// workersAssets are the static files uploaded for scripts, by their hashes.
type workersAssets struct {
	stored map[string]bool
	// waiting are the hashes still to come under an upload's token.
	waiting map[string]map[string]bool
	// done are the tokens of complete uploads.
	done map[string]bool
}

var workersHash = regexp.MustCompile(`^([0-9a-f]{2}){1,16}$`)

// open answers a manifest with the files to upload, two to a request.
func (a *workersAssets) open(s *Server, r *Request) Response {
	var in struct {
		Manifest map[string]struct {
			Hash string
			Size int
		}
	}
	r.Decode(&in)
	hashes := map[string]bool{}
	for path, f := range in.Manifest {
		if !strings.HasPrefix(path, "/") || !workersHash.MatchString(f.Hash) {
			return Refuse(http.StatusBadRequest, 10304, "The manifest is not valid.")
		}
		if !a.stored[f.Hash] {
			hashes[f.Hash] = true
		}
	}
	token := "upload-" + s.ID()
	if len(hashes) == 0 {
		a.done[token] = true
		return Result(map[string]any{"jwt": token, "buckets": []any{}})
	}
	a.waiting[token] = hashes
	s.grants[token] = "/accounts/" + r.PathValue("account") + "/workers/assets/upload"
	return Result(map[string]any{"jwt": token, "buckets": slices.Collect(slices.Chunk(slices.Sorted(maps.Keys(hashes)), 2))})
}

// store takes the files of a request, and answers the last one with the token for the script.
func (a *workersAssets) store(s *Server, r *Request) Response {
	waiting := a.waiting[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
	_, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if waiting == nil || err != nil || r.URL.Query().Get("base64") != "true" {
		return Refuse(http.StatusBadRequest, 10021, "The upload is not valid.")
	}
	form := multipart.NewReader(bytes.NewReader(r.Body), params["boundary"])
	for part, err := form.NextPart(); err == nil; part, err = form.NextPart() {
		if _, err := io.ReadAll(base64.NewDecoder(base64.StdEncoding, part)); err != nil || part.Header.Get("Content-Type") == "" {
			return Refuse(http.StatusBadRequest, 10021, "The file "+part.FormName()+" is not valid.")
		}
		delete(waiting, part.FormName())
		a.stored[part.FormName()] = true
	}
	if len(waiting) > 0 {
		answer := Result(map[string]any{})
		answer.Status = http.StatusAccepted
		return answer
	}
	token := "assets-" + s.ID()
	a.done[token] = true
	answer := Result(map[string]any{"jwt": token})
	answer.Status = http.StatusCreated
	return answer
}

// workersUpload reads an uploaded script, whose form has its metadata and a part for each module.
func workersUpload(r *Request) (metadata workersMetadata, modules []workersModule, err error) {
	_, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil {
		return metadata, nil, err
	}
	form := multipart.NewReader(bytes.NewReader(r.Body), params["boundary"])
	for {
		part, err := form.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return metadata, nil, err
		}
		content, _ := io.ReadAll(part)
		if part.FormName() == "metadata" {
			if err := json.Unmarshal(content, &metadata); err != nil {
				return metadata, nil, err
			}
			continue
		}
		modules = append(modules, workersModule{part.FormName(), part.Header.Get("Content-Type"), content})
	}
	if metadata.MainModule == "" && metadata.Assets != nil && len(modules) == 0 {
		return metadata, nil, nil
	}
	if !slices.ContainsFunc(modules, func(m workersModule) bool { return m.name == metadata.MainModule }) {
		return metadata, nil, fmt.Errorf("Uncaught Error: No such module %q.", metadata.MainModule)
	}
	if bytes.Contains(modules[0].content, []byte("syntax error")) {
		return metadata, nil, errors.New("Uncaught SyntaxError: Unexpected identifier 'error'")
	}
	return metadata, modules, nil
}

// workersGraph is the answer to a query of an account's analytics.
func workersGraph(account map[string]any) Response {
	return graph(map[string]any{"viewer": map[string]any{"accounts": []any{account}}}, "")
}

// numbers are the script's requests of each hour, quiet at night, with one bad hour, and their sums.
func (d *workersDemo) numbers(from, to string) (hours []map[string]any, requests, failed int) {
	start, _ := time.Parse(time.RFC3339, from)
	end, _ := time.Parse(time.RFC3339, to)
	shape := []float64{.31, .24, .2, .18, .2, .27, .42, .6, .78, .88, .93, .9, .84, .91, 1, .97, .9, .82, .74, .69, .6, .52, .45, .3}
	hours = []map[string]any{}
	for i := 0; d.load > 0 && !start.Add(time.Duration(i)*time.Hour).After(end); i++ {
		n := int(d.load * shape[i%24])
		bad := n / d.faulty
		if i%24 == 13 {
			bad = n / 6
		}
		hours = append(hours, map[string]any{"dimensions": map[string]any{"datetimeHour": start.Add(time.Duration(i) * time.Hour)}, "sum": map[string]any{"requests": n, "errors": bad}})
		requests, failed = requests+n, failed+bad
	}
	return hours, requests, failed
}

// workersSocket is a tail's connection: the runs that are due when it is read.
type workersSocket struct {
	host string
	// runs are told over and over.
	runs   []func(host string) map[string]any
	sent   int
	closed chan struct{}
}

// stream is an open socket.
type stream = interface {
	Read(ctx context.Context) ([]byte, error)
	Write(ctx context.Context, message []byte) error
	Ping(ctx context.Context) error
	Close() error
}

// DialSocket opens the socket of a script's or a Pages deployment's tail, or of a connector's log, which tells of a few runs or lines at once and of another every few seconds, so a demo's live log moves without a network. The clients of packages workers, pages and tunnels find it on their session's transport.
func (s *Server) DialSocket(ctx context.Context, address, protocol string) (stream, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	u, err := url.Parse(address)
	if err == nil && u.Host == "management.argotunnel.com" {
		return s.dialConnector(u.Query().Get("access_token"), u.Query().Get("connector_id"))
	}
	if err != nil || protocol != "trace-v1" {
		return nil, fmt.Errorf("cftest: no socket at %s for %q", address, protocol)
	}
	if u.Host == pagesTailHost {
		host, _, _ := strings.Cut(strings.TrimPrefix(u.Path, "/"), "/")
		return &workersSocket{host: host, runs: pagesRuns, closed: make(chan struct{})}, nil
	}
	script, _, _ := strings.Cut(strings.TrimPrefix(u.Path, "/"), "/")
	host := script + ".acme-labs.workers.dev"
	if script == "acme-api" {
		host = "api.example.com"
	}
	return &workersSocket{host: host, runs: workersRuns, closed: make(chan struct{})}, nil
}

func (w *workersSocket) Read(ctx context.Context) ([]byte, error) {
	wait := time.Duration(0)
	if w.sent >= len(w.runs) {
		wait = 2500 * time.Millisecond
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-w.closed:
		return nil, net.ErrClosed
	case <-time.After(wait):
	}
	run := w.runs[w.sent%len(w.runs)](w.host)
	// The first ones are from just before.
	at := time.Now().Add(-time.Duration(max(len(w.runs)-w.sent, 0)) * 1300 * time.Millisecond).UnixMilli()
	w.sent++
	run["eventTimestamp"], run["truncated"], run["scriptVersion"] = at, false, map[string]any{"id": "0b1e6a4c"}
	for _, key := range []string{"logs", "exceptions"} {
		lines, _ := run[key].([]map[string]any)
		for i := range lines {
			lines[i]["timestamp"] = at + int64(i) + 1
		}
		if lines == nil {
			run[key] = []any{}
		}
	}
	return json.Marshal(run)
}

func (w *workersSocket) Write(context.Context, []byte) error { return nil }

func (w *workersSocket) Ping(context.Context) error { return nil }

func (w *workersSocket) Close() error {
	select {
	case <-w.closed:
	default:
		close(w.closed)
	}
	return nil
}

// workersRuns are the runs a demo's tail tells of, over and over.
var workersRuns = []func(host string) map[string]any{
	workersRequest("GET", "/v1/orders", 200, "JP", 4, []map[string]any{{"level": "log", "message": []any{"orders", map[string]any{"customer": "c_4821", "count": 12}}}}),
	workersRequest("GET", "/v1/profile", 200, "DE", 2, nil),
	func(string) map[string]any {
		return map[string]any{"outcome": "ok", "event": map[string]any{"cron": "*/30 * * * *", "scheduledTime": time.Now().UnixMilli()}, "cpuTime": 3, "wallTime": 41,
			"logs": []map[string]any{{"level": "info", "message": []any{"digest queued for 318 customers"}}}}
	},
	func(host string) map[string]any {
		run := workersRequest("POST", "/v1/orders", 500, "US", 6, []map[string]any{{"level": "warn", "message": []any{"retrying after", 250, "ms"}}, {"level": "error", "message": []any{"D1_ERROR: database is locked"}}})(host)
		run["outcome"] = "exception"
		run["exceptions"] = []map[string]any{{"name": "Error", "message": "D1_ERROR: database is locked", "stack": "    at createOrder (index.js:42:11)\n    at async Object.fetch (index.js:18:14)"}}
		return run
	},
	workersRequest("GET", "/v1/orders?cursor=2026-11-30T18%3A02%3A11Z&limit=50&include=items,customer,shipping", 200, "FR", 5, []map[string]any{{"level": "log", "message": []any{"orders", map[string]any{"customer": "c_0193", "count": 50}}}}),
	workersRequest("GET", "/favicon.ico", 404, "BR", 1, nil),
	workersRequest("OPTIONS", "/v1/orders", 204, "US", 1, nil),
}

func workersRequest(method, path string, status int, country string, cpu float64, logs []map[string]any) func(host string) map[string]any {
	return func(host string) map[string]any {
		lines := make([]map[string]any, len(logs))
		for i, l := range logs {
			lines[i] = map[string]any{"level": l["level"], "message": l["message"]}
		}
		return map[string]any{"outcome": "ok", "logs": lines, "cpuTime": cpu, "wallTime": cpu * 9,
			"event": map[string]any{"request": map[string]any{"method": method, "url": "https://" + host + path, "headers": map[string]any{"user-agent": "Mozilla/5.0"}, "cf": map[string]any{"country": country, "colo": "NRT"}}, "response": map[string]any{"status": status}}}
	}
}
