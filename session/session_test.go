package session_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

type transport func(r *http.Request) (*http.Response, error)

func (t transport) RoundTrip(r *http.Request) (*http.Response, error) { return t(r) }

// answering returns a session whose every request gets status and body, and the last of those requests.
// Pages after the first are empty.
func answering(c session.Credentials, status int, body string) (*session.Session, **http.Request) {
	last := new(*http.Request)
	return session.New(c, session.Config{HTTPClient: &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		*last = r
		if p := r.URL.Query().Get("page"); p != "" && p != "1" && status == 200 {
			body = `{"success":true,"result":[]}`
		}
		return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})}}), last
}

func TestCredentials(t *testing.T) {
	const ok = `{"success":true,"errors":[],"result":[{"id":"a","name":"A"}],"result_info":{"page":1,"total_pages":1}}`
	token, last := answering(session.Credentials{Token: " t0k \n"}, 200, ok)
	key, lastKey := answering(session.Credentials{Email: "a@example.com", Key: "k3y"}, 200, ok)
	for name, send := range map[string]func(*session.Session) error{
		"SDK": func(s *session.Session) error { _, err := s.Accounts(t.Context()); return err },
		"own": func(s *session.Session) error { return s.JSON(t.Context(), "GET", "accounts", nil, nil, nil) },
	} {
		if err := send(token); err != nil {
			t.Fatal(name, err)
		}
		if h := (*last).Header; h.Get("Authorization") != "Bearer t0k" || h.Get("X-Auth-Key") != "" {
			t.Errorf("%s with a token sent %q, %q", name, h.Get("Authorization"), h.Get("X-Auth-Key"))
		}
		if err := send(key); err != nil {
			t.Fatal(name, err)
		}
		if h := (*lastKey).Header; h.Get("Authorization") != "" || h.Get("X-Auth-Key") != "k3y" || h.Get("X-Auth-Email") != "a@example.com" {
			t.Errorf("%s with a key sent %v", name, h)
		}
	}
	if (session.Credentials{Email: "a@example.com"}).Valid() {
		t.Error("an email alone is no credential")
	}
}

func TestAllStops(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	endless := &counter{at: func(n int) {
		if n == 3 {
			cancel()
		}
	}}
	if got, err := session.All(ctx, endless); !errors.Is(err, context.Canceled) || got != nil || endless.n != 3 {
		t.Fatalf("All = %v, %v after %d", got, err, endless.n)
	}
}

// counter is a list without an end.
type counter struct {
	n  int
	at func(n int)
}

func (c *counter) Next() bool   { c.n++; c.at(c.n); return true }
func (c *counter) Current() int { return c.n }
func (c *counter) Err() error   { return nil }

func TestErrors(t *testing.T) {
	for _, c := range []struct {
		status  int
		body    string
		kind    session.Kind
		message string
	}{
		{401, `{"success":false,"errors":[{"code":10000,"message":"Authentication error"}]}`, session.KindSignedOut, "Authentication error (10000)"},
		{400, `{"success":false,"errors":[{"code":6003,"message":"Invalid request headers"}]}`, session.KindSignedOut, "Invalid request headers (6003)"},
		{403, `{"success":false,"errors":[{"code":9109,"message":"Unauthorized to access requested resource"}]}`, session.KindForbidden, "Unauthorized to access requested resource (9109)"},
		{404, `<html>`, session.KindNotFound, "Cloudflare answered 404 Not Found"},
		{400, `{"success":false,"errors":[{"code":1004,"message":"DNS validation error"},{"message":"and more"}]}`, session.KindOther, "DNS validation error (1004); and more"},
		{200, `{"success":false,"errors":[{"code":7,"message":"No"}]}`, session.KindOther, "No (7)"},
	} {
		s, _ := answering(session.Credentials{Token: "hush"}, c.status, c.body)
		err := s.JSON(t.Context(), "GET", "zones", nil, nil, nil)
		if session.KindOf(err) != c.kind || session.Message(err) != c.message {
			t.Errorf("%d %s: kind %d, %q", c.status, c.body, session.KindOf(err), session.Message(err))
		}
		if c.status == 200 {
			continue
		}
		if _, err := s.Accounts(t.Context()); session.KindOf(err) != c.kind || strings.Contains(session.Message(err), "hush") {
			t.Errorf("the SDK's %d: kind %d, %q", c.status, session.KindOf(err), session.Message(err))
		}
	}
	offline := &url.Error{Op: "Get", URL: "https://api.cloudflare.com/x", Err: errors.New("no route to host")}
	if session.KindOf(offline) != session.KindOffline || session.Message(offline) != "no route to host" {
		t.Errorf("offline: %d %q", session.KindOf(offline), session.Message(offline))
	}
	if session.KindOf(&url.Error{Op: "Get", Err: context.Canceled}) != session.KindCanceled {
		t.Error("a request given up is not canceled")
	}
}

