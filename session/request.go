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
)

// maxErrorBody bounds how much of a refused request's answer is read.
const maxErrorBody = 1 << 20

// Do sends a request the SDK has no method for and returns the raw answer, whose body the caller closes. path is relative to the API's base, such as "accounts/ID/ai/run/MODEL"; escape what goes into it with url.PathEscape. A status of 400 or more returns an *APIError.
func (s *Session) Do(ctx context.Context, method, path string, query url.Values, contentType string, body io.Reader) (*http.Response, error) {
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
	resp, err := s.guarded.Do(req)
	if err != nil {
		return nil, givenUp(ctx, err)
	}
	if resp.StatusCode >= http.StatusBadRequest {
		defer resp.Body.Close()
		data, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
		var envelope struct {
			Errors []Problem `json:"errors"`
		}
		_ = json.Unmarshal(data, &envelope)
		return nil, &APIError{Status: resp.StatusCode, Problems: envelope.Errors}
	}
	return resp, nil
}

// givenUp is err, or why ctx ended when it did. net/http returns the cause the app gave for ending it, which looks like a network that failed; the SDK returns the context's own error, as this does.
func givenUp(ctx context.Context, err error) error { return cmp.Or(ctx.Err(), err) }

// errNoResult keeps an answer that leaves out the thing asked for from passing for one without settings, which the next change would write back over those it has.
var errNoResult = errors.New("Cloudflare's answer cannot be read: it leaves out what was asked for")

// JSON sends in as JSON, nothing when nil, and decodes the envelope's result into out, unless nil. A GET of one thing, a struct or a map, fails when the answer has no result, since what it holds is then not known; a list that is missing is empty.
func (s *Session) JSON(ctx context.Context, method, path string, query url.Values, in, out any) error {
	var body io.Reader
	contentType := ""
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body, contentType = bytes.NewReader(data), "application/json"
	}
	resp, err := s.Do(ctx, method, path, query, contentType, body)
	if err != nil {
		return err
	}
	if out == nil {
		if err := Read(resp, nil); err != nil {
			return givenUp(ctx, err)
		}
		return nil
	}
	if method == http.MethodGet && single(out) {
		var answer struct {
			Result presentResult `json:"result"`
		}
		answer.Result.out = out
		if err := Read(resp, &answer); err != nil {
			return givenUp(ctx, err)
		}
		if !answer.Result.present {
			return errNoResult
		}
		return nil
	}
	answer := struct {
		Result any `json:"result"`
	}{Result: out}
	if err := Read(resp, &answer); err != nil {
		return givenUp(ctx, err)
	}
	if raw, ok := out.(*json.RawMessage); ok && bytes.Equal(bytes.TrimSpace(*raw), []byte("null")) {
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
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		return nil
	}
	p.present = true
	return json.Unmarshal(data, p.out)
}

// Read decodes the whole answer of Do into out, unless nil, and closes it. It is for an answer whose envelope says more than JSON returns, and like JSON returns an *APIError for a refusal whatever its status.
func Read(resp *http.Response, out any) error {
	defer resp.Body.Close()
	data, err := readBody(resp)
	// Some deletions answer with nothing at all.
	if err == nil && (len(data) > 0 || out != nil) {
		if err := refusal(resp.StatusCode, data); err != nil {
			return err
		}
		if out == nil {
			out = new(refusalEnvelope)
		}
		if err = json.Unmarshal(data, out); err != nil && bytes.HasPrefix(bytes.TrimSpace(data), []byte("<")) {
			return errNotJSON
		}
	}
	if err != nil {
		return fmt.Errorf("reading Cloudflare's answer: %w", err)
	}
	return nil
}

// single reports whether out is for one thing, which null is not, where it may be an empty list or no value.
func single(out any) bool {
	kind := reflect.TypeOf(out).Elem().Kind()
	return kind == reflect.Struct || kind == reflect.Map
}

// GraphQL runs a query of Cloudflare's analytics, which the SDK does not cover, and decodes its data into out.
func (s *Session) GraphQL(ctx context.Context, query string, variables map[string]any, out any) error {
	data, err := json.Marshal(map[string]any{"query": query, "variables": variables})
	if err != nil {
		return err
	}
	resp, err := s.Do(ctx, http.MethodPost, "graphql", nil, "application/json", bytes.NewReader(data))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var answer struct {
		Data   json.RawMessage `json:"data"`
		Errors []struct {
			Message string `json:"message"`
			Path    []any  `json:"path"`
			// Extensions.Code is "authz" for a token without the permission as for a zone whose plan lacks the data. Only the latter names the part of the query it refused.
			Extensions struct {
				Code string `json:"code"`
			} `json:"extensions"`
		} `json:"errors"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&answer); err != nil {
		return fmt.Errorf("reading Cloudflare's answer: %w", givenUp(ctx, err))
	}
	if len(answer.Errors) > 0 {
		first := answer.Errors[0]
		if first.Extensions.Code == "authz" && len(first.Path) == 0 {
			return &APIError{Status: http.StatusForbidden, Problems: []Problem{{Message: first.Message}}}
		}
		return errors.New(first.Message)
	}
	return json.Unmarshal(answer.Data, out)
}
