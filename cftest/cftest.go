// Package cftest answers Cloudflare's API in the process, from data in memory. Tests of views use it instead of the network, and an app can show a demo with it: every write changes the data, so what a view creates shows up in its list.
package cftest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// AccountID and ZoneID name the account and the first zone Demo has.
const (
	AccountID = "023e105f4ecef8ad9ca31a8372d0c353"
	ZoneID    = "372e67954025e0ba6aaa6d586b9e0b59"
	// Token is what Session signs in with.
	Token = "demo-token"
)

// Handler answers a request. Return Result, Page, Raw or Refuse.
type Handler func(r *Request) Response

// Request is what a Handler sees: the request, its body already read, and the path's wildcards.
type Request struct {
	*http.Request
	Body []byte
}

// Decode reads the JSON body into v; what does not fit is left zero, as a fake has no one to complain to.
func (r *Request) Decode(v any) { _ = json.Unmarshal(r.Body, v) }

// Response is what a Handler answers.
type Response struct {
	Status      int
	ContentType string
	Header      http.Header
	Body        []byte
}

// Result answers v in the API's envelope.
func Result(v any) Response { return envelope(http.StatusOK, map[string]any{"result": v}) }

// Page answers the page of items that r asks for by page and per_page, or by cursor.
func Page[T any](r *Request, items []T) Response {
	q := r.URL.Query()
	size, _ := strconv.Atoi(q.Get("per_page"))
	if size == 0 {
		size, _ = strconv.Atoi(q.Get("limit"))
	}
	if size <= 0 {
		size = 100
	}
	page, _ := strconv.Atoi(q.Get("page"))
	page = max(page, 1)
	start := (page - 1) * size
	if c, err := strconv.Atoi(q.Get("cursor")); err == nil {
		start = c
	}
	start = min(start, len(items))
	end := min(start+size, len(items))
	info := map[string]any{"page": page, "per_page": size, "count": end - start, "total_count": len(items), "total_pages": (len(items) + size - 1) / size}
	if end < len(items) {
		info["cursor"] = strconv.Itoa(end)
	}
	return envelope(http.StatusOK, map[string]any{"result": append([]T{}, items[start:end]...), "result_info": info})
}

// Raw answers body as it is, as for a file.
func Raw(contentType string, body []byte) Response {
	return Response{Status: http.StatusOK, ContentType: contentType, Body: body}
}

// Refuse answers an error of Cloudflare's with its code and message.
func Refuse(status, code int, message string) Response {
	return envelope(status, map[string]any{"success": false, "result": nil, "errors": []map[string]any{{"code": code, "message": message}}})
}

func envelope(status int, fields map[string]any) Response {
	all := map[string]any{"success": true, "errors": []any{}, "messages": []any{}}
	for k, v := range fields {
		all[k] = v
	}
	body, err := json.Marshal(all)
	if err != nil {
		panic(fmt.Sprintf("cftest: %v", err))
	}
	return Response{Status: status, ContentType: "application/json", Body: body}
}

// Server is a fake of the API. Its handlers run one at a time, so they share data without locks of their own, and none may call Handle, HandleGraphQL or Requests, or send a request through Session, which all wait for it to end.
type Server struct {
	mu       sync.Mutex
	mux      *http.ServeMux
	override map[string]override
	requests []string
	datasets []dataset
	// grants are the tokens given out for uploads, each good only for the paths that begin with the one it is kept with.
	grants map[string]string
	// zoneName is the name of a zone, for the answers of other services that hold it.
	zoneName func(id string) string
	// queue finds a queue of an account by its ID or its name, for the answers of other services that send to one.
	queue func(account, of string) (id, name string)
	// connectorLogs opens the log of a tunnel's connector, at an address with a token of the tunnel's.
	connectorLogs func(tunnelID, connectorID string) (stream, error)
	// events are what the products stored in Workers Observability, by its names for their datasets.
	events map[string]func() []map[string]any
	// secrets are those in the Secrets Store, which holds the provider keys of the AI gateways.
	secrets *[]map[string]any
	next    int
}

