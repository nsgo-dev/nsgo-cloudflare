package cftest

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
)

// workersPreviews answers for the previews of the scripts that exist: acme-api has one for each of a few branches.
func workersPreviews(s *Server, subdomain string, exists func(script string) bool) {
	const script = "acme-api"
	type preview struct {
		fields      map[string]any
		deployments []map[string]any
	}
	branch := func(name string, age time.Duration, deployments int, tags ...string) *preview {
		slug := strings.NewReplacer("/", "-", "_", "-").Replace(name)
		at := demoTime.Add(-age)
		p := &preview{fields: map[string]any{"id": s.ID(), "name": name, "slug": slug, "created_on": at.Add(-time.Duration(deployments) * 5 * time.Hour), "updated_on": at, "deployed_on": at, "logpush": false, "observability": map[string]any{"enabled": true, "head_sampling_rate": 1}, "tags": append([]string{}, tags...), "tail_consumers": []any{},
			"urls": []string{"https://" + slug + "-" + script + "." + subdomain + ".workers.dev"}}}
		if deployments == 0 {
			p.fields["deployed_on"] = nil
		}
		for i := range deployments {
			id := s.uuid()
			p.deployments = append(p.deployments, map[string]any{"id": id, "number": deployments - i, "created_on": at.Add(-time.Duration(i) * 5 * time.Hour), "author_email": "ada@example.com", "author_id": "5f1c2d3e", "source": "wrangler", "startup_time_ms": 9,
				"urls": []string{fmt.Sprintf("https://%s-%s.%s.workers.dev", id[:8], script, subdomain)}})
		}
		return p
	}
	previews := []*preview{branch("feature/orders-by-cursor", 2*time.Hour, 4, "orders"), branch("fix/burst-limit", 27*time.Hour, 2), branch("upgrade_runtime", 9*24*time.Hour, 0)}
	on := func(pattern string, h func(r *Request, p *preview) Response) {
		method, path, _ := strings.Cut(pattern, " ")
		s.Handle(method+" /accounts/{account}/workers/workers/{script}/previews"+path, func(r *Request) Response {
			i := slices.IndexFunc(previews, func(p *preview) bool {
				return r.PathValue("script") == script && slices.Contains([]any{p.fields["id"], p.fields["slug"], p.fields["name"]}, any(r.PathValue("preview")))
			})
			switch {
			case r.PathValue("account") != AccountID || !exists(r.PathValue("script")):
				return Refuse(http.StatusNotFound, 10007, "This Worker does not exist on your account.")
			case i < 0 && path != "":
				return Refuse(http.StatusNotFound, 10025, "This Preview does not exist.")
			case i < 0:
				return h(r, nil)
			}
			return h(r, previews[i])
		})
	}
	on("GET ", func(r *Request, _ *preview) Response {
		all := []map[string]any{}
		for _, p := range previews {
			if r.PathValue("script") == script {
				all = append(all, p.fields)
			}
		}
		return Page(r, all)
	})
	on("GET /{preview}/deployments", func(r *Request, p *preview) Response { return Page(r, append([]map[string]any{}, p.deployments...)) })
	on("DELETE /{preview}", func(_ *Request, p *preview) Response {
		previews = slices.DeleteFunc(previews, func(o *preview) bool { return o == p })
		return Result(nil)
	})
}
