package session_test

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// moved answers the first request with a redirect to location and any other with an empty result, and keeps what was sent.
func moved(status int, location string, sent *[]*http.Request, bodies *[]string) http.RoundTripper {
	return transport(func(r *http.Request) (*http.Response, error) {
		body := ""
		if r.Body != nil {
			data, _ := io.ReadAll(r.Body)
			body = string(data)
		}
		*sent, *bodies = append(*sent, r), append(*bodies, body)
		answer := &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"success":true,"result":[],"result_info":{"page":1,"total_pages":1}}`)), Request: r}
		if len(*sent) == 1 {
			answer.StatusCode, answer.Body = status, http.NoBody
			answer.Header.Set("Location", location)
		}
		return answer, nil
	})
}

// TestRedirect keeps the credentials with the API: Go's client drops Authorization on the way to another host, but not Cloudflare's own headers, and drops neither on the way from HTTPS to HTTP.
func TestRedirect(t *testing.T) {
	signed := func(r *http.Request) bool {
		return r.Header.Get("Authorization") != "" || r.Header.Get("X-Auth-Key") != "" || r.Header.Get("X-Auth-Email") != ""
	}
	for name, c := range map[string]session.Credentials{"token": {Token: "hush"}, "key": {Email: "a@example.com", Key: "hush"}} {
		for location, keeps := range map[string]bool{"https://files.example.net/x": false, "http://api.cloudflare.com/client/v4/zones": false, "https://api.cloudflare.com/client/v4/zones/": true} {
			for by, send := range map[string]func(*session.Session) error{
				"SDK": func(s *session.Session) error { _, err := s.Accounts(t.Context()); return err },
				"own": func(s *session.Session) error { return s.JSON(t.Context(), "GET", "zones", nil, nil, nil) },
			} {
				var sent []*http.Request
				var bodies []string
				s := session.New(c, session.Config{HTTPClient: &http.Client{Transport: moved(302, location, &sent, &bodies)}})
				if err := send(s); err != nil || len(sent) < 2 {
					t.Fatalf("%s, %s to %s: %d requests, %v", by, name, location, len(sent), err)
				}
				if signed(sent[1]) != keeps {
					t.Errorf("%s, %s to %s: the redirected request is signed: %v", by, name, location, signed(sent[1]))
				}
			}
		}
	}
}

// TestRedirectBody sends no other host what a request holds, which may be a secret to store.
func TestRedirectBody(t *testing.T) {
	put := func(location string) (bodies []string, err error) {
		var sent []*http.Request
		s := session.New(session.Credentials{Token: "hush"}, session.Config{HTTPClient: &http.Client{Transport: moved(307, location, &sent, &bodies)}})
		err = s.JSON(t.Context(), "PUT", "accounts/a/secret", nil, map[string]string{"value": "hush"}, nil)
		return bodies, err
	}
	if bodies, err := put("https://elsewhere.example.net/x"); err == nil || len(bodies) != 1 || !strings.Contains(session.Message(err), "elsewhere.example.net") {
		t.Errorf("another host: %q, %v", bodies, err)
	}
	if bodies, err := put("https://api.cloudflare.com/client/v4/x"); err != nil || len(bodies) != 2 || bodies[1] != bodies[0] {
		t.Errorf("the same host: %q, %v", bodies, err)
	}
}

// TestRedirectAsks leaves the last word to the CheckRedirect of the program's own client, and that client as it is.
func TestRedirectAsks(t *testing.T) {
	var sent []*http.Request
	var bodies []string
	no := errors.New("no redirects")
	own := &http.Client{Transport: moved(302, "https://files.example.net/x", &sent, &bodies), CheckRedirect: func(*http.Request, []*http.Request) error { return no }}
	s := session.New(session.Credentials{Token: "hush"}, session.Config{HTTPClient: own})
	if err := s.JSON(t.Context(), "GET", "zones", nil, nil, nil); !errors.Is(err, no) || len(sent) != 1 {
		t.Errorf("%d requests, %v", len(sent), err)
	}
	if s.HTTPClient() != own {
		t.Error("HTTPClient is another client than the program's")
	}
}
