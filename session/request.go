package session

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"sync"

	segjson "github.com/segmentio/encoding/json"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
)

// maxErrorBody bounds how much of a refused request's answer is read.
const maxErrorBody = 1 << 20

// Do sends a request the SDK has no method for and returns the raw answer, whose body the caller closes. path is relative to the API's base, such as "accounts/ID/ai/run/MODEL"; escape what goes into it with url.PathEscape. A status of 400 or more returns an *APIError. A read, which is a GET without a body, is sent again after a failure that passes.
func (s *Session) Do(ctx context.Context, method, path string, query url.Values, contentType string, body io.Reader) (*http.Response, error) {
	if !reads(method) || body != nil {
		return s.send(ctx, method, path, query, contentType, body)
	}
	var resp *http.Response
	err := again(ctx, func() (err error) {
		resp, err = s.send(ctx, method, path, query, contentType, nil)
		return err
	})
	return resp, err
}

// send is Do sending the request once.
func (s *Session) send(ctx context.Context, method, path string, query url.Values, contentType string, body io.Reader) (*http.Response, error) {
	u := s.baseURL + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return nil, err
	}
	s.sign(req)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := s.exchange(req, s.guarded.Do)
	if err != nil {
		if err = givenUp(ctx, err); resp != nil {
			err = answered{err}
		}
		return nil, err
	}
	if resp.StatusCode >= http.StatusBadRequest {
		defer resp.Body.Close()
		data, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
		var envelope struct {
			Errors []Problem `json:"errors"`
		}
		_ = segjson.Unmarshal(data, &envelope)
		return nil, refusedBy(resp, envelope.Errors)
	}
	return resp, nil
}

// answered is why an answer was no use, as a redirect that is not followed: the connection is well, so asking again brings the same.
type answered struct{ error }

func (e answered) Unwrap() error { return e.error }

// givenUp is err, or why ctx ended when it did. net/http returns the cause the app gave for ending it, which looks like a network that failed; the SDK returns the context's own error, as this does.
func givenUp(ctx context.Context, err error) error { return cmp.Or(ctx.Err(), err) }

// errNoResult keeps an answer that leaves out the thing asked for from passing for one without settings, which the next change would write back over those it has.
var errNoResult = errors.New("Cloudflare's answer cannot be read: it leaves out what was asked for")

// JSON sends in as JSON, nothing when nil, and decodes the envelope's result into out, unless nil. A GET of one thing, a struct or a map, fails when the answer has no result, since what it holds is then not known; a list that is missing is empty. A GET is sent again after a failure that passes, also when the answer broke off.
func (s *Session) JSON(ctx context.Context, method, path string, query url.Values, in, out any) error {
	var data []byte
	if in != nil {
		var err error
		if data, err = segjson.Marshal(in); err != nil {
			return err
		}
	}
	if out == nil {
		return s.ask(ctx, method, path, query, data, reads(method), nil)
	}
	if method == http.MethodGet && single(out) {
		var answer struct {
			sdk.Status
			Result presentResult `json:"result"`
		}
		answer.Result.out = out
		if err := s.ask(ctx, method, path, query, data, reads(method), &answer); err != nil {
			return err
		}
		if !answer.Result.present {
			return errNoResult
		}
		return nil
	}
	answer := struct {
		sdk.Status
		Result any `json:"result"`
	}{Result: out}
	if err := s.ask(ctx, method, path, query, data, reads(method), &answer); err != nil {
		return err
	}
	if raw, ok := out.(*json.RawMessage); ok && bytes.Equal(bytes.TrimSpace(*raw), nullBytes) {
		*raw = nil
	}
	return nil
}

// presentResult decodes a non-null JSON result directly into out and records whether one was present.
type presentResult struct {
	out     any
	present bool
}

func (p *presentResult) UnmarshalJSON(data []byte) error {
	if bytes.Equal(bytes.TrimSpace(data), nullBytes) {
		return nil
	}
	p.present = true
	return segjson.Unmarshal(data, p.out)
}

// ask sends data as JSON, nothing when nil, and reads the answer into out, unless nil; repeat says that the request may be sent again after a failure that passes.
func (s *Session) ask(ctx context.Context, method, path string, query url.Values, data []byte, repeat bool, out any) error {
	once := func() error {
		var body io.Reader
		contentType := ""
		if data != nil {
			body, contentType = bytes.NewReader(data), "application/json"
		}
		resp, err := s.send(ctx, method, path, query, contentType, body)
		if err != nil {
			return err
		}
		if err := Read(resp, out); err != nil {
			return givenUp(ctx, err)
		}
		return nil
	}
	if !repeat {
		return once()
	}
	return again(ctx, once)
}

// statusEnvelope is satisfied by envelopes embedding sdk.Status, enabling single-pass refusal detection in Read.
type statusEnvelope interface {
	Failed() bool
}

const maxPooledNilBody = 1 << 20

var nilBodyPool = sync.Pool{
	New: func() any { return new(bytes.Buffer) },
}

