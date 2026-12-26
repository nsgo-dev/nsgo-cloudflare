package cftest

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"mime"
	"mime/multipart"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

func init() { services = append(services, pagesData) }

// pagesName and pagesDomain are what a project and its custom domain can be called, and pagesHash an uploaded file.
var (
	pagesName   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)
	pagesHash   = regexp.MustCompile(`^[0-9a-f]{32}$`)
	pagesDomain = regexp.MustCompile(`^([a-zA-Z0-9][-a-zA-Z0-9]*\.)+[-a-zA-Z0-9]{2,20}$`)
)

// pagesNamed are the settings of an environment that hold things by name, which a PATCH merges by name and not whole.
var pagesNamed = []string{"env_vars", "kv_namespaces", "durable_object_namespaces", "d1_databases", "r2_buckets", "services", "queue_producers", "analytics_engine_datasets", "ai_bindings", "mtls_certificates", "vectorize_bindings", "browsers", "hyperdrive_bindings"}

// pagesTailHost is where the tails of deployments are listened to, apart from the scripts'.
const pagesTailHost = "pages-tail.cloudflare.invalid"

// pagesRuns are the runs of Functions a demo's tail tells of.
var pagesRuns = []func(host string) map[string]any{
	workersRequest("GET", "/api/search?q=webhooks", 200, "JP", 3, []map[string]any{{"level": "log", "message": []any{"search", map[string]any{"q": "webhooks", "hits": 8}}}}),
	workersRequest("GET", "/api/profile", 401, "DE", 1, []map[string]any{{"level": "warn", "message": []any{"session expired"}}}),
	func(host string) map[string]any {
		run := workersRequest("POST", "/api/feedback", 500, "US", 5, []map[string]any{{"level": "error", "message": []any{"no such column: rating"}}})(host)
		run["outcome"] = "exception"
		run["exceptions"] = []map[string]any{{"name": "Error", "message": "D1_ERROR: no such column: rating", "stack": "    at onRequestPost (functions/api/feedback.js:12:9)"}}
		return run
	},
	workersRequest("GET", "/api/search?q=rate+limits", 200, "FR", 2, nil),
}

// pagesConfig is what an environment of a new project has.
func pagesConfig() map[string]any {
	return map[string]any{"env_vars": map[string]any{}, "compatibility_date": "2026-06-01", "compatibility_flags": []string{}, "always_use_latest_compatibility_date": false, "build_image_major_version": 3, "fail_open": true, "usage_model": "standard"}
}

