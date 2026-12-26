package session

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"

	"github.com/cloudflare/cloudflare-go/v7/option"
)

var (
	errNotJSON = errors.New("Cloudflare's answer cannot be read: it is a web page")
	errNothing = errors.New("Cloudflare's answer cannot be read: there is nothing in it")
)

// checked reads an answer before the SDK does, which takes a refusal that came with HTTP 200 for a success, and names Go types in its errors.
func checked(req *http.Request, next option.MiddlewareNext) (*http.Response, error) {
	resp, err := next(req)
	if err != nil {
		return resp, err
	}
	if req.Method == http.MethodGet && req.Header.Get("Accept") != "application/json" && resp.StatusCode < http.StatusBadRequest {
		// A file may be JSON or a web page itself, and too long to hold.
		return resp, nil
	}
	kind, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if kind != "application/json" && kind != "text/html" && kind != "" {
		return resp, nil
	}
	data, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		err = &url.Error{Op: req.Method, URL: req.URL.String(), Err: err}
		if req.Method == http.MethodGet {
			// Without an answer the SDK asks again.
			return nil, err
		}
		return resp, err
	}
	if resp.StatusCode < http.StatusBadRequest {
		if len(data) == 0 && req.Method == http.MethodDelete {
			// Some deletions answer with nothing at all.
			data = []byte(`{"success":true}`)
			resp.Header.Set("Content-Type", "application/json")
		} else if kind == "text/html" {
			return resp, errNotJSON
		} else if string(bytes.TrimSpace(data)) == "null" {
			// The SDK makes no page of it at all, which its callers read from.
			return resp, errNothing
		} else if err := refusal(resp.StatusCode, data); err != nil {
			return resp, err
		}
	}
	resp.Body = io.NopCloser(bytes.NewReader(data))
	return resp, nil
}

// envelope is what the API wraps its answers in.
type envelope struct {
	Success *bool           `json:"success"`
	Errors  []Problem       `json:"errors"`
	Result  json.RawMessage `json:"result"`
}

// refusal is what the envelope data says went wrong though its status says nothing did, nil for any other answer.
func refusal(status int, data []byte) error {
	var e envelope
	if json.Unmarshal(data, &e) != nil || e.Success == nil || *e.Success {
		return nil
	}
	return &APIError{Status: status, Problems: e.Errors}
}