// Read decodes the whole answer of Do into out, unless nil, and closes it. It is for an answer whose envelope says more than JSON returns, and like JSON returns an *APIError for a refusal whatever its status.
func Read(resp *http.Response, out any) error {
	defer resp.Body.Close()
	if cb, ok := resp.Body.(*checkedBody); ok {
		if !cb.unchecked {
			return decodeChecked(cb.data, out)
		}
		return decodeUnchecked(resp, cb.data, out)
	}
	if out == nil {
		buf := nilBodyPool.Get().(*bytes.Buffer)
		buf.Reset()
		if n := resp.ContentLength; n > 0 && n <= maxPooledNilBody {
			buf.Grow(int(n))
		}
		_, err := buf.ReadFrom(resp.Body)
		if err != nil {
			if buf.Cap() <= maxPooledNilBody {
				nilBodyPool.Put(buf)
			}
			err = fmt.Errorf("reading Cloudflare's answer: %w", err)
			if req := resp.Request; req != nil {
				err = &url.Error{Op: req.Method, URL: req.URL.String(), Err: err}
			}
			return err
		}
		data := buf.Bytes()
		err = decodeNil(resp, data)
		if buf.Cap() <= maxPooledNilBody {
			nilBodyPool.Put(buf)
		}
		return err
	}
	data, err := readBody(resp)
	if err != nil {
		err = fmt.Errorf("reading Cloudflare's answer: %w", err)
		if req := resp.Request; req != nil {
			// It broke off, as a connection does before the answer begins.
			err = &url.Error{Op: req.Method, URL: req.URL.String(), Err: err}
		}
		return err
	}
	return decodeUnchecked(resp, data, out)
}

func decodeNil(resp *http.Response, data []byte) error {
	// Some deletions answer with nothing at all.
	if len(data) == 0 {
		return nil
	}
	var e refusalEnvelope
	if err := segjson.Unmarshal(data, &e); err != nil {
		if bytes.HasPrefix(bytes.TrimSpace(data), ltBytes) {
			return errNotJSON
		}
		return fmt.Errorf("reading Cloudflare's answer: %w", err)
	}
	if e.Success != nil && !*e.Success {
		return refusedBy(resp, e.Errors)
	}
	return nil
}

func decodeUnchecked(resp *http.Response, data []byte, out any) error {
	if out == nil {
		return decodeNil(resp, data)
	}
	if st, ok := out.(statusEnvelope); ok {
		err := unmarshalJSON(data, out)
		if err != nil {
			if rerr := refusal(resp, data); rerr != nil {
				return rerr
			}
			if bytes.HasPrefix(bytes.TrimSpace(data), ltBytes) {
				return errNotJSON
			}
			return fmt.Errorf("reading Cloudflare's answer: %w", err)
		}
		if st.Failed() {
			if rerr := refusal(resp, data); rerr != nil {
				return rerr
			}
		}
		return nil
	}
	if err := refusal(resp, data); err != nil {
		return err
	}
	if err := unmarshalJSON(data, out); err != nil {
		if bytes.HasPrefix(bytes.TrimSpace(data), ltBytes) {
			return errNotJSON
		}
		return fmt.Errorf("reading Cloudflare's answer: %w", err)
	}
	return nil
}

func decodeChecked(data []byte, out any) error {
	if len(data) == 0 && out == nil {
		return nil
	}
	if out == nil {
		out = new(refusalEnvelope)
	}
	if err := unmarshalJSON(data, out); err != nil {
		if bytes.HasPrefix(bytes.TrimSpace(data), ltBytes) {
			return errNotJSON
		}
		return fmt.Errorf("reading Cloudflare's answer: %w", err)
	}
	return nil
}

// unmarshalJSON decodes an immutable response body without copying json.RawMessage slices.
func unmarshalJSON(data []byte, out any) error {
	r, err := segjson.Parse(data, out, segjson.DontCopyRawMessage)
	if len(r) != 0 && len(bytes.TrimSpace(r)) != 0 {
		if _, ok := err.(*segjson.SyntaxError); !ok {
			return segjson.Unmarshal(data, out)
		}
	}
	return err
}

// single reports whether out is for one thing, which null is not, where it may be an empty list or no value.
func single(out any) bool {
	kind := reflect.TypeOf(out).Elem().Kind()
	return kind == reflect.Struct || kind == reflect.Map
}

type graphqlRequest struct {
	Query     string         `json:"query"`
	Variables map[string]any `json:"variables"`
}

// GraphQL runs a query of Cloudflare's analytics, which the SDK does not cover, and decodes its data into out. It is sent again after a failure that passes, as a GET is.
func (s *Session) GraphQL(ctx context.Context, query string, variables map[string]any, out any) error {
	data, err := segjson.Marshal(graphqlRequest{Query: query, Variables: variables})
	if err != nil {
		return err
	}
	answer := struct {
		sdk.Status
		Data   any `json:"data"`
		Errors []struct {
			Message string `json:"message"`
			Path    []any  `json:"path"`
			// Extensions.Code is "authz" for a token without the permission as for a zone whose plan lacks the data. Only the latter names the part of the query it refused.
			Extensions struct {
				Code string `json:"code"`
			} `json:"extensions"`
		} `json:"errors"`
	}{Data: out}
	if err := s.ask(ctx, http.MethodPost, "graphql", nil, data, onlyAsks(query), &answer); err != nil {
		return err
	}
	if len(answer.Errors) > 0 {
		first := answer.Errors[0]
		if first.Extensions.Code == "authz" && len(first.Path) == 0 {
			return &APIError{Status: http.StatusForbidden, Problems: []Problem{{Message: first.Message}}}
		}
		return errors.New(first.Message)
	}
	return nil
}
