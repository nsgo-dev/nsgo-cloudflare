package session

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"
)

// TestDeadConnection cuts a connection off without closing it, as a change of networks does: the next request finds that out and goes over another one.
func TestDeadConnection(t *testing.T) {
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"success":true,"result":[{"id":"a","name":"A"}]}`)
	}))
	server.EnableHTTP2 = true
	server.StartTLS()
	defer server.Close()
	var dead atomic.Bool
	base := server.Client().Transport.(*http.Transport).Clone()
	base.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		c, err := new(net.Dialer).DialContext(ctx, network, server.Listener.Addr().String())
		// The connections made after the cut are good ones.
		return &cut{Conn: c, dead: &dead, late: dead.Load()}, err
	}
	s := New(Credentials{Token: "t"}, Config{BaseURL: server.URL, HTTPClient: &http.Client{Transport: watched(base, 100*time.Millisecond)}})
	if err := s.JSON(t.Context(), http.MethodGet, "accounts", nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	dead.Store(true)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := s.JSON(ctx, http.MethodPut, "accounts", nil, nil, nil); KindOf(err) != KindOffline || ctx.Err() != nil {
		t.Fatalf("the request into the dead connection ended with %v", err)
	}
	if err := s.JSON(ctx, http.MethodGet, "accounts", nil, nil, nil); err != nil {
		t.Fatalf("the one after it: %v", err)
	}
}

// cut takes what is written and brings nothing any more once dead.
type cut struct {
	net.Conn
	dead *atomic.Bool
	late bool
}

func (c *cut) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	for err == nil && c.dead.Load() && !c.late {
		n, err = c.Conn.Read(p)
	}
	return n, err
}

func (c *cut) Write(p []byte) (int, error) {
	if c.dead.Load() && !c.late {
		return len(p), nil
	}
	return c.Conn.Write(p)
}

// TestOwnClient keeps what the app set on http.DefaultClient, which a session without a client of its own stands on.
func TestOwnClient(t *testing.T) {
	timeout, transport := http.DefaultClient.Timeout, http.DefaultTransport
	defer func() { http.DefaultClient.Timeout, http.DefaultTransport = timeout, transport }()
	http.DefaultClient.Timeout = 7 * time.Second
	first := New(Credentials{Token: "t"}, Config{}).HTTPClient()
	if first == http.DefaultClient || first.Timeout != 7*time.Second {
		t.Errorf("the timeout is %v", first.Timeout)
	}
	if again := New(Credentials{Token: "t"}, Config{}).HTTPClient(); again.Transport != first.Transport {
		t.Error("two sessions share no connections")
	}
	http.DefaultTransport = &http.Transport{MaxIdleConns: 3}
	if later, ok := New(Credentials{Token: "t"}, Config{}).HTTPClient().Transport.(*http.Transport); !ok || later.MaxIdleConns != 3 {
		t.Error("a transport set later is not used")
	}
}

// TestTransport goes by the proxy it is given, whatever the environment says, and straight without one.
func TestTransport(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://environment.invalid")
	var by []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		by = append(by, r.URL.Host)
		_, _ = io.WriteString(w, `{"success":true,"result":[]}`)
	}))
	defer server.Close()
	u, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		proxy *url.URL
		base  string
	}{{u, "http://cloudflare.invalid/client/v4"}, {nil, server.URL}} {
		transport := Transport(nil)
		if test.proxy != nil {
			transport = Transport(http.ProxyURL(test.proxy))
		}
		s := New(Credentials{Token: "t"}, Config{BaseURL: test.base, HTTPClient: &http.Client{Transport: transport}})
		if err := s.JSON(t.Context(), http.MethodGet, "accounts", nil, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	if len(by) != 2 || by[0] != "cloudflare.invalid" || by[1] != "" {
		t.Fatalf("the requests went by %q", by)
	}
}
