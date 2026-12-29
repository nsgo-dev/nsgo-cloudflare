package session

import (
	"bytes"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"

	"github.com/cloudflare/cloudflare-go/v7/option"
	segjson "github.com/segmentio/encoding/json"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
)

var (
	errNotJSON = errors.New("Cloudflare's answer cannot be read: it is a web page")
	errNothing = errors.New("Cloudflare's answer cannot be read: there is nothing in it")
	nullBytes  = []byte("null")
	ltBytes    = []byte("<")
)

// mediaType extracts the lowercase MIME type, avoiding mime.ParseMediaType map allocation for common API headers.
func mediaType(v string) string {
	switch v {
	case "", "application/json", "text/html":
		return v
	case "application/json; charset=utf-8", "application/json;charset=utf-8", "application/json; charset=UTF-8", "application/json;charset=UTF-8":
		return "application/json"
	case "text/html; charset=utf-8", "text/html;charset=utf-8", "text/html; charset=UTF-8", "text/html;charset=UTF-8":
		return "text/html"
	}
	kind, _, _ := mime.ParseMediaType(v)
	return kind
}

// checked reads an answer before the SDK does, which takes a refusal that came with HTTP 200 for a success, and names Go types in its errors.
func checked(req *http.Request, next option.MiddlewareNext) (*http.Response, error) {
	deferRefusal := false
	if _, ok := req.Header[sdk.DeferRefusalHeader]; ok {
		delete(req.Header, sdk.DeferRefusalHeader)
		deferRefusal = true
	}
	resp, err := next(req)
	if err != nil {
		return resp, err
	}
	if req.Method == http.MethodGet && req.Header.Get("Accept") != "application/json" && resp.StatusCode < http.StatusBadRequest {
		// A file may be JSON or a web page itself, and too long to hold.
		return resp, nil
	}
	kind := mediaType(resp.Header.Get("Content-Type"))
	if kind != "application/json" && kind != "text/html" && kind != "" {
		return resp, nil
	}
	data, err := readBody(resp)
	_ = resp.Body.Close()
	if err != nil {
		err = &url.Error{Op: req.Method, URL: req.URL.String(), Err: err}
		if req.Method == http.MethodGet {
			// Without an answer the SDK asks again.
			return nil, err
		}
		return resp, err
	}
	unchecked := false
	if resp.StatusCode < http.StatusBadRequest {
		if len(data) == 0 && req.Method == http.MethodDelete {
			// Some deletions answer with nothing at all.
			data = []byte(`{"success":true}`)
			resp.Header.Set("Content-Type", "application/json")
		} else if kind == "text/html" {
			return resp, errNotJSON
		} else if bytes.Equal(bytes.TrimSpace(data), nullBytes) {
			// The SDK makes no page of it at all, which its callers read from.
			return resp, errNothing
		} else if deferRefusal {
			unchecked = true
		} else if err := refusal(resp, data); err != nil {
			return resp, err
		}
	}
	resp.Body = &checkedBody{Reader: bytes.NewReader(data), data: data, unchecked: unchecked}
	resp.ContentLength = int64(len(data))
	return resp, nil
}

// checkedBody holds a response body already read and checked by checked, so session.Read can decode it without copying or re-checking.
type checkedBody struct {
	*bytes.Reader
	data      []byte
	unchecked bool
}

func (checkedBody) Close() error { return nil }

// maxPrealloc caps upfront buffer allocation from Content-Length against bogus headers.
const maxPrealloc = 64 << 20

// readBody reads resp.Body, sizing the buffer from ContentLength when known to avoid repeated slice growth.
func readBody(resp *http.Response) ([]byte, error) {
	if n := resp.ContentLength; n > 0 && n <= maxPrealloc {
		buf := make([]byte, 0, n+1)
		for {
			if len(buf) == cap(buf) {
				buf = append(buf, 0)[:len(buf)]
			}
			read, err := resp.Body.Read(buf[len(buf):cap(buf)])
			buf = buf[:len(buf)+read]
			if err != nil {
				if err == io.EOF {
					return buf, nil
				}
				return buf, err
			}
		}
	}
	return io.ReadAll(resp.Body)
}

// refusalEnvelope omits Result so error inspection avoids copying the payload.
type refusalEnvelope struct {
	Success *bool     `json:"success"`
	Errors  []Problem `json:"errors"`
}

// refusal is what the envelope data of resp says went wrong though its status says nothing did, nil for any other answer.
func refusal(resp *http.Response, data []byte) error {
	var probe struct {
		Success *bool `json:"success"`
	}
	if segjson.Unmarshal(data, &probe) != nil || probe.Success == nil || *probe.Success {
		return nil
	}
	var e refusalEnvelope
	if segjson.Unmarshal(data, &e) != nil {
		return nil
	}
	return refusedBy(resp, e.Errors)
}
