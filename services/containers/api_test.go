package containers_test

import (
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/containers"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

const (
	account = "/accounts/{account}/containers"
	app     = account + "/applications/{app}"
	catalog = "/registry.cloudflare.com/v2/_catalog"
)

func TestApplications(t *testing.T) {
	c := containers.NewClient(cftest.Demo().Session())
	list, err := c.Applications(t.Context(), cftest.AccountID)
	if err != nil || len(list) != 3 || list[0].Name != "acme-renderer" {
		t.Fatalf("got %+v, %v", list, err)
	}
	a := list[0]
	if a.Policy != containers.Scheduled || a.Running != 4 || a.Limit != 10 || a.Version != 12 || a.Type != "standard-1" || a.Condition != containers.Healthy || !a.Logs || a.Rollout != "r-12" || a.Created.IsZero() || !strings.HasSuffix(a.Image, "/renderer:v12") {
		t.Errorf("the first is %+v", a)
	}
	// Those a Durable Object starts are starting beside the active ones.
	if b := list[1]; b.Policy != containers.ByObject || b.Running != 5 || b.Namespace != cftest.DurableObjectsID || b.CPU != 0.5 || b.Memory != 1<<30 || b.Disk != 4e9 {
		t.Errorf("the second is %+v", b)
	}
	if b := list[2]; b.Condition != containers.Unhealthy || len(b.Problems) != 2 || b.Problems[1].Name != "ImagePullError" || b.Problems[1].Message == "" {
		t.Errorf("the third is %+v", b)
	}
	one, err := c.Application(t.Context(), cftest.AccountID, a.ID)
	if err != nil || one.Name != a.Name || one.Running != a.Running {
		t.Errorf("got %+v, %v", one, err)
	}
}

// TestPages reads what Cloudflare gives in several answers.
func TestPages(t *testing.T) {
	s := cftest.Demo()
	raw := func(result, next string) cftest.Response {
		return cftest.Raw("application/json", []byte(`{"success":true,"errors":[],"messages":[],"result":[`+result+`],"result_info":{"next_page_token":"`+next+`"}}`))
	}
	s.Handle("GET "+app+"/instances-v2", func(r *cftest.Request) cftest.Response {
		if r.URL.Query().Get("page_token") == "two" {
			return raw(`{"id":"b","status":{"state":"stopped","exit_code":0,"updated_at":"2026-01-02T00:00:00Z"}}`, "")
		}
		return raw(`{"id":"a","status":{"state":"running","updated_at":"2026-01-02T00:00:00Z"},"started_at":"2026-01-02T00:00:00Z"}`, "two")
	})
	list, err := containers.NewClient(s.Session()).Instances(t.Context(), cftest.AccountID, "x")
	if err != nil || len(list) != 2 || list[0].ID != "a" || list[0].Exit != nil || list[1].Exit == nil || *list[1].Exit != 0 {
		t.Fatalf("got %+v, %v", list, err)
	}
}

func TestVersionsAndRollouts(t *testing.T) {
	c := containers.NewClient(cftest.Demo().Session())
	versions, err := c.Versions(t.Context(), cftest.AccountID, cftest.ContainerID)
	if err != nil || len(versions) != 2 || versions[0].Number != 12 || versions[0].Share != 75 || !strings.HasSuffix(versions[1].Image, "renderer:v11") {
		t.Errorf("the versions are %+v, %v", versions, err)
	}
	rollouts, err := c.Rollouts(t.Context(), cftest.AccountID, cftest.ContainerID)
	if err != nil || len(rollouts) != 3 {
		t.Fatalf("the rollouts are %+v, %v", rollouts, err)
	}
	if r := rollouts[0]; r.ID != "r-12" || r.From != 11 || r.To != 12 || r.State != "progressing" || r.Updated != 3 || r.Instances != 4 || r.Step != 1 || r.Steps != 2 || r.Description != "Newer fonts" {
		t.Errorf("the first is %+v", r)
	}
}

// TestAllRollouts reads every rollout, which Cloudflare gives at once unless a request says how many.
func TestAllRollouts(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET "+app+"/rollouts", func(r *cftest.Request) cftest.Response {
		all := make([]any, 60)
		for i := range all {
			all[i] = map[string]any{"id": strconv.Itoa(i)}
		}
		if n, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil {
			all = all[:min(n, len(all))]
		}
		return cftest.Result(all)
	})
	if list, err := containers.NewClient(s.Session()).Rollouts(t.Context(), cftest.AccountID, "x"); err != nil || len(list) != 60 {
		t.Errorf("got %d, %v", len(list), err)
	}
}

