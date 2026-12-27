// Package late holds back answers of cftest's server, for tests of what a view does with one that arrives after something else did.
package late

import (
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Server is a cftest.Server some of whose answers wait.
type Server struct {
	*cftest.Server
	mu   sync.Mutex
	held []*Answer
	// passed are the requests whose answers wait for nothing.
	passed []*Answer
}

// New returns s with nothing held back.
func New(s *cftest.Server) *Server { return &Server{Server: s} }

// Answer is one that waits. The server has done what the request asked, and the answer is of that time.
type Answer struct {
	method, suffix string
	every, body    bool
	once           sync.Once
	given, free    chan struct{}
}

// Hold holds back the answer to the next request of method whose path ends in suffix.
func (s *Server) Hold(method, suffix string) *Answer {
	return s.hold(&Answer{method: method, suffix: suffix})
}

// HoldEvery is Hold for all such requests until Arrive, for a view that may make one of its own first.
func (s *Server) HoldEvery(method, suffix string) *Answer {
	return s.hold(&Answer{method: method, suffix: suffix, every: true})
}

// Pass lets through the answers to all requests of method whose path ends in suffix, whatever else is held back.
func (s *Server) Pass(method, suffix string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.passed = append(s.passed, &Answer{method: method, suffix: suffix})
}

// HoldBody is Hold for an answer that is all there but its reading: giving its request up comes too late, and it succeeds. Its kind of JSON is one that the session leaves for the SDK to read, which last looks at whether the request goes on before that.
func (s *Server) HoldBody(method, suffix string) *Answer {
	return s.hold(&Answer{method: method, suffix: suffix, body: true})
}

func (s *Server) hold(a *Answer) *Answer {
	a.given, a.free = make(chan struct{}), make(chan struct{})
	s.mu.Lock()
	defer s.mu.Unlock()
	s.held = append(s.held, a)
	return a
}

// Given waits until the server has answered, and nothing but the arrival is missing.
func (a *Answer) Given() { <-a.given }

// Arrive lets the answer through.
func (a *Answer) Arrive() { close(a.free) }

func (s *Server) take(r *http.Request) *Answer {
	s.mu.Lock()
	defer s.mu.Unlock()
	// One for all requests ends with Arrive, and what is held back after it counts again.
	s.held = slices.DeleteFunc(s.held, func(a *Answer) bool {
		select {
		case <-a.free:
			return a.every
		default:
			return false
		}
	})
	is := func(a *Answer) bool { return a.method == r.Method && strings.HasSuffix(r.URL.Path, a.suffix) }
	i := slices.IndexFunc(s.held, is)
	if i < 0 || slices.ContainsFunc(s.passed, is) {
		return nil
	}
	a := s.held[i]
	if !a.every {
		s.held = slices.Delete(s.held, i, i+1)
	}
	return a
}

// RoundTrip implements http.RoundTripper. A request given up while its answer waits ends as one over a network does.
func (s *Server) RoundTrip(r *http.Request) (*http.Response, error) {
	a := s.take(r)
	resp, err := s.Server.RoundTrip(r)
	if a == nil {
		return resp, err
	}
	if a.body && err == nil {
		resp.Header.Set("Content-Type", "application/late+json")
		resp.Body = &body{ReadCloser: resp.Body, answer: a}
		return resp, nil
	}
	a.once.Do(func() { close(a.given) })
	select {
	case <-a.free:
		return resp, err
	case <-r.Context().Done():
		return nil, r.Context().Err()
	}
}

// body waits when it is first read, whatever became of the request.
type body struct {
	io.ReadCloser
	answer *Answer
}

func (b *body) Read(p []byte) (int, error) {
	b.answer.once.Do(func() { close(b.answer.given) })
	<-b.answer.free
	return b.ReadCloser.Read(p)
}

// Session is the server's, with its answers as late as they are.
func (s *Server) Session() *session.Session {
	return session.New(session.Credentials{Token: cftest.Token}, session.Config{BaseURL: "https://cloudflare.invalid/client/v4", HTTPClient: &http.Client{Transport: s}})
}
