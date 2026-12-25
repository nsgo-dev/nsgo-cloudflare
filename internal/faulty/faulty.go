// Package faulty has cftest's server fail as a network, a proxy or Cloudflare itself does, for tests of what a view shows then.
package faulty

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"

	"github.com/cloudflare/cloudflare-go/v7/option"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Fault answers r in place of the server. ask has the server do what r says, for a fault that comes after that.
type Fault func(r *http.Request, ask func() (*http.Response, error)) (*http.Response, error)

// Match says which requests a fault is for.
type Match func(r *http.Request) bool

// Server is a cftest.Server that fails where it is told to.
type Server struct {
	*cftest.Server
	mu    sync.Mutex
	rules []*Rule
}

// Rule is a fault in force.
type Rule struct {
	s     *Server
	match Match
	fault Fault
	// left is how many more requests fail, negative for all.
	left, hits int
}

// New returns s with nothing wrong.
func New(s *cftest.Server) *Server { return &Server{Server: s} }

// Fail has f answer the requests of match from now on, before the rules made earlier.
func (s *Server) Fail(match Match, f Fault) *Rule { return s.fail(match, f, -1) }

// FailNext has f answer the next request of match alone.
func (s *Server) FailNext(match Match, f Fault) *Rule { return s.fail(match, f, 1) }

func (s *Server) fail(match Match, f Fault, times int) *Rule {
	r := &Rule{s: s, match: match, fault: f, left: times}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rules = slices.Insert(s.rules, 0, r)
	return r
}

// Stop ends the fault.
func (r *Rule) Stop() {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	r.left = 0
}

// Hits is how many requests failed so far.
func (r *Rule) Hits() int {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	return r.hits
}

func (s *Server) fault(req *http.Request) Fault {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.rules {
		if r.left != 0 && r.match(req) {
			r.left--
			r.hits++
			return r.fault
		}
	}
	return nil
}

// RoundTrip implements http.RoundTripper.
func (s *Server) RoundTrip(r *http.Request) (*http.Response, error) {
	f := s.fault(r)
	if f == nil {
		return s.Server.RoundTrip(r)
	}
	return f(r, func() (*http.Response, error) { return s.Server.RoundTrip(r) })
}

// Session is the server's. options are the SDK's, such as WithMaxRetries(0) for a test that need not wait for the second and third attempt.
func (s *Server) Session(options ...option.RequestOption) *session.Session {
	return session.New(session.Credentials{Token: cftest.Token}, session.Config{BaseURL: "https://cloudflare.invalid/client/v4", HTTPClient: &http.Client{Transport: s}, Options: options})
}

// Every matches every request but the one for the accounts, without which a console shows nothing.
func Every(r *http.Request) bool { return !strings.HasSuffix(r.URL.Path, "/v4/accounts") }

// Reads matches what only reads, analytics included.
func Reads(r *http.Request) bool {
	return Every(r) && (r.Method == http.MethodGet || strings.HasSuffix(r.URL.Path, "/graphql"))
}

// Writes matches the rest.
func Writes(r *http.Request) bool { return Every(r) && !Reads(r) }

// At matches the requests of method whose path ends in suffix.
func At(method, suffix string) Match {
	return func(r *http.Request) bool { return r.Method == method && strings.HasSuffix(r.URL.Path, suffix) }
}

func respond(r *http.Request, status int, contentType string, body io.Reader) *http.Response {
	return &http.Response{Status: fmt.Sprintf("%d %s", status, http.StatusText(status)), StatusCode: status, Proto: "HTTP/2.0", ProtoMajor: 2,
		Header: http.Header{"Content-Type": {contentType}}, Body: io.NopCloser(body), ContentLength: -1, Request: r}
}

// Answer answers status with body, without the server learning of the request.
func Answer(status int, contentType, body string) Fault {
	return func(r *http.Request, _ func() (*http.Response, error)) (*http.Response, error) {
		return respond(r, status, contentType, strings.NewReader(body)), nil
	}
}

// Refused is an error of Cloudflare's.
func Refused(status, code int, message string) Fault {
	return Answer(status, "application/json", string(cftest.Refuse(status, code, message).Body))
}

// RetryAfter is f telling to wait seconds.
func RetryAfter(f Fault, seconds string) Fault {
	return func(r *http.Request, ask func() (*http.Response, error)) (*http.Response, error) {
		resp, err := f(r, ask)
		if err == nil {
			resp.Header.Set("Retry-After", seconds)
		}
		return resp, err
	}
}