// override is what answers a pattern now, with its wildcards as its own pattern calls them.
type override struct {
	h         Handler
	wildcards [][]string
}

// wildcards are a pattern's {name} and {name...}.
var wildcards = regexp.MustCompile(`\{(\w+)(\.{3})?\}`)

// New returns a server that knows no path. Handle adds them; Demo returns one with every service's data.
func New() *Server {
	return &Server{mux: http.NewServeMux(), override: map[string]override{}, grants: map[string]string{}, events: map[string]func() []map[string]any{}}
}

// base is where the fake's sessions send requests; nothing listens there.
const base = "https://cloudflare.invalid/client/v4"

// imageRegistry is where the images of containers are, which Session reaches as it does the API.
const imageRegistry = "registry.cloudflare.com"

// Handle answers pattern, a method and a path in net/http's form relative to the API's base, such as "GET /zones/{zone}/dns_records". Handling a pattern again, whatever its wildcards are called, replaces what answered it, so a test changes one answer of Demo's.
func (s *Server) Handle(pattern string, h Handler) {
	s.mu.Lock()
	defer s.mu.Unlock()
	names := wildcards.FindAllStringSubmatch(pattern, -1)
	key := wildcards.ReplaceAllString(pattern, "{$2}")
	_, known := s.override[key]
	s.override[key] = override{h, names}
	if known {
		return
	}
	method, path, ok := strings.Cut(pattern, " ")
	if !ok {
		panic("cftest: a pattern is a method and a path: " + pattern)
	}
	s.mux.HandleFunc(method+" /client/v4"+path, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		now := s.override[key]
		values := make([]string, len(names))
		for i, name := range names {
			values[i] = r.PathValue(name[1])
		}
		for i, name := range now.wildcards {
			r.SetPathValue(name[1], values[i])
		}
		resp := now.h(&Request{Request: r, Body: body})
		for k, v := range resp.Header {
			w.Header()[k] = v
		}
		w.Header().Set("Content-Type", resp.ContentType)
		w.WriteHeader(resp.Status)
		_, _ = w.Write(resp.Body)
	})
}

// Pattern is what Handle was given for a request to path, relative to the API's base, without its method: the path with a wildcard for each ID and name in it. It is empty for one the server has no answer for.
func (s *Server) Pattern(method, path string) string {
	r, err := http.NewRequest(method, base+"/"+path, nil)
	if err != nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, pattern := s.mux.Handler(r)
	_, pattern, _ = strings.Cut(pattern, "/client/v4/")
	return pattern
}

// Fail has pattern, in Handle's form, answer resp, such as Refuse's, until restore puts back what answered before with all its data. A test sees with it what happens after a failure, as when the user tries again. "POST /graphql" is every analytics query.
func (s *Server) Fail(pattern string, resp Response) (restore func()) {
	key := wildcards.ReplaceAllString(pattern, "{$2}")
	s.mu.Lock()
	before, known := s.override[key]
	s.mu.Unlock()
	if !known {
		before.h = func(r *Request) Response { return unknown(r.Request) }
	}
	s.Handle(pattern, func(*Request) Response { return resp })
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.override[key] = before
	}
}

// unknown answers a path that nothing handles.
func unknown(r *http.Request) Response {
	return Refuse(http.StatusNotFound, 7003, "cftest has no answer for "+r.Method+" "+r.URL.Path)
}

// dataset is a GraphQL dataset with what answers the queries of it.
type dataset struct {
	name string
	h    Handler
}

// HandleGraphQL answers the queries to POST /graphql that name dataset, or one that starts with it, such as "httpRequests1" for the hourly and the daily groups. Every analytics view asks at that one address, so its handler is the server's own.
func (s *Server) HandleGraphQL(name string, h Handler) {
	s.mu.Lock()
	first := s.datasets == nil
	s.datasets = append([]dataset{{name, h}}, s.datasets...)
	s.mu.Unlock()
	if !first {
		return
	}
	s.Handle("POST /graphql", func(r *Request) Response {
		for _, d := range s.datasets {
			if bytes.Contains(r.Body, []byte(d.name)) {
				return d.h(r)
			}
		}
		return Raw("application/json", []byte(`{"data":null,"errors":[{"message":"cftest has no answer for this query"}]}`))
	})
}

