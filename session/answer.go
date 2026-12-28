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
	nullBytes  = []byte("null")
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
		} else if err := refusal(resp, data); err != nil {
			return resp, err
		}
	}
	resp.Body = io.NopCloser(bytes.NewReader(data))
	resp.ContentLength = int64(len(data))
	return resp, nil
}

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
	if !maybeRefusal(data) {
		return nil
	}
	var e refusalEnvelope
	if json.Unmarshal(data, &e) != nil || e.Success == nil || *e.Success {
		return nil
	}
	return refusedBy(resp, e.Errors)
}

// maybeRefusal reports whether data could be a JSON object with a top-level "success": false field.
// It returns true on any escaped top-level key or unexpected syntax so json.Unmarshal remains authoritative.
func maybeRefusal(data []byte) bool {
	i := skipWS(data, 0)
	if i >= len(data) || data[i] != '{' {
		return false
	}
	i = skipWS(data, i+1)
	if i < len(data) && data[i] == '}' {
		return false
	}
	for i < len(data) {
		if data[i] != '"' {
			return true
		}
		keyStart := i + 1
		i++
		escaped := false
		for i < len(data) && data[i] != '"' {
			if data[i] == '\\' {
				escaped = true
				i += 2
				continue
			}
			i++
		}
		if i >= len(data) {
			return true
		}
		keyEnd := i
		i = skipWS(data, i+1)
		if i >= len(data) || data[i] != ':' {
			return true
		}
		i = skipWS(data, i+1)
		if i >= len(data) {
			return true
		}
		if escaped {
			return true
		}
		if keyEnd-keyStart == len("success") && equalFoldASCIIBytes(data[keyStart:keyEnd], "success") && data[i] == 'f' {
			return true
		}
		var ok bool
		i, ok = skipJSONValue(data, i)
		if !ok {
			return true
		}
		i = skipWS(data, i)
		if i >= len(data) {
			return true
		}
		if data[i] == ',' {
			i = skipWS(data, i+1)
			continue
		}
		if data[i] == '}' {
			return false
		}
		return true
	}
	return true
}

func skipWS(data []byte, i int) int {
	for i < len(data) {
		switch data[i] {
		case ' ', '\t', '\n', '\r':
			i++
		default:
			return i
		}
	}
	return i
}

func skipJSONString(data []byte, i int) (int, bool) {
	i++
	for i < len(data) {
		off := bytes.IndexByte(data[i:], '"')
		if off < 0 {
			return 0, false
		}
		end := i + off
		bs := 0
		for j := end - 1; j >= i && data[j] == '\\'; j-- {
			bs++
		}
		if bs&1 == 0 {
			return end + 1, true
		}
		i = end + 1
	}
	return 0, false
}

func skipJSONValue(data []byte, i int) (int, bool) {
	if i >= len(data) {
		return 0, false
	}
	switch data[i] {
	case '"':
		return skipJSONString(data, i)
	case '{', '[':
		depth := 1
		i++
		for i < len(data) && depth > 0 {
			switch data[i] {
			case '"':
				var ok bool
				i, ok = skipJSONString(data, i)
				if !ok {
					return 0, false
				}
			case '{', '[':
				depth++
				i++
			case '}', ']':
				depth--
				i++
			default:
				i++
			}
		}
		if depth != 0 {
			return 0, false
		}
		return i, true
	default:
		start := i
		for i < len(data) {
			switch data[i] {
			case ',', '}', ']', ' ', '\t', '\n', '\r':
				return i, i > start
			}
			i++
		}
		return i, i > start
	}
}

func equalFoldASCIIBytes(b []byte, lower string) bool {
	if len(b) != len(lower) {
		return false
	}
	for i := range b {
		c := b[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != lower[i] {
			return false
		}
	}
	return true
}
