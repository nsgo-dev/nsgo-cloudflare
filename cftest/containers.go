package cftest

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

func init() { services = append(services, containersData) }

// ContainerID is the demo's application of containers that Cloudflare starts, whose newest version is on its way.
const ContainerID = "7c1f1f9e-3f0e-4c0f-9a51-5d2a1c9b7e10"

// tokenPage answers the page of items that r asks for by page_token, all of them when it names no size.
func tokenPage(r *Request, items []map[string]any) Response {
	q := r.URL.Query()
	size, _ := strconv.Atoi(q.Get("per_page"))
	if size <= 0 {
		size = max(len(items), 1)
	}
	start, _ := strconv.Atoi(q.Get("page_token"))
	start = min(start, len(items))
	end := min(start+size, len(items))
	info := map[string]any{"per_page": size}
	if end < len(items) {
		info["next_page_token"] = strconv.Itoa(end)
	}
	return envelope(http.StatusOK, map[string]any{"result": append([]map[string]any{}, items[start:end]...), "result_info": info})
}

// containersData answers the account's container applications and, as registry.cloudflare.com does, the images they run.
func containersData(s *Server) {
	ago := func(d time.Duration) time.Time { return demoTime.Add(-d) }
	const hour, day = time.Hour, 24 * time.Hour
	const registry = imageRegistry
	image := func(ref string) string { return registry + "/" + AccountID + "/" + ref }
	// status is the health of an application; the second count is of instances with a Durable Object, or of those that start for it.
	status := func(summary string, active, others int, second string, problems ...map[string]any) map[string]any {
		health := map[string]any{"errors": append([]map[string]any{}, problems...), "instances": map[string]any{"active": active, second: others}}
		// Cloudflare has no word for one with Durable Objects, except before it first looked.
		if summary != "" {
			health["summary"] = summary
		}
		return health
	}
	problem := func(instance, name, message string, at time.Time) map[string]any {
		return map[string]any{"instance_id": instance, "event": map[string]any{"id": "e-" + instance, "name": name, "message": message, "type": "Error", "time": at, "details": map[string]any{}, "statusChange": map[string]any{}}}
	}
	const sandbox, resizer = "2f6b9a40-8d1c-4b7e-b0a3-6e0d5c4f1a22", "b81d7c55-0a94-4f3d-8f0e-91c2d3e4f533"
	apps := []map[string]any{
		{"id": ContainerID, "account_id": AccountID, "name": "acme-renderer", "scheduling_policy": "default", "created_at": ago(90 * day), "updated_at": ago(20 * time.Minute), "instances": 0, "max_instances": 10, "version": 12, "active_rollout_id": "r-12",
			"configuration": map[string]any{"image": image("renderer:v12"), "instance_type": "standard-1", "environment_variables": []map[string]any{{"name": "LICENSE_KEY", "value": "never-show-this"}}}, "observability": map[string]any{"logs": map[string]any{"enabled": true}}, "health": status("healthy", 3, 1, "assigned")},
		{"id": sandbox, "account_id": AccountID, "name": "acme-sandbox", "scheduling_policy": "durable_object", "created_at": ago(40 * day), "updated_at": ago(6 * day), "instances": 0, "version": 4, "durable_objects": map[string]any{"namespace_id": DurableObjectsID},
			"configuration": map[string]any{"image": image("sandbox:2026-12-01"), "vcpu": 0.5, "memory_mib": 1024, "disk": map[string]any{"size_mb": 4000}}, "health": status("", 5, 2, "starting")},
		{"id": resizer, "account_id": AccountID, "name": "image-resizer", "scheduling_policy": "default", "created_at": ago(12 * day), "updated_at": ago(2 * day), "instances": 0, "max_instances": 5, "version": 2,
			"configuration": map[string]any{"image": image("resizer:v2"), "instance_type": "lite"}, "health": status("unhealthy", 0, 0, "assigned", problem("i-1", "ContainerStarted", "The container exited with code 1 before it listened on port 8080", ago(25*time.Minute)), problem("i-2", "ImagePullError", "The image could not be pulled", ago(2*hour)))},
	}
	instance := func(n int, name, state, location, region string, cpu float64, memory, disk int, img string, started time.Duration) map[string]any {
		i := map[string]any{"id": strings.Repeat(strconv.FormatInt(int64(n), 16), 64)[:64], "application_id": "", "image": img, "status": map[string]any{"state": state, "updated_at": ago(started - time.Minute)},
			"configuration": map[string]any{"vcpu": cpu, "memory": memory, "disk": disk}, "location": map[string]any{"name": location, "region": region}, "started_at": ago(started)}
		if name != "" {
			i["name"] = name
		}
		return i
	}
	failed := instance(5, "render-e", "failed", "fra02", "WEUR", 0.5, 4096, 8000, image("renderer:v12"), 3*hour)
	failed["status"].(map[string]any)["exit_code"] = 137
	instances := map[string][]map[string]any{
		ContainerID: {
			instance(1, "render-a", "running", "nrt07", "APAC", 0.5, 4096, 8000, image("renderer:v12"), 12*time.Minute),
			instance(2, "render-b", "running", "fra02", "WEUR", 0.5, 4096, 8000, image("renderer:v12"), 15*time.Minute),
			instance(3, "render-c", "running", "iad03", "ENAM", 0.5, 4096, 8000, image("renderer:v11"), 5*day),
			instance(4, "", "provisioning", "iad03", "ENAM", 0.5, 4096, 8000, image("renderer:v12"), 2*time.Minute),
			failed,
		},
		sandbox: {instance(6, "lobby", "running", "nrt07", "APAC", 0.5, 1024, 4000, image("sandbox:2026-12-01"), hour)},
	}
	version := func(n int, img, kind string, share int) map[string]any {
		return map[string]any{"version": n, "percentage": share, "configuration": map[string]any{"image": image(img), "instance_type": kind}}
	}
	versions := map[string][]map[string]any{ContainerID: {version(12, "renderer:v12", "standard-1", 75), version(11, "renderer:v11", "standard-1", 25)}, resizer: {version(2, "resizer:v2", "lite", 100)}}
	rollout := func(id string, from, to int, state, why string, step, updated, all int, at time.Duration) map[string]any {
		return map[string]any{"id": id, "description": why, "created_at": ago(at), "last_updated_at": ago(at - 5*time.Minute), "started_at": ago(at), "kind": "full_auto", "strategy": "rolling", "current_version": from, "target_version": to, "status": state,
			"progress": map[string]any{"total_steps": 2, "current_step": step, "updated_instances": updated, "total_instances": all}}
	}
	rollouts := map[string][]map[string]any{ContainerID: {rollout("r-12", 11, 12, "progressing", "Newer fonts", 1, 3, 4, 20*time.Minute), rollout("r-11", 10, 11, "completed", "Progressive update", 2, 4, 4, 5*day), rollout("r-10", 9, 10, "reverted", "Progressive update", 1, 1, 4, 9*day)}}

	const root = "/accounts/{account}/containers"
	s.Handle("GET "+root+"/applications", func(r *Request) Response {
		if r.PathValue("account") != AccountID {
			return tokenPage(r, nil)
		}
		return tokenPage(r, apps)
	})
	on := func(pattern string, do func(r *Request, app map[string]any) Response) {
		method, path, _ := strings.Cut(pattern, " ")
		s.Handle(method+" "+root+"/applications/{app}"+path, func(r *Request) Response {
			i := slices.IndexFunc(apps, func(a map[string]any) bool { return a["id"] == r.PathValue("app") })
			if i < 0 || r.PathValue("account") != AccountID {
				return Refuse(http.StatusNotFound, 1000, "APPLICATION_NOT_FOUND")
			}
			return do(r, apps[i])
		})
	}
	of := func(all map[string][]map[string]any) func(*Request, map[string]any) Response {
		return func(r *Request, app map[string]any) Response { return tokenPage(r, all[app["id"].(string)]) }
	}
	on("GET ", func(_ *Request, app map[string]any) Response { return Result(app) })
	on("PATCH ", func(r *Request, app map[string]any) Response {
		var in struct {
			Limit *int `json:"max_instances"`
		}
		r.Decode(&in)
		if in.Limit == nil || *in.Limit < 0 || app["scheduling_policy"] != "default" {
			return Refuse(http.StatusBadRequest, 1000, "VALIDATE_INPUT")
		}
		app["max_instances"], app["updated_at"] = *in.Limit, time.Now().UTC()
		return Result(app)
	})
	on("GET /instances-v2", of(instances))
	on("GET /versions", of(versions))
	on("GET /rollouts", of(rollouts))

	images := map[string][]string{"renderer": {"v10", "v11", "v12", "sha256:0f3c"}, "sandbox": {"2026-12-01"}, "resizer": {"v1", "v2"}, "empty": {}}
	s.Handle("POST "+root+"/registries/{domain}/credentials", func(r *Request) Response {
		var in struct {
			Minutes     int      `json:"expiration_minutes"`
			Permissions []string `json:"permissions"`
		}
		r.Decode(&in)
		if r.PathValue("domain") != registry {
			return Refuse(http.StatusNotFound, 1000, "IMAGE_REGISTRY_NOT_FOUND")
		}
		if in.Minutes <= 0 || len(in.Permissions) == 0 {
			return Refuse(http.StatusBadRequest, 1000, "VALIDATE_INPUT")
		}
		password := "registry-" + s.ID() + "-" + strings.Join(in.Permissions, "-")
		s.grants["Basic "+base64.StdEncoding.EncodeToString([]byte("v1:"+password))] = "/" + registry + "/v2/"
		return Result(map[string]any{"account_id": r.PathValue("account"), "registry_host": registry, "username": "v1", "password": password})
	})
	may := func(r *Request, what string) bool {
		_, password, _ := r.BasicAuth()
		return strings.Contains(password, "-"+what)
	}
	said := func(status int, code, message string) Response {
		body, _ := json.Marshal(map[string]any{"errors": []map[string]any{{"code": code, "message": message}}})
		return Response{Status: status, ContentType: "application/json", Body: body}
	}
	s.Handle("GET /"+registry+"/v2/_catalog", func(r *Request) Response {
		all := map[string][]string{}
		if r.URL.Query().Get("tags") == "true" {
			for name, tags := range images {
				all[AccountID+"/"+name] = tags
			}
		}
		body, _ := json.Marshal(map[string]any{"repositories": all})
		return Raw("application/json", body)
	})
	s.Handle("DELETE /"+registry+"/v2/{account}/{image}/manifests/{tag}", func(r *Request) Response {
		name, tag := r.PathValue("image"), r.PathValue("tag")
		if !may(r, "push") {
			return said(http.StatusUnauthorized, "UNAUTHORIZED", "authentication required")
		}
		if !slices.Contains(images[name], tag) {
			return said(http.StatusNotFound, "MANIFEST_UNKNOWN", "manifest unknown")
		}
		images[name] = slices.DeleteFunc(slices.Clone(images[name]), func(t string) bool { return t == tag })
		return Response{Status: http.StatusAccepted, ContentType: "application/json"}
	})
	s.Handle("PUT /"+registry+"/v2/gc/layers", func(r *Request) Response {
		if !may(r, "push") {
			return said(http.StatusUnauthorized, "UNAUTHORIZED", "authentication required")
		}
		return Raw("application/json", []byte("{}"))
	})
}
