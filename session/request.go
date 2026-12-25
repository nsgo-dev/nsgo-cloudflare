package session

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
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
	s.credentials.apply(req)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := s.http.Do(req)
	if err != nil {
		return nil, err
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

// JSON sends in as JSON, nothing when nil, and decodes the envelope's result into out, unless nil.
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
	defer resp.Body.Close()
	var envelope struct {
		Success *bool           `json:"success"`
		Errors  []Problem       `json:"errors"`
		Result  json.RawMessage `json:"result"`
	}
	// Some deletions answer with nothing at all.
	if err := json.NewDecoder(resp.Body).Decode(&envelope); err != nil && (err != io.EOF || out != nil) {
		return fmt.Errorf("reading Cloudflare's answer: %w", err)
	}
	if envelope.Success != nil && !*envelope.Success {
		return &APIError{Status: resp.StatusCode, Problems: envelope.Errors}
	}
	if out == nil || len(envelope.Result) == 0 {
		return nil
	}
	return json.Unmarshal(envelope.Result, out)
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
		return fmt.Errorf("reading Cloudflare's answer: %w", err)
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