func TestSetLimit(t *testing.T) {
	s := cftest.Demo()
	c := containers.NewClient(s.Session())
	list, err := c.Applications(t.Context(), cftest.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	if a, err := c.SetLimit(t.Context(), cftest.AccountID, cftest.ContainerID, 25); err != nil || a.Limit != 25 {
		t.Errorf("got %+v, %v", a, err)
	}
	if _, err := c.SetLimit(t.Context(), cftest.AccountID, list[1].ID, 25); err == nil {
		t.Error("an application that Durable Objects start has a limit")
	}
	var body string
	s.Handle("PATCH "+app, func(r *cftest.Request) cftest.Response {
		body = string(r.Body)
		return cftest.Result(map[string]any{"id": "a", "max_instances": 3})
	})
	if _, err := c.SetLimit(t.Context(), cftest.AccountID, "a", 3); err != nil || body != `{"max_instances":3}` {
		t.Errorf("the request was %s, %v", body, err)
	}
}

func TestImages(t *testing.T) {
	s := cftest.Demo()
	c := containers.NewClient(s.Session())
	list, err := c.Images(t.Context(), cftest.AccountID)
	refs := make([]string, len(list))
	for i, one := range list {
		refs[i] = one.Ref()
	}
	// A digest is no tag, and an image without tags is none that runs.
	if want := []string{"renderer:v10", "renderer:v11", "renderer:v12", "resizer:v1", "resizer:v2", "sandbox:2026-12-01"}; err != nil || !slices.Equal(refs, want) {
		t.Fatalf("got %q, %v", refs, err)
	}
	if freed, err := c.DeleteImage(t.Context(), cftest.AccountID, list[0]); err != nil || !freed {
		t.Fatal(freed, err)
	}
	// Trying again after a lost answer finds nothing to delete, and still frees the room.
	if freed, err := c.DeleteImage(t.Context(), cftest.AccountID, list[0]); err != nil || !freed {
		t.Error("the second time", freed, err)
	}
	if n := len(slices.DeleteFunc(s.Requests(), func(r string) bool { return !strings.HasPrefix(r, "PUT /v2/gc/layers") })); n != 2 {
		t.Errorf("the registry freed room %d times", n)
	}
	if left, err := c.Images(t.Context(), cftest.AccountID); err != nil || len(left) != 5 {
		t.Errorf("%d are left, %v", len(left), err)
	}
}

// TestImagePages follows the registry's pages, and never leads the password to another host.
func TestImagePages(t *testing.T) {
	s := cftest.Demo()
	link := `</v2/_catalog?tags=true&last=b>; rel="next"`
	asked := 0
	s.Handle("GET "+catalog, func(r *cftest.Request) cftest.Response {
		asked++
		if r.URL.Query().Get("last") == "b" {
			return cftest.Raw("application/json", []byte(`{"repositories":{"`+cftest.AccountID+`/c/d":["1"]}}`))
		}
		resp := cftest.Raw("application/json", []byte(`{"repositories":{"`+cftest.AccountID+`/b":["2","1"]}}`))
		resp.Header = http.Header{"Link": {link}}
		return resp
	})
	c := containers.NewClient(s.Session())
	list, err := c.Images(t.Context(), cftest.AccountID)
	if want := []containers.Image{{Name: "b", Tag: "1"}, {Name: "b", Tag: "2"}, {Name: "c/d", Tag: "1"}}; err != nil || !slices.Equal(list, want) {
		t.Fatalf("got %+v, %v", list, err)
	}
	// What follows is asked of the registry whatever address the link has, so that the password goes nowhere else. It also sends one without brackets, and may say more in the same header.
	for _, link = range []string{`<https://elsewhere.example/v2/_catalog?last=b>; rel="next"`, "https://registry.cloudflare.com/v2/_catalog?last=b&page_token=x; rel=next", `</v2/_catalog?n=1>; rel="first", </v2/_catalog?last=b>; rel="next"`} {
		asked = 0
		if list, err := c.Images(t.Context(), cftest.AccountID); err != nil || len(list) != 3 || asked != 2 {
			t.Errorf("%s: got %+v with %d requests, %v", link, list, asked, err)
		}
	}
	for _, link = range []string{"nonsense", `</v2/_catalog?last=b>; rel="prev"`} {
		asked = 0
		if list, err := c.Images(t.Context(), cftest.AccountID); err != nil || len(list) != 2 || asked != 1 {
			t.Errorf("%s: got %+v with %d requests, %v", link, list, asked, err)
		}
	}
	// A list that stops in the middle must not pass for a whole one.
	for _, link = range []string{`</v2/_catalog?tags=true>; rel="next"`, `</v2/_catalog?last=a>; rel="next"`} {
		if list, err := c.Images(t.Context(), cftest.AccountID); err == nil {
			t.Errorf("%s: got %+v", link, list)
		}
	}
}

// TestRegistryRefusal tells what the registry said, and does not take the user's own credentials for refused.
func TestRegistryRefusal(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET "+catalog, func(*cftest.Request) cftest.Response {
		return cftest.Response{Status: http.StatusUnauthorized, ContentType: "application/json", Body: []byte(`{"errors":[{"code":"UNAUTHORIZED","message":"authentication required"}]}`)}
	})
	_, err := containers.NewClient(s.Session()).Images(t.Context(), cftest.AccountID)
	if session.KindOf(err) != session.KindForbidden || session.Message(err) != "authentication required" {
		t.Errorf("got %v", err)
	}
}

