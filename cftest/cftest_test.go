package cftest_test

import (
	"encoding/json"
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

// TestPath refuses what Cloudflare does not route, which net/http would tidy up: a client that leaves an ID out, or an escape, has to fail here too.
func TestPath(t *testing.T) {
	s := cftest.Demo()
	for _, path := range []string{"/accounts/" + cftest.AccountID + "/r2/buckets", "accounts/" + cftest.AccountID + "//r2/buckets", "accounts//r2/buckets", "accounts/x/../" + cftest.AccountID + "/r2/buckets"} {
		if err := s.Session().JSON(t.Context(), "GET", path, nil, nil, nil); session.KindOf(err) != session.KindNotFound {
			t.Errorf("%s answers %v", path, err)
		}
	}
}