// TestNoContent takes an answer of nothing for done, as some deletions give, unless something was to be read from it.
func TestNoContent(t *testing.T) {
	s, _ := answering(session.Credentials{Token: "hush"}, 204, "")
	if err := s.JSON(t.Context(), "DELETE", "zones/z1/rulesets/r1", nil, nil, nil); err != nil {
		t.Error(err)
	}
	var out map[string]any
	if err := s.JSON(t.Context(), "GET", "zones/z1", nil, nil, &out); err == nil {
		t.Error("nothing was taken for an answer")
	}
	if s, _ = answering(session.Credentials{Token: "hush"}, 200, `{"success":`); s.JSON(t.Context(), "DELETE", "zones/z1/rulesets/r1", nil, nil, nil) == nil {
		t.Error("half an answer was taken for one")
	}
}

func TestGraphQL(t *testing.T) {
	s, _ := answering(session.Credentials{Token: "t"}, 200, `{"data":{"n":3},"errors":null}`)
	var out struct{ N int }
	if err := s.GraphQL(t.Context(), "{n}", nil, &out); err != nil || out.N != 3 {
		t.Fatal(out, err)
	}
	s, _ = answering(session.Credentials{Token: "t"}, 200, `{"data":null,"errors":[{"message":"unknown field"}]}`)
	if err := s.GraphQL(t.Context(), "{x}", nil, &out); err == nil || err.Error() != "unknown field" {
		t.Fatal(err)
	}
	// Cloudflare answers both with 200 and "authz": the token's lack of a permission, and the plan's of the data.
	for path, want := range map[string]session.Kind{`null`: session.KindForbidden, `["viewer","zones",0,"firewallEventsAdaptiveGroups"]`: session.KindOther} {
		s, _ = answering(session.Credentials{Token: "t"}, 200, `{"data":null,"errors":[{"message":"no","path":`+path+`,"extensions":{"code":"authz"}}]}`)
		if err := s.GraphQL(t.Context(), "{x}", nil, &out); session.KindOf(err) != want || session.Message(err) != "no" {
			t.Errorf("path %s: kind %d, %v", path, session.KindOf(err), err)
		}
	}
}

// A token for zones alone lists no account.
func TestAccountsOfZones(t *testing.T) {
	s := session.New(session.Credentials{Token: "t"}, session.Config{HTTPClient: &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		body := `{"success":true,"result":[],"result_info":{"page":1,"total_pages":1}}`
		if strings.HasSuffix(r.URL.Path, "/zones") && r.URL.Query().Get("page") != "2" {
			body = `{"success":true,"result":[{"id":"1","account":{"id":"b","name":"Beta"}},{"id":"2","account":{"id":"a","name":"Alpha"}},{"id":"3","account":{"id":"b","name":"Beta"}}],"result_info":{"page":1,"total_pages":1}}`
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})}})
	got, err := s.Accounts(t.Context())
	if err != nil || len(got) != 2 || got[0].Name != "Alpha" || got[1].Name != "Beta" {
		t.Fatalf("Accounts = %v, %v", got, err)
	}
}
