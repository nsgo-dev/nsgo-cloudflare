package cftest

import (
	"crypto/sha256"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

// workersTag is the ID that a script keeps for good, by which the Builds API knows it.
func workersTag(name string) string {
	sum := sha256.Sum256([]byte(name))
	return fmt.Sprintf("%x", sum[:16])
}

// workersPrinted is what a build prints, and how many of its lines are there each time it is asked for while it runs.
var workersPrinted = []string{
	"Initializing build environment...",
	"Success: Finished initializing build environment",
	"Cloning repository...",
	"Detected the following tools from environment: npm@11.4.2, nodejs@24.4.1",
	"Restoring from dependencies cache",
	"Installing project dependencies: npm clean-install --progress=false",
	"added 186 packages, and audited 187 packages in 4s",
	"Executing user build command: npm run build",
	"> acme-api@4.2.0 build",
	"> tsc --noEmit && node scripts/build.mjs",
	"\x1b[32m✓ 41 modules bundled in 812 ms\x1b[39m",
	"Success: Build command completed",
	"Executing user deploy command: npx wrangler deploy",
	"Total Upload: 412.36 KiB / gzip: 118.20 KiB",
	"Worker Startup Time: 14 ms",
	"Uploaded acme-api (3.92 sec)",
	"Deployed acme-api triggers (1.18 sec)",
	"  api.example.com (custom domain)",
	"Success: Deploy command completed",
}

const workersStep = 3

// workersBuilds answers the Builds API of the first account, where acme-api is connected to a repository.
func workersBuilds(s *Server) {
	type build struct {
		fields  map[string]any
		printed []string
		at      time.Time
		// shown is how much of printed a build that runs has so far.
		shown int
	}
	const repository = "https://github.com/acme/acme-api"
	worker := workersTag("acme-api")
	made := 0
	id := func() string {
		made++
		return fmt.Sprintf("%08x-7c1e-4b3d-9a5f-%012x", uint32(made)*2246822519, made)
	}
	variable := func(value any, secret bool) map[string]any {
		return map[string]any{"value": value, "is_secret": secret, "created_on": demoTime.AddDate(0, -3, 0)}
	}
	config := map[string]any{
		"script_tag":     worker,
		"git_repository": map[string]any{"provider_type": "github", "provider_account_id": "5550142", "provider_account_name": "acme", "repo_id": "7001138", "repo_name": "acme-api", "branch": "main", "grant_id": nil},
		"production_settings": map[string]any{"build_command": "npm run build", "deploy_command": "npx wrangler deploy", "root_directory": "/", "path_includes": []string{"*"}, "path_excludes": []string{"docs/*"}, "build_caching_enabled": true, "build_token_uuid": "1c10a4ff-51e0-4299-b6fb-452049829753",
			"environment_variables": map[string]any{"NODE_ENV": variable("production", false), "SENTRY_AUTH_TOKEN": variable(nil, true)}},
		"previews_enabled": true,
		"previews_base_config": map[string]any{"build_command": "npm run build", "deploy_command": "npx wrangler preview", "root_directory": "/", "path_includes": []string{"*"}, "path_excludes": []string{}, "build_caching_enabled": true, "build_token_uuid": "1c10a4ff-51e0-4299-b6fb-452049829753",
			"environment_variables": map[string]any{"NODE_ENV": variable("development", false)}},
	}
	start := func(at time.Time, source, branch, commit, message string) *build {
		settings, _ := config["production_settings"].(map[string]any)
		preview := branch != "main"
		if preview {
			settings, _ = config["previews_base_config"].(map[string]any)
		}
		b := &build{at: at, printed: workersPrinted, fields: map[string]any{"build_uuid": id(), "status": "queued", "build_outcome": nil, "created_on": at, "modified_on": at, "initializing_on": nil, "running_on": nil, "stopped_on": nil, "preview_url": nil, "pull_request": nil, "deploy_hook": nil,
			"build_trigger_metadata": map[string]any{"author": "ada@example.com", "branch": branch, "commit_hash": commit, "commit_message": message, "build_trigger_source": source, "build_command": settings["build_command"], "deploy_command": settings["deploy_command"], "root_directory": settings["root_directory"],
				"provider_type": "github", "provider_account_name": "acme", "repo_name": "acme-api"}}}
		if preview {
			b.printed = slices.Clone(workersPrinted)
			b.printed[12], b.printed[16], b.printed[17] = "Executing user deploy command: npx wrangler preview", "Preview: "+branch, "  https://"+branch+"-acme-api.acme-labs.workers.dev"
			b.fields["pull_request"] = map[string]any{"pull_request_url": repository + "/pull/" + strconv.Itoa(400+made), "created_on": at, "closed_on": nil}
		}
		return b
	}
	stop := func(b *build, at time.Time, outcome string) {
		b.fields["status"], b.fields["build_outcome"], b.fields["stopped_on"], b.fields["modified_on"] = "stopped", outcome, at, at
		if branch := b.fields["build_trigger_metadata"].(map[string]any)["branch"].(string); outcome == "success" && branch != "main" {
			b.fields["preview_url"] = "https://" + branch + "-acme-api.acme-labs.workers.dev"
		}
	}
	run := func(b *build, at time.Time) {
		b.fields["status"], b.fields["initializing_on"], b.fields["running_on"] = "running", at, at.Add(4*time.Second)
	}
	commits := []string{"Return 404 as JSON", "Add /v1/orders", "Fix pagination of orders\n\nThe cursor is the time of the last order, which two orders can share, so its ID now breaks the tie.", "Read profiles from KV", "Send the digest through the queue", "Limit bursts per customer", "Upgrade the runtime"}
	builds := []*build{}
	const past = 63
	for i := range past {
		at := demoTime.Add(-time.Duration(i*31+7) * time.Hour)
		message, branch, source := commits[i%len(commits)], "main", "push"
		if i%4 == 2 {
			branch = []string{"cursor-ties", "profiles-kv", "digest-queue"}[i/4%3]
		}
		hash := sha256.Sum256(fmt.Append(nil, "acme-api", i))
		b := start(at, source, branch, fmt.Sprintf("%x", hash[:20]), message)
		run(b, at.Add(3*time.Second))
		b.shown = len(b.printed)
		outcome, took := "success", time.Duration(48+i*7%31)*time.Second
		switch i {
		case 1:
			b.printed = append(slices.Clone(b.printed[:10]), "src/orders.ts(42,17): \x1b[31merror\x1b[39m TS2339: Property 'cursor' does not exist on type 'Order'.", "Failed: error occurred while running build command")
			outcome, took = "fail", 21*time.Second
		case 5:
			outcome, took, b.printed = "cancelled", 9*time.Second, b.printed[:6]
		case 8:
			outcome, took, b.printed = "skipped", 0, nil
			b.fields["initializing_on"], b.fields["running_on"] = nil, nil
		}
		stop(b, at.Add(3*time.Second+took), outcome)
		builds = append(builds, b)
	}
	last := start(demoTime, "push", "main", "4f2c9e1ab07d5583c61e0f9d7b2a48e6c3d1f590", "Page orders by cursor")
	run(last, demoTime.Add(2*time.Second))
	last.shown = 2 * workersStep
	builds = append([]*build{last}, builds...)

	missing, invalid := Refuse(http.StatusNotFound, 12000, "Not found"), Refuse(http.StatusBadRequest, 12002, "Invalid request body")
	// goOn is the time that passes for builds that are not over, each time one asks for them.
	goOn := func() {
		for _, b := range builds {
			switch now := time.Now().UTC().Truncate(time.Second); b.fields["status"] {
			case "queued":
				run(b, now)
			case "running":
				if b.shown = min(b.shown+workersStep, len(b.printed)); b.shown == len(b.printed) {
					// The demo's own ended long ago.
					if at := b.at.Add(time.Duration(2*len(b.printed)) * time.Second); at.Before(now) {
						now = at
					}
					stop(b, now, "success")
				}
			}
		}
	}
	find := func(r *Request) *build {
		i := slices.IndexFunc(builds, func(b *build) bool { return b.fields["build_uuid"] == r.PathValue("build") })
		if i < 0 || r.PathValue("account") != AccountID {
			return nil
		}
		return builds[i]
	}
	// on answers a path of the one script that is connected.
	on := func(pattern string, h Handler) {
		method, path, _ := strings.Cut(pattern, " ")
		s.Handle(method+" /accounts/{account}/builds/workers/{worker}"+path, func(r *Request) Response {
			if r.PathValue("account") != AccountID || r.PathValue("worker") != worker {
				return missing
			}
			return h(r)
		})
	}
	on("GET /builds", func(r *Request) Response {
		list := make([]map[string]any, len(builds))
		for i, b := range builds {
			list[i] = maps.Clone(b.fields)
		}
		answer := Page(r, list)
		goOn()
		return answer
	})
	begin := func(source, branch, commit, message string) Response {
		b := start(time.Now().UTC().Truncate(time.Second), source, branch, commit, message)
		builds = append([]*build{b}, builds...)
		return Result(b.fields)
	}
	on("POST /builds", func(r *Request) Response {
		var in struct {
			Branch string
			Commit string `json:"commit_hash"`
		}
		r.Decode(&in)
		if in.Branch == "" && in.Commit == "" {
			return invalid
		}
		for _, b := range builds {
			if m := b.fields["build_trigger_metadata"].(map[string]any); m["branch"] == in.Branch || m["commit_hash"] == in.Commit {
				return begin("api", m["branch"].(string), m["commit_hash"].(string), m["commit_message"].(string))
			}
		}
		return missing
	})
	on("POST /builds/{build}/retry", func(r *Request) Response {
		b := find(r)
		if b == nil {
			return missing
		}
		m := b.fields["build_trigger_metadata"].(map[string]any)
		return begin("api", m["branch"].(string), m["commit_hash"].(string), m["commit_message"].(string))
	})
	on("GET ", func(*Request) Response { return Result(config) })
	on("PATCH ", func(r *Request) Response {
		var in struct {
			Repository map[string]any `json:"git_repository"`
			Previews   *bool          `json:"previews_enabled"`
			Production map[string]any `json:"production_settings"`
			Preview    map[string]any `json:"previews_base_config"`
		}
		r.Decode(&in)
		if in.Repository == nil && in.Previews == nil && in.Production == nil && in.Preview == nil {
			return invalid
		}
		maps.Copy(config["git_repository"].(map[string]any), in.Repository)
		if in.Previews != nil {
			config["previews_enabled"] = *in.Previews
		}
		for key, change := range map[string]map[string]any{"production_settings": in.Production, "previews_base_config": in.Preview} {
			settings := config[key].(map[string]any)
			for name, value := range change {
				if name != "environment_variables" {
					settings[name] = value
					continue
				}
				variables := settings[name].(map[string]any)
				for name, value := range value.(map[string]any) {
					v, ok := value.(map[string]any)
					switch {
					case !ok:
						delete(variables, name)
					case v["is_secret"] == true:
						variables[name] = variable(nil, true)
					default:
						variables[name] = variable(v["value"], false)
					}
				}
			}
		}
		return Result(config)
	})

	s.Handle("GET /accounts/{account}/builds/builds/{build}", func(r *Request) Response {
		b := find(r)
		if b == nil {
			return missing
		}
		answer := Result(b.fields)
		goOn()
		return answer
	})
	// The cursor is the number of the next line.
	s.Handle("GET /accounts/{account}/builds/builds/{build}/logs", func(r *Request) Response {
		b := find(r)
		if b == nil {
			return missing
		}
		const most = 8
		from, _ := strconv.Atoi(r.URL.Query().Get("cursor"))
		to := min(from+most, b.shown, len(b.printed))
		lines := []any{}
		for i := from; i < to; i++ {
			lines = append(lines, []any{b.at.Add(time.Duration(i*2) * time.Second).UnixMilli(), b.printed[i]})
		}
		return Result(map[string]any{"cursor": strconv.Itoa(max(from, to)), "lines": lines, "truncated": false})
	})
	s.Handle("PUT /accounts/{account}/builds/builds/{build}/cancel", func(r *Request) Response {
		b := find(r)
		if b == nil {
			return missing
		}
		if b.fields["status"] == "stopped" {
			return invalid
		}
		stop(b, time.Now().UTC().Truncate(time.Second), "cancelled")
		return Result(map[string]any{"build_uuid": b.fields["build_uuid"], "build_outcome": "cancelled", "stopped_on": b.fields["stopped_on"]})
	})
}
