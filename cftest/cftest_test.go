package cftest_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func TestSession(t *testing.T) {
	s := cftest.Demo()
	accounts, err := s.Session().Accounts(t.Context())
	if err != nil || len(accounts) != 2 || accounts[0].Name != "Acme Labs" {
		t.Fatalf("Accounts = %v, %v", accounts, err)
	}
	if err := s.Session().JSON(t.Context(), "GET", "nowhere", nil, nil, nil); session.KindOf(err) != session.KindNotFound {
		t.Fatalf("a path no one handles answers %v", err)
	}
}

// TestHandleAgain replaces an answer whatever the pattern calls its wildcards.
func TestHandleAgain(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET /zones/{id}/dns_records", func(r *cftest.Request) cftest.Response { return cftest.Result(r.PathValue("id")) })
	s.Handle("GET /accounts/{gateway}/ai-gateway/gateways/{account}", func(r *cftest.Request) cftest.Response {
		return cftest.Result(r.PathValue("gateway") + " " + r.PathValue("account"))
	})
	for path, want := range map[string]string{"zones/z/dns_records": "z", "accounts/a/ai-gateway/gateways/g": "a g"} {
		var got string
		if err := s.Session().JSON(t.Context(), "GET", path, nil, nil, &got); err != nil || got != want {
			t.Errorf("%s answers %q, %v", path, got, err)
		}
	}
	// A name of its own for the rest of a path is one wildcard too.
	s.Handle("POST /accounts/{account}/ai/run/{rest...}", func(r *cftest.Request) cftest.Response { return cftest.Result(r.PathValue("rest")) })
	var got string
	if err := s.Session().JSON(t.Context(), "POST", "accounts/a/ai/run/@cf/x/y", nil, json.RawMessage("{}"), &got); err != nil || got != "@cf/x/y" {
		t.Errorf("answers %q, %v", got, err)
	}
}

