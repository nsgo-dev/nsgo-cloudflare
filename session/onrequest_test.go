package session_test

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cloudflare/cloudflare-go/v7/option"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/kv"
	"github.com/nsgo-dev/nsgo-cloudflare/services/pages"
	"github.com/nsgo-dev/nsgo-cloudflare/services/secretsstore"
	"github.com/nsgo-dev/nsgo-cloudflare/services/tokens"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// heard collects what OnRequest gets.
type heard struct {
	mu  sync.Mutex
	all []session.Request
}

func (h *heard) add(r session.Request) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.all = append(h.all, r)
}

// take returns what came since the last call.
func (h *heard) take() []session.Request {
	h.mu.Lock()
	defer h.mu.Unlock()
	defer func() { h.all = nil }()
	return h.all
}

// TestOnRequest hears of every request with its path under the API's base, whoever sent it and however it ended.
func TestOnRequest(t *testing.T) { synctest.Test(t, testOnRequest) }

func testOnRequest(t *testing.T) {
	var h heard
	s := session.New(session.Credentials{Token: cftest.Token}, session.Config{BaseURL: "https://proxy.invalid/hush/v4", OnRequest: h.add, HTTPClient: &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		time.Sleep(20 * time.Millisecond)
		if strings.HasSuffix(r.URL.Path, "/lost") {
			return nil, errors.New("connection reset by peer")
		}
		status := 200
		if strings.HasSuffix(r.URL.Path, "/gone") {
			status = 404
		}
		body := `{"success":true,"result":[]}`
		if status == 404 {
			body = `{"success":false,"errors":[{"code":7003,"message":"No route for that URI"}]}`
		}
		resp := answer(r, status, body)
		resp.Header.Set("CF-Ray", "8f2b3c4d5e6f7a8b-NRT")
		return resp, nil
	})}, Options: []option.RequestOption{option.WithMaxRetries(0)}})
	if _, err := s.Accounts(t.Context()); err != nil {
		t.Fatal(err)
	}
	// What OnRequest is told of a refusal is there for the caller too.
	if err := s.JSON(t.Context(), http.MethodDelete, "zones/a%2Fb/gone", url.Values{"q": {"1"}}, nil, nil); err == nil || !strings.Contains(err.Error(), "No route for that URI (7003)") {
		t.Errorf("the refusal is %v", err)
	}
	_ = s.JSON(t.Context(), http.MethodPost, "lost", nil, nil, nil)
	_ = s.WithToken("short-lived").JSON(t.Context(), http.MethodPut, "assets", nil, nil, nil)
	var got []string
	for _, r := range h.take() {
		got = append(got, fmt.Sprintf("%s %s %d %d %s", r.Method, r.Path, r.Status, r.Code, r.RayID))
		if r.Duration != 20*time.Millisecond {
			t.Errorf("%s %s took %v", r.Method, r.Path, r.Duration)
		}
	}
	const ray = " 8f2b3c4d5e6f7a8b-NRT"
	want := []string{"GET accounts 200 0" + ray, "GET zones 200 0" + ray, "DELETE zones/a%2Fb/gone 404 7003" + ray, "POST lost 0 0 ", "PUT assets 200 0" + ray}
	if !slices.Equal(got, want) {
		t.Errorf("heard %q, want %q", got, want)
	}
}

// TestOnRequestHearsNoSecret sends secrets every way the clients do, by credentials, query and body, and finds none in what OnRequest gets.
func TestOnRequestHearsNoSecret(t *testing.T) {
	const secret = "hush-7f3a"
	fake := cftest.Demo()
	for _, c := range []session.Credentials{{Token: cftest.Token}, {Email: "hush@example.com", Key: cftest.Token}} {
		var h heard
		s := session.New(c, session.Config{BaseURL: "https://cloudflare.invalid/client/v4", HTTPClient: &http.Client{Transport: fake}, OnRequest: h.add})
		ctx, account := t.Context(), cftest.AccountID
		stores, err := secretsstore.NewClient(s).Stores(ctx, account)
		if err != nil || len(stores) == 0 {
			t.Fatal(stores, err)
		}
		spaces, err := kv.NewClient(s).Namespaces(ctx, account)
		if err != nil || len(spaces) == 0 {
			t.Fatal(spaces, err)
		}
		mine, err := tokens.NewClient(s).List(ctx, tokens.User)
		if err != nil || len(mine) == 0 {
			t.Fatal(mine, err)
		}
		h.take()
		rolled := ""
		for name, send := range map[string]func() error{
			"a secret": func() error {
				_, err := secretsstore.NewClient(s).Create(ctx, account, stores[0].ID, secretsstore.Secret{Name: "KEY_" + c.String()[:3], Scopes: []string{"workers"}}, secret)
				return err
			},
			"a value of KV": func() error {
				return kv.NewClient(s).Put(ctx, account, spaces[0].ID, kv.Entry{Key: kv.Key{Name: "greeting"}, Value: []byte(secret)})
			},
			"a token's roll": func() (err error) {
				rolled, err = tokens.NewClient(s).Roll(ctx, tokens.User, mine[0].ID)
				return err
			},
			"a variable of Pages": func() error {
				return pages.NewClient(s).SetVariable(ctx, account, "acme-docs", pages.Production, pages.Variable{Name: "API_KEY", Value: secret, Secret: true})
			},
			"a query": func() error { return s.JSON(ctx, http.MethodGet, "accounts", url.Values{"secret": {secret}}, nil, nil) },
			// The fake refuses these two, which are heard of all the same.
			"an upload's token": func() error {
				_ = s.WithToken(secret).JSON(ctx, http.MethodPost, "pages/assets/upload", nil, secret, nil)
				return nil
			},
			"analytics": func() error {
				_ = s.GraphQL(ctx, "{viewer{x}}", map[string]any{"secret": secret}, new(any))
				return nil
			},
		} {
			if err := send(); err != nil {
				t.Errorf("%s: %v", name, err)
			}
			all := h.take()
			if len(all) == 0 {
				t.Errorf("%s: heard nothing", name)
			}
			said := fmt.Sprintf("%+v", all)
			for _, s := range []string{secret, cftest.Token, "hush@example.com", rolled} {
				if s != "" && strings.Contains(said, s) {
					t.Errorf("%s: %q is in %s", name, s, said)
				}
			}
		}
	}
}