// pagesData answers the account's Pages projects. A deployment that is triggered moves on by a stage each time it is read, so its page shows a build running to its end.
func pagesData(s *Server) {
	type object = map[string]any
	stageNames := []string{"queued", "initialize", "clone_repo", "build", "deploy"}
	seconds := []int{1, 3, 2, 41, 9}
	// stages are a deployment's as it stands at stage last, which has status; the ones before it succeeded.
	stages := func(start time.Time, last int, status string) []object {
		list := make([]object, len(stageNames))
		at := start
		for i, name := range stageNames {
			end := at.Add(time.Duration(seconds[i]) * time.Second)
			switch {
			case i < last || i == last && status != "active":
				st := "success"
				if i == last {
					st = status
				}
				list[i] = object{"name": name, "status": st, "started_on": at, "ended_on": end}
			case i == last:
				list[i] = object{"name": name, "status": status, "started_on": at, "ended_on": nil}
			default:
				list[i] = object{"name": name, "status": "idle", "started_on": nil, "ended_on": nil}
			}
			at = end
		}
		return list
	}
	const alphabet = "0123456789abcdef"
	deploy := func(project object, env, branch, message string, at time.Time, last int, status string) object {
		id := s.ID()
		// Real IDs are UUIDs, whose first eight digits are the short ID.
		id = fmt.Sprintf("%c%c%s-%s-4%s-9%s-%s", alphabet[s.next%16], alphabet[s.next*7%16], id[26:32], id[8:12], id[13:16], id[17:20], id[20:32])
		name := project["name"].(string)
		d := object{"id": id, "short_id": id[:8], "project_id": project["id"], "project_name": name, "environment": env, "url": "https://" + id[:8] + "." + name + ".pages.dev",
			"aliases": nil, "created_on": at, "modified_on": at.Add(56 * time.Second), "is_skipped": false, "env_vars": object{}, "uses_functions": project["uses_functions"],
			"build_config": project["build_config"], "source": project["source"], "stages": stages(at, last, status)}
		commit := fmt.Sprintf("%08x%032x", 0x9e3779b9*uint32(s.next), s.next*7919)
		trigger := "github:push"
		if project["source"] == nil {
			trigger = "ad_hoc"
		}
		d["deployment_trigger"] = object{"type": trigger, "metadata": object{"branch": branch, "commit_hash": commit, "commit_message": message, "commit_dirty": false}}
		if env == "preview" {
			d["aliases"] = []string{"https://" + strings.ReplaceAll(branch, "/", "-") + "." + name + ".pages.dev"}
		}
		d["latest_stage"] = d["stages"].([]object)[last]
		return d
	}
	project := func(name, owner, command, output string, domains ...string) object {
		host := name + ".pages.dev"
		p := object{"id": s.ID(), "name": name, "subdomain": host, "domains": append([]string{host}, domains...), "created_on": demoTime.AddDate(-1, 0, 0), "production_branch": "main",
			"framework": "", "framework_version": "", "preview_script_name": "pages-worker--1-preview", "production_script_name": "pages-worker--1-production", "uses_functions": false, "source": nil,
			"build_config":       object{"build_command": command, "destination_dir": output, "root_dir": "", "build_caching": command != "", "web_analytics_tag": nil, "web_analytics_token": nil},
			"deployment_configs": object{"production": pagesConfig(), "preview": pagesConfig()}}
		if owner != "" {
			p["source"] = object{"type": "github", "config": object{"owner": owner, "repo_name": name, "owner_id": "48213907", "repo_id": "731904526", "production_branch": "main", "deployments_enabled": true, "production_deployments_enabled": true, "preview_deployment_setting": "all",
				"preview_branch_includes": []string{"*"}, "preview_branch_excludes": []string{}, "path_includes": []string{"*"}, "path_excludes": []string{}, "pr_comments_enabled": true}}
		}
		return p
	}
	plain := func(v string) object { return object{"type": "plain_text", "value": v} }
	// Cloudflare answers a secret without its value.
	secret := object{"type": "secret_text", "value": ""}

	docs := project("acme-docs", "acme-labs", "npm run build", "dist", "docs.example.com", "handbook.example.net")
	docs["build_config"].(object)["web_analytics_tag"] = "c8a1d2e3f4"
	docs["build_config"].(object)["web_analytics_token"] = "demo-analytics-token"
	docs["deployment_configs"].(object)["production"].(object)["env_vars"] = object{"NODE_VERSION": plain("24"), "PUBLIC_API_URL": plain("https://api.example.com/v2"), "SEARCH_API_KEY": secret}
	docs["deployment_configs"].(object)["preview"].(object)["env_vars"] = object{"NODE_VERSION": plain("24"), "PUBLIC_API_URL": plain("https://staging.example.com/v2")}
	for env, bindings := range map[string]object{
		"production": {
			"kv_namespaces": object{"PROFILES": object{"namespace_id": "0f2ac74b498b48028cb68387c421e279"}},
			"d1_databases":  object{"DB": object{"id": D1DatabaseID}},
			"r2_buckets":    object{"MEDIA": object{"name": "acme-assets", "jurisdiction": nil}},
			"services":      object{"SEARCH": object{"service": "docs-search", "environment": "production", "entrypoint": nil}},
			"ai_bindings":   object{"AI": object{}},
			// The dashboard makes no such binding, only the API.
			"mtls_certificates":   object{"ORIGIN": object{"certificate_id": "7b0c1f5e-93a4-4f0b-a1a5-0d5f3a4a6c11"}},
			"compatibility_flags": []string{"nodejs_compat"},
			"placement":           object{"mode": "smart"},
			"limits":              object{"cpu_ms": 50},
		},
		"preview": {
			"kv_namespaces":                        object{"PROFILES": object{"namespace_id": "0f2ac74b498b48028cb68387c421e279"}},
			"compatibility_flags":                  []string{"nodejs_compat"},
			"always_use_latest_compatibility_date": true,
		},
	} {
		maps.Copy(docs["deployment_configs"].(object)[env].(object), bindings)
	}
	git := docs["source"].(object)["config"].(object)
	git["preview_deployment_setting"], git["preview_branch_excludes"] = "custom", []string{"dependabot/*"}
	git["path_includes"], git["path_excludes"] = []string{"docs/*", "package.json"}, []string{"*.test.ts"}
	shop := project("acme-storefront", "acme-labs", "pnpm build", "build/client", "shop.example.com")
	shop["deployment_configs"].(object)["production"].(object)["env_vars"] = object{"PUBLIC_CURRENCY": plain("EUR"), "PAYMENTS_KEY": secret}
	shop["deployment_configs"].(object)["production"].(object)["wrangler_config_hash"] = "5f0c1d7be2a94c36"
	shop["deployment_configs"].(object)["production"].(object)["queue_producers"] = object{"ORDERS": object{"name": "orders"}}
	status := project("status-page", "", "", "")
	fresh := project("launch-party", "acme-labs", "", "public")

	docs["uses_functions"], shop["uses_functions"] = true, true

	projects := []object{docs, shop, status, fresh}
	deployments := map[string][]object{}
	messages := []string{"Document the retry policy", "Fix broken anchors in the API reference", "Add a page about webhooks", "Upgrade the search index", "Rewrite the quick start", "Correct the rate limit table", "Add examples in Go"}
	for i := range 41 {
		at := demoTime.Add(-time.Duration(i*19) * time.Hour)
		env, branch := "production", "main"
		if i%3 == 1 {
			env, branch = "preview", []string{"webhooks", "search/new-index", "quick-start"}[i/3%3]
		}
		last, state := 4, "success"
		if i == 4 {
			last, state = 3, "failure"
		}
		d := deploy(docs, env, branch, messages[i%len(messages)], at, last, state)
		if i == 7 {
			d["is_skipped"], d["skip_reason"] = true, "path_config"
			d["stages"] = stages(at, 0, "skipped")
			d["latest_stage"] = d["stages"].([]object)[0]
		}
		deployments["acme-docs"] = append(deployments["acme-docs"], d)
	}
	for i := range 3 {
		deployments["acme-storefront"] = append(deployments["acme-storefront"], deploy(shop, "production", "main", []string{"Show delivery dates at checkout\n\nThe carrier's estimate comes with the shipping rates, so no further request is made.", "Load product images lazily", "Remember the basket between visits"}[i], demoTime.Add(-time.Duration(i*50)*time.Hour), []int{3, 4, 4}[i], []string{"failure", "success", "success"}[i]))
	}
	deployments["status-page"] = []object{deploy(status, "production", "main", "", demoTime.AddDate(0, -2, 0), 4, "success")}

	finished := func(d object) bool {
		stage := d["latest_stage"].(object)
		return stage["status"] != "active" && (stage["status"] != "success" || stage["name"] == "deploy")
	}
	stageOf := func(d object) int { return slices.Index(stageNames, d["latest_stage"].(object)["name"].(string)) }
	live := map[string]string{}
	// describe is a project with the deployments it names worked out.
	describe := func(p object) object {
		name := p["name"].(string)
		out := object{}
		for k, v := range p {
			out[k] = v
		}
		out["latest_deployment"], out["canonical_deployment"] = nil, nil
		for _, d := range deployments[name] {
			if out["latest_deployment"] == nil {
				out["latest_deployment"] = d
			}
			good := d["environment"] == "production" && d["latest_stage"].(object)["name"] == "deploy" && d["latest_stage"].(object)["status"] == "success"
			if good && (live[name] == d["id"] || live[name] == "" && out["canonical_deployment"] == nil) {
				out["canonical_deployment"] = d
			}
		}
		return out
	}
	noProject := Refuse(http.StatusNotFound, 8000007, "Project not found. The specified project name does not match any of your existing projects.")
	noDeployment := Refuse(http.StatusNotFound, 8000009, "The deployment ID you have specified does not exist. Update the deployment ID and try again.")
	find := func(r *Request) int {
		if r.PathValue("account") != AccountID {
			return -1
		}
		return slices.IndexFunc(projects, func(p object) bool { return p["name"] == r.PathValue("project") })
	}
	// on answers a path of one project, and refuses one there is none for.
	on := func(pattern string, h func(r *Request, p object) Response) {
		method, path, _ := strings.Cut(pattern, " ")
		s.Handle(method+" /accounts/{account}/pages/projects/{project}"+path, func(r *Request) Response {
			i := find(r)
			if i < 0 {
				return noProject
			}
			return h(r, projects[i])
		})
	}
	deployment := func(r *Request) object {
		for _, d := range deployments[r.PathValue("project")] {
			if d["id"] == r.PathValue("deployment") {
				return d
			}
		}
		return nil
	}
	start := func(p object, env, branch, message string) object {
		d := deploy(p, env, branch, message, time.Now().UTC().Truncate(time.Second), 0, "active")
		name := p["name"].(string)
		deployments[name] = append([]object{d}, deployments[name]...)
		return d
	}

	badPage := Refuse(http.StatusBadRequest, 8000024, "Invalid list options provided. Review the `page` or `per_page` parameter.")
	s.Handle("GET /accounts/{account}/pages/projects", func(r *Request) Response {
		if size, _ := strconv.Atoi(r.URL.Query().Get("per_page")); size > 10 {
			return badPage
		}
		list := []object{}
		if r.PathValue("account") == AccountID {
			for _, p := range projects {
				list = append(list, describe(p))
			}
		}
		return Page(r, list)
	})
	s.Handle("POST /accounts/{account}/pages/projects", func(r *Request) Response {
		var in struct {
			Name   string
			Branch string `json:"production_branch"`
		}
		r.Decode(&in)
		if !pagesName.MatchString(in.Name) {
			return Refuse(http.StatusBadRequest, 8000000, "The project name must begin with a lowercase letter or digit and contain only lowercase letters, digits, and hyphens.")
		}
		if slices.ContainsFunc(projects, func(p object) bool { return p["name"] == in.Name }) {
			return Refuse(http.StatusConflict, 8000002, "A project with this name already exists. Choose a different project name.")
		}
		p := project(in.Name, "", "", "")
		p["production_branch"], p["created_on"] = in.Branch, time.Now().UTC().Truncate(time.Second)
		projects = append(projects, p)
		return Result(describe(p))
	})
	on("GET ", func(_ *Request, p object) Response { return Result(describe(p)) })
	on("PATCH ", func(r *Request, p object) Response {
		var in struct {
			Build   object            `json:"build_config"`
			Source  object            `json:"source"`
			Branch  string            `json:"production_branch"`
			Configs map[string]object `json:"deployment_configs"`
		}
		r.Decode(&in)
		if in.Build != nil {
			p["build_config"] = in.Build
		}
		if in.Source != nil {
			p["source"] = in.Source
		}
		if in.Branch != "" {
			p["production_branch"] = in.Branch
		}
		for env, c := range in.Configs {
			config := p["deployment_configs"].(object)[env].(object)
			for key, v := range c {
				if !slices.Contains(pagesNamed, key) {
					config[key] = v
					continue
				}
				named, ok := config[key].(object)
				if !ok {
					named = object{}
					config[key] = named
				}
				changes, _ := v.(object)
				for name, v := range changes {
					fields, _ := v.(object)
					switch {
					case v == nil:
						delete(named, name)
					case fields["type"] == "secret_text":
						named[name] = secret
					default:
						named[name] = v
					}
				}
			}
		}
		return Result(describe(p))
	})
	domains := map[string][]object{}
	domain := func(name, status string) object {
		return object{"id": s.ID(), "domain_id": s.ID(), "name": name, "status": status, "created_on": demoTime.Format(time.RFC3339), "certificate_authority": "google", "zone_tag": ZoneID,
			"validation_data": object{"method": "http", "status": status}, "verification_data": object{"status": status}}
	}
	domains["acme-docs"] = []object{domain("docs.example.com", "active"), domain("handbook.example.net", "pending")}
	domains["acme-docs"][1]["verification_data"] = object{"status": "pending", "error_message": "CNAME record not set."}
	domains["acme-docs"][1]["validation_data"] = object{"method": "txt", "status": "pending", "txt_name": "_acme-challenge.handbook.example.net", "txt_value": "8d2Tq0uB7cYy1nXk3LrPzVwEoJ5aHsMf6GiRb9NeKtA"}
	domains["acme-storefront"] = []object{domain("shop.example.com", "active")}
	on("DELETE ", func(_ *Request, p object) Response {
		name := p["name"].(string)
		projects = slices.DeleteFunc(projects, func(o object) bool { return o["name"] == name })
		delete(deployments, name)
		delete(domains, name)
		return Result(nil)
	})
	on("POST /purge_build_cache", func(*Request, object) Response { return Result(nil) })

	on("GET /domains", func(r *Request, p object) Response {
		if size, _ := strconv.Atoi(r.URL.Query().Get("per_page")); size > 25 {
			return badPage
		}
		return Page(r, domains[p["name"].(string)])
	})
	on("POST /domains", func(r *Request, p object) Response {
		var in struct{ Name string }
		r.Decode(&in)
		if !pagesDomain.MatchString(in.Name) {
			return Refuse(http.StatusBadRequest, 8000000, "The custom domain is not a valid hostname.")
		}
		for _, list := range domains {
			for _, d := range list {
				if d["name"] == in.Name {
					return Refuse(http.StatusConflict, 8000018, "You have already added this custom domain.")
				}
			}
		}
		name := p["name"].(string)
		d := domain(in.Name, "initializing")
		domains[name] = append(domains[name], d)
		p["domains"] = append(slices.Clone(p["domains"].([]string)), in.Name)
		return Result(d)
	})
	s.Handle("PATCH /accounts/{account}/pages/projects/{project}/domains/{domain}", func(r *Request) Response {
		for _, d := range domains[r.PathValue("project")] {
			if d["name"] == r.PathValue("domain") {
				d["status"], d["verification_data"], d["validation_data"] = "active", object{"status": "active"}, object{"method": "http", "status": "active"}
				return Result(d)
			}
		}
		return Refuse(http.StatusNotFound, 8000021, "The custom domain you have specified does not exist.")
	})
	on("DELETE /domains/{domain}", func(r *Request, p object) Response {
		name := p["name"].(string)
		gone := func(d object) bool { return d["name"] == r.PathValue("domain") }
		if !slices.ContainsFunc(domains[name], gone) {
			return Refuse(http.StatusNotFound, 8000021, "The custom domain you have specified does not exist.")
		}
		domains[name] = slices.DeleteFunc(domains[name], gone)
		p["domains"] = slices.DeleteFunc(slices.Clone(p["domains"].([]string)), func(d string) bool { return d == r.PathValue("domain") })
		return Result(nil)
	})

	on("GET /deployments", func(r *Request, p object) Response {
		list := []object{}
		for _, d := range deployments[p["name"].(string)] {
			if env := r.URL.Query().Get("env"); env == "" || env == d["environment"] {
				list = append(list, d)
			}
		}
		return Page(r, list)
	})
	on("GET /upload-token", func(*Request, object) Response {
		token := "pages-" + s.ID()
		s.grants[token] = "/pages/assets/"
		return Result(object{"jwt": token})
	})
	// stored are the files that were uploaded, by the hashes the uploads gave them.
	stored := map[string]bool{}
	// assets answers a request to the files' store, which takes the tokens for uploads alone.
	assets := func(path string, h func(r *Request) Response) {
		s.Handle("POST /pages/assets"+path, func(r *Request) Response {
			if s.grants[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")] != "/pages/assets/" {
				return Refuse(http.StatusUnauthorized, 8000013, "Authorization failed")
			}
			return h(r)
		})
	}
	assets("/check-missing", func(r *Request) Response {
		var in struct{ Hashes []string }
		r.Decode(&in)
		return Result(slices.DeleteFunc(append([]string{}, in.Hashes...), func(hash string) bool { return stored[hash] }))
	})
	assets("/upload", func(r *Request) Response {
		var in []struct {
			Key, Value string
			Base64     bool
		}
		r.Decode(&in)
		failed := []string{}
		for _, f := range in {
			if _, err := base64.StdEncoding.DecodeString(f.Value); err != nil || !f.Base64 {
				failed = append(failed, f.Key)
				continue
			}
			stored[f.Key] = true
		}
		return Result(object{"successful_key_count": len(in) - len(failed), "unsuccessful_keys": failed})
	})
	assets("/upsert-hashes", func(*Request) Response { return Result(nil) })
	on("POST /deployments", func(r *Request, p object) Response {
		branch, uploaded, manifest := "", false, map[string]string{}
		if _, params, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err == nil && params["boundary"] != "" {
			form := multipart.NewReader(bytes.NewReader(r.Body), params["boundary"])
			for part, err := form.NextPart(); err == nil; part, err = form.NextPart() {
				v, _ := io.ReadAll(part)
				switch part.FormName() {
				case "manifest":
					uploaded = json.Unmarshal(v, &manifest) == nil
				case "branch":
					branch = string(v)
				}
			}
		}
		if p["source"] == nil && !uploaded {
			return Refuse(http.StatusBadRequest, 8000096, "A \"manifest\" field was expected in the request body but was not provided.")
		}
		for _, hash := range manifest {
			if !pagesHash.MatchString(hash) {
				return Refuse(http.StatusBadRequest, 8000144, "The manifest has an asset hash that is not valid.")
			}
		}
		env := "preview"
		if branch == "" || branch == p["production_branch"] {
			env, branch = "production", p["production_branch"].(string)
		}
		message := "Document the retry policy"
		if uploaded {
			message = ""
		}
		return Result(start(p, env, branch, message))
	})
	on("GET /deployments/{deployment}", func(r *Request, _ object) Response {
		d := deployment(r)
		if d == nil {
			return noDeployment
		}
		if !finished(d) {
			at, next := d["created_on"].(time.Time), stageOf(d)+1
			status := "active"
			if next == len(stageNames) {
				next, status = next-1, "success"
			}
			d["stages"] = stages(at, next, status)
			d["latest_stage"] = d["stages"].([]object)[next]
		}
		return Result(d)
	})
	tails := map[string]string{}
	on("POST /deployments/{deployment}/tails", func(r *Request, _ object) Response {
		d := deployment(r)
		if d == nil {
			return noDeployment
		}
		id := s.ID()
		tails[id] = d["id"].(string)
		return Result(object{"id": id, "url": "wss://" + pagesTailHost + "/" + strings.TrimPrefix(d["url"].(string), "https://") + "/" + id, "expires_at": time.Now().Add(6 * time.Hour).UTC().Format(time.RFC3339)})
	})
	on("DELETE /deployments/{deployment}/tails/{tail}", func(r *Request, _ object) Response {
		if tails[r.PathValue("tail")] != r.PathValue("deployment") {
			return Refuse(http.StatusNotFound, 10057, "The tail could not be found.")
		}
		delete(tails, r.PathValue("tail"))
		return Result(nil)
	})
	on("DELETE /deployments/{deployment}", func(r *Request, p object) Response {
		d := deployment(r)
		if d == nil {
			return noDeployment
		}
		if current, _ := describe(p)["canonical_deployment"].(object); current != nil && current["id"] == d["id"] {
			return Refuse(http.StatusBadRequest, 8000034, "You cannot delete the active production deployment.")
		}
		if d["aliases"] != nil && r.URL.Query().Get("force") != "true" {
			return Refuse(http.StatusBadRequest, 8000035, "You cannot delete an aliased deployment without a `?force=true` parameter in the API request URL.")
		}
		name := p["name"].(string)
		deployments[name] = slices.DeleteFunc(deployments[name], func(o object) bool { return o["id"] == d["id"] })
		return Result(nil)
	})
	on("POST /deployments/{deployment}/retry", func(r *Request, p object) Response {
		d := deployment(r)
		if d == nil {
			return noDeployment
		}
		if p["source"] == nil {
			return Refuse(http.StatusBadRequest, 8000055, "You cannot retry a Direct Upload deployment. Retries are only possible for builds.")
		}
		meta := d["deployment_trigger"].(object)["metadata"].(object)
		return Result(start(p, d["environment"].(string), meta["branch"].(string), meta["commit_message"].(string)))
	})
	on("POST /deployments/{deployment}/rollback", func(r *Request, p object) Response {
		d := deployment(r)
		if d == nil {
			return noDeployment
		}
		if d["environment"] != "production" {
			return Refuse(http.StatusBadRequest, 8000038, "Only production deployments can be rolled back to.")
		}
		live[p["name"].(string)] = d["id"].(string)
		return Result(d)
	})

	// printed is what each stage adds to the log.
	printed := [][]string{
		nil,
		{"Initializing build environment...", "Success: Finished initializing build environment"},
		{"Cloning repository...", "Using v2 root directory strategy", "Success: Finished cloning repository files", "Restoring from dependencies cache", "Success: Dependencies restored from build cache."},
		{"Detected the following tools from environment: nodejs@24.4.1, npm@11.4.2", "Installing project dependencies: npm clean-install --progress=false", "added 412 packages, and audited 413 packages in 6s", "found 0 vulnerabilities", "Executing user command: npm run build",
			"> acme-docs@3.8.0 build", "> astro build", "\x1b[2m09:30:21\x1b[22m \x1b[34m[content]\x1b[39m Syncing content", "\x1b[2m09:30:23\x1b[22m \x1b[34m[build]\x1b[39m output: \"static\"", "\x1b[2m09:30:31\x1b[22m \x1b[32m✓ 128 modules transformed.\x1b[39m",
			"dist/_astro/search-index.9f2c1b7e.js  412.36 kB │ gzip: 118.20 kB", "(!) Some chunks are larger than 300 kB after minification. Consider using dynamic import() to code-split the application, or adjust the chunk size limit for this warning.", "\x1b[32m[build] 214 page(s) built in 19.42s\x1b[39m"},
		{"Finished", "Note: No functions dir at /functions found. Skipping.", "Validating asset output directory", "Deploying your site to Cloudflare's global network...", "Uploading... (214/214)", "Success! Uploaded 37 files (177 already uploaded) (1.92 sec)", "Upload complete!", "Success: Assets published!", "Success: Your site was deployed!"},
	}
	on("GET /deployments/{deployment}/history/logs", func(r *Request, p object) Response {
		d := deployment(r)
		if d == nil {
			return noDeployment
		}
		data := []object{}
		if p["source"] != nil && d["is_skipped"] != true {
			at := d["created_on"].(time.Time)
			for i := range stageOf(d) + 1 {
				lines := printed[i]
				if d["latest_stage"].(object)["status"] == "failure" && i == stageOf(d) {
					lines = append(slices.Clone(lines[:7]), "[ERROR] Could not resolve \"./components/DeliveryDate\" from \"app/routes/checkout.tsx\"", "npm error Lifecycle script `build` failed with error: code 1", "Failed: Error while executing user command. Exited with error code: 1", "Failed: build command exited with code: 1")
				}
				for j, line := range lines {
					data = append(data, object{"ts": at.Add(time.Duration(j) * time.Duration(seconds[i]) * time.Second / time.Duration(len(lines))).Format(time.RFC3339Nano), "line": line})
				}
				at = at.Add(time.Duration(seconds[i]) * time.Second)
			}
		}
		return Result(object{"total": len(data), "includes_container_logs": true, "data": data})
	})
}