// TestReadOnly keeps the registry out of a session that may change nothing, since its requests would not pass through the session.
func TestReadOnly(t *testing.T) {
	s := cftest.Demo()
	c := containers.NewClient(session.New(session.Credentials{Token: cftest.Token}, session.Config{BaseURL: "https://cloudflare.invalid/client/v4", HTTPClient: &http.Client{Transport: s}, ReadOnly: true}))
	if _, err := c.DeleteImage(t.Context(), cftest.AccountID, containers.Image{Name: "renderer", Tag: "v10"}); !errors.Is(err, session.ErrReadOnly) {
		t.Errorf("got %v", err)
	}
	if len(s.Requests()) != 0 {
		t.Errorf("sent %q", s.Requests())
	}
}

// TestEmptyAnswers takes null and missing fields for nothing.
func TestEmptyAnswers(t *testing.T) {
	s := cftest.Demo()
	null := func(*cftest.Request) cftest.Response { return cftest.Result(nil) }
	bare := func(*cftest.Request) cftest.Response {
		return cftest.Result([]any{map[string]any{"id": "a", "health": nil, "configuration": nil, "status": nil, "location": nil, "progress": nil}})
	}
	c := containers.NewClient(s.Session())
	for name, h := range map[string]cftest.Handler{"null": null, "bare": bare} {
		for _, path := range []string{"", "/{app}/instances-v2", "/{app}/versions", "/{app}/rollouts"} {
			s.Handle("GET "+account+"/applications"+path, h)
		}
		s.Handle("GET "+catalog, func(*cftest.Request) cftest.Response { return cftest.Raw("application/json", []byte("null")) })
		_, a := c.Applications(t.Context(), cftest.AccountID)
		_, b := c.Instances(t.Context(), cftest.AccountID, "a")
		_, d := c.Versions(t.Context(), cftest.AccountID, "a")
		_, e := c.Rollouts(t.Context(), cftest.AccountID, "a")
		_, f := c.Images(t.Context(), cftest.AccountID)
		if err := errors.Join(a, b, d, e, f); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}