// Silent never answers; the request ends when the app gives it up.
func Silent(r *http.Request, _ func() (*http.Response, error)) (*http.Response, error) {
	<-r.Context().Done()
	return nil, r.Context().Err()
}

// Unreachable has no network.
func Unreachable(*http.Request, func() (*http.Response, error)) (*http.Response, error) {
	return nil, &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("network is unreachable")}
}

// broken gives its bytes and then breaks off.
type broken struct{ io.Reader }

func (b broken) Read(p []byte) (int, error) {
	n, err := b.Reader.Read(p)
	if err == io.EOF {
		err = io.ErrUnexpectedEOF
	}
	return n, err
}

// Broken loses the connection in the middle of the answer, after the server did what was asked.
func Broken(_ *http.Request, ask func() (*http.Response, error)) (*http.Response, error) {
	return half(ask, func(b []byte) io.Reader { return broken{bytes.NewReader(b)} })
}

// Truncated ends the answer in its middle as if it were whole, as a proxy may.
func Truncated(_ *http.Request, ask func() (*http.Response, error)) (*http.Response, error) {
	return half(ask, func(b []byte) io.Reader { return bytes.NewReader(b) })
}

func half(ask func() (*http.Response, error), body func([]byte) io.Reader) (*http.Response, error) {
	resp, err := ask()
	if err != nil {
		return nil, err
	}
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	resp.Body, resp.ContentLength = io.NopCloser(body(data[:len(data)/2])), -1
	resp.Header.Del("Content-Length")
	return resp, nil
}

// Lost has the server do what was asked and loses its whole answer.
func Lost(_ *http.Request, ask func() (*http.Response, error)) (*http.Response, error) {
	if _, err := ask(); err != nil {
		return nil, err
	}
	return nil, io.ErrUnexpectedEOF
}

// Rewritten changes the server's JSON answer, as decoded, on its way.
func Rewritten(change func(answer map[string]any)) Fault {
	return func(_ *http.Request, ask func() (*http.Response, error)) (*http.Response, error) {
		resp, err := ask()
		if err != nil {
			return nil, err
		}
		data, err := io.ReadAll(resp.Body)
		if err != nil {
			return nil, err
		}
		var answer map[string]any
		if json.Unmarshal(data, &answer) == nil && answer != nil {
			change(answer)
			if data, err = json.Marshal(answer); err != nil {
				return nil, err
			}
		}
		resp.Body, resp.ContentLength = io.NopCloser(bytes.NewReader(data)), int64(len(data))
		resp.Header.Del("Content-Length")
		return resp, nil
	}
}

// NoResult leaves the result out of the envelope, and NullResult has it null.
var (
	NoResult   = Rewritten(func(a map[string]any) { delete(a, "result"); delete(a, "data") })
	NullResult = Rewritten(func(a map[string]any) {
		for _, k := range []string{"result", "data"} {
			if _, ok := a[k]; ok {
				a[k] = nil
			}
		}
	})
)

// NullLists has null for every list within the result, as Go's encoder writes an empty one, and for every object within its items when objects is set.
func NullLists(objects bool) Fault {
	var within func(v any) any
	within = func(v any) any {
		switch v := v.(type) {
		case []any:
			return nil
		case map[string]any:
			if objects {
				return nil
			}
			for k, inner := range v {
				v[k] = within(inner)
			}
		}
		return v
	}
	return Rewritten(func(a map[string]any) {
		fields := func(v any) {
			if m, ok := v.(map[string]any); ok {
				for k, inner := range m {
					m[k] = within(inner)
				}
			}
		}
		if list, ok := a["result"].([]any); ok {
			for _, item := range list {
				fields(item)
			}
			return
		}
		fields(a["result"])
	})
}

// NullFields has null for every field of the result, and of its items, but what names it.
var NullFields = Rewritten(func(a map[string]any) {
	fields := func(v any) {
		if m, ok := v.(map[string]any); ok {
			for k := range m {
				if !slices.Contains([]string{"id", "name", "uuid", "title", "sitekey", "queue_id", "queue_name", "tag", "result", "items"}, k) {
					m[k] = nil
				}
			}
		}
	}
	if list, ok := a["result"].([]any); ok {
		for _, item := range list {
			fields(item)
		}
		return
	}
	fields(a["result"])
})