// TestFail refuses until told otherwise, and then answers as before.
func TestFail(t *testing.T) {
	const path = "/zones/" + cftest.ZoneID + "/dns_records"
	s := cftest.Demo()
	ask := func(method, path string) (status int, body string) {
		t.Helper()
		resp, err := s.Session().Do(t.Context(), method, strings.TrimPrefix(path, "/"), nil, "", nil)
		if err != nil {
			e, ok := session.AsAPIError(err)
			if !ok {
				t.Fatal(err)
			}
			return e.Status, e.Error()
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	_, whole := ask("GET", path)
	resp := cftest.Refuse(http.StatusTooManyRequests, 10429, "Please wait")
	resp.Header = http.Header{"Retry-After": {"300"}}
	// Its wildcards may have other names than Demo's, which count again afterwards.
	restore := s.Fail("GET /zones/{website}/dns_records", resp)
	if status, said := ask("GET", path); status != http.StatusTooManyRequests || said != "Please wait (10429)" {
		t.Errorf("while it fails: %d %s", status, said)
	}
	restore()
	if status, now := ask("GET", path); status != http.StatusOK || now != whole {
		t.Errorf("afterwards: %d %s", status, now)
	}

	s.Fail("GET /elsewhere", cftest.Refuse(http.StatusForbidden, 1, "No"))()
	if status, said := ask("GET", "/elsewhere"); status != http.StatusNotFound || !strings.Contains(said, "no answer for GET") {
		t.Errorf("a path nobody handles: %d %s", status, said)
	}
}

// TestPath refuses what Cloudflare does not route, which net/http would tidy up: a client that leaves an ID out, or an escape, has to fail here too.
func TestPath(t *testing.T) {
	s := cftest.Demo()
	for _, path := range []string{"/accounts/" + cftest.AccountID + "/r2/buckets", "accounts/" + cftest.AccountID + "//r2/buckets", "accounts//r2/buckets", "accounts/x/../" + cftest.AccountID + "/r2/buckets"} {
		if err := s.Session().JSON(t.Context(), "GET", path, nil, nil, nil); session.KindOf(err) != session.KindNotFound {
			t.Errorf("%s answers %v", path, err)
		}
	}
}

// TestRefusals turns down what Cloudflare's API description does not let through, so that a client that sends it fails here first.
func TestRefusals(t *testing.T) {
	account := "accounts/" + cftest.AccountID
	domain := func(hostname string, enabled bool) map[string]any {
		return map[string]any{"hostname": hostname, "service": "auth", "zone_id": cftest.ZoneID, "zone_name": "example.com", "enabled": enabled, "previews_enabled": false}
	}
	s := cftest.Demo()
	for _, c := range []struct {
		name, method, path string
		body               any
	}{
		{"a D1 name with a space", http.MethodPost, "/d1/database", map[string]any{"name": "my reports"}},
		{"an unknown D1 jurisdiction", http.MethodPost, "/d1/database", map[string]any{"name": "reports", "jurisdiction": "uk"}},
		{"an unknown D1 location", http.MethodPost, "/d1/database", map[string]any{"name": "archive", "primary_location_hint": "sam"}},
		{"a Pages name with capitals", http.MethodPost, "/pages/projects", map[string]any{"name": "Acme", "production_branch": "main"}},
		{"a Pages domain without a dot", http.MethodPost, "/pages/projects/acme-docs/domains", map[string]any{"name": "localhost"}},
		{"a page of 26 Pages domains", http.MethodGet, "/pages/projects/acme-docs/domains?per_page=26", nil},
		{"a domain that serves nothing", http.MethodPut, "/workers/domains", domain("off.example.com", false)},
		{"a reserved workflow instance", http.MethodPost, "/workflows/order-fulfilment/instances", map[string]any{"instance_id": "cf_" + strings.Repeat("0a", 32)}},
	} {
		path, query, _ := strings.Cut(c.path, "?")
		q, _ := url.ParseQuery(query)
		if err := s.Session().JSON(t.Context(), c.method, account+path, q, c.body, nil); err == nil || session.KindOf(err) != session.KindOther {
			t.Errorf("%s answers %v", c.name, err)
		}
	}
	// The code tells a hostname of another Worker from one with DNS records of its own.
	err := s.Session().JSON(t.Context(), http.MethodPut, account+"/workers/domains", nil, domain("api.example.com", true), nil)
	if e, ok := session.AsAPIError(err); !ok || e.Status != http.StatusConflict || len(e.Problems) != 1 || e.Problems[0].Code != 100116 {
		t.Errorf("another Worker's domain answers %v", err)
	}
}

// TestExportStatus answers a D1 export that still runs with 202, and one that is done with 200.
func TestExportStatus(t *testing.T) {
	s, ctx := cftest.Demo().Session(), t.Context()
	path := "accounts/" + cftest.AccountID + "/d1/database"
	var list []struct{ UUID string }
	if err := s.JSON(ctx, http.MethodGet, path, nil, nil, &list); err != nil || len(list) == 0 {
		t.Fatalf("databases = %v, %v", list, err)
	}
	bookmark := ""
	for _, want := range []int{http.StatusAccepted, http.StatusOK} {
		body, err := json.Marshal(map[string]string{"output_format": "polling", "current_bookmark": bookmark})
		if err != nil {
			t.Fatal(err)
		}
		resp, err := s.Do(ctx, http.MethodPost, path+"/"+list[0].UUID+"/export", nil, "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		var answer struct {
			Result struct {
				Bookmark string `json:"at_bookmark"`
			}
		}
		err = json.NewDecoder(resp.Body).Decode(&answer)
		resp.Body.Close()
		if err != nil || resp.StatusCode != want {
			t.Fatalf("an export answers %d, %v; want %d", resp.StatusCode, err, want)
		}
		bookmark = answer.Result.Bookmark
	}
}