// ID returns a new 32-digit ID, the same ones in the same order each run.
func (s *Server) ID() string {
	s.next++
	return fmt.Sprintf("%032x", 0xc10d0000+s.next)
}

// Requests are the requests so far, as "METHOD /path?query", for a test to check what a view sent.
func (s *Server) Requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.requests)
}

// RoundTrip implements http.RoundTripper.
func (s *Server) RoundTrip(r *http.Request) (*http.Response, error) {
	if err := r.Context().Err(); err != nil {
		return nil, err
	}
	body := []byte{}
	if r.Body != nil {
		var err error
		if body, err = io.ReadAll(r.Body); err != nil {
			return nil, err
		}
		_ = r.Body.Close()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = append(s.requests, r.Method+" "+strings.TrimPrefix(r.URL.RequestURI(), "/client/v4"))
	in := r.Clone(r.Context())
	in.Body = io.NopCloser(bytes.NewReader(body))
	if in.URL.Host == imageRegistry {
		// It is a host of its own; its patterns begin with its name.
		in.URL.Path, in.URL.RawPath = "/client/v4/"+imageRegistry+in.URL.Path, ""
	}
	w := &recorder{header: http.Header{"Cf-Ray": {fmt.Sprintf("%016x-NRT", 0x8c10d00000000000+uint64(len(s.requests)))}}}
	refuse := func(resp Response) {
		w.header.Set("Content-Type", resp.ContentType)
		w.status = resp.Status
		w.body.Write(resp.Body)
	}
	// A signed URL is its own credential, as R2's downloads are, and what another host has is open to all, as a picture at imagedelivery.net is: "GET /open/imagedelivery.net/{path...}" answers it.
	signed := strings.HasPrefix(r.URL.Path, "/client/v4/signed/")
	if !strings.HasPrefix(in.URL.Path, "/client/v4/") {
		in.URL, signed = in.URL.JoinPath(), true
		in.URL.Path, in.URL.RawPath = "/client/v4/open/"+r.URL.Host+r.URL.Path, "/client/v4/open/"+r.URL.Host+r.URL.EscapedPath()
	}
	grant := s.grants[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
	granted := grant != "" && strings.HasPrefix(strings.TrimPrefix(in.URL.Path, "/client/v4"), grant)
	if _, pattern := s.mux.Handler(in); !signed && !granted && r.Header.Get("Authorization") != "Bearer "+Token && r.Header.Get("X-Auth-Key") != Token {
		refuse(Refuse(http.StatusUnauthorized, 10000, "Authentication error"))
	} else if p := r.URL.EscapedPath(); path.Clean(p) != strings.TrimSuffix(p, "/") {
		// The mux would answer with where the tidied path is, which hides an ID left out or a name not escaped. Slashes within a name are escaped by then.
		refuse(Refuse(http.StatusNotFound, 7003, "Could not route to "+p+", perhaps your object identifier is invalid?"))
	} else if pattern == "" {
		refuse(unknown(r))
	} else {
		s.mux.ServeHTTP(w, in)
	}
	return &http.Response{Status: fmt.Sprintf("%d %s", w.status, http.StatusText(w.status)), StatusCode: w.status, Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
		Header: w.header, Body: io.NopCloser(bytes.NewReader(w.body.Bytes())), ContentLength: int64(w.body.Len()), Request: r}, nil
}

// Session returns a session whose requests s answers. Others that send them through s with another token than Token are refused.
func (s *Server) Session() *session.Session {
	return session.New(session.Credentials{Token: Token}, session.Config{BaseURL: base, HTTPClient: &http.Client{Transport: s}})
}

// recorder keeps a handler's answer. httptest has one, but would link its server into an app that shows the demo.
type recorder struct {
	header http.Header
	body   bytes.Buffer
	status int
}

func (w *recorder) Header() http.Header { return w.header }

func (w *recorder) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}

func (w *recorder) Write(p []byte) (int, error) {
	w.WriteHeader(http.StatusOK)
	return w.body.Write(p)
}
