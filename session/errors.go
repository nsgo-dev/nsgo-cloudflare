package session

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	cloudflare "github.com/cloudflare/cloudflare-go/v7"
)

// Problem is one error Cloudflare gives for a refused request.
type Problem struct {
	Code    int64  `json:"code"`
	Message string `json:"message"`
}

// APIError is a request Cloudflare refused.
type APIError struct {
	Status   int
	Problems []Problem
	// RetryAfter is how long Cloudflare asks to wait before the next request, 0 when it does not say.
	RetryAfter time.Duration
	// RayID names the request in Cloudflare's own logs, for a question to its support.
	RayID string
}

// refusedBy is the error of resp, which gave problems.
func refusedBy(resp *http.Response, problems []Problem) *APIError {
	return &APIError{Status: resp.StatusCode, Problems: problems, RetryAfter: retryAfter(resp.Header.Get("Retry-After")), RayID: resp.Header.Get("Cf-Ray")}
}

func (e *APIError) Error() string {
	var said []string
	for _, p := range e.Problems {
		if p.Message == "" {
			continue
		}
		if p.Code != 0 {
			said = append(said, fmt.Sprintf("%s (%d)", p.Message, p.Code))
		} else {
			said = append(said, p.Message)
		}
	}
	if len(said) == 0 && e.Status < http.StatusBadRequest {
		return "Cloudflare refused the request without a reason"
	}
	if len(said) == 0 {
		return fmt.Sprintf("Cloudflare answered %d %s", e.Status, http.StatusText(e.Status))
	}
	return strings.Join(said, "; ")
}

// AsAPIError finds the refusal in err, whether the SDK or this package reported it.
func AsAPIError(err error) (*APIError, bool) {
	if own, ok := errors.AsType[*APIError](err); ok {
		return own, true
	}
	sdk, ok := errors.AsType[*cloudflare.Error](err)
	if !ok {
		return nil, false
	}
	e := &APIError{Status: sdk.StatusCode}
	if sdk.Response != nil {
		e = refusedBy(sdk.Response, nil)
	}
	for _, p := range sdk.Errors {
		e.Problems = append(e.Problems, Problem{Code: p.Code, Message: p.Message})
	}
	return e, true
}

// Kind is what a failed request means to the user.
type Kind uint8

const (
	// KindOther is a failure whose own message says it best.
	KindOther Kind = iota
	// KindCanceled was given up by the app, and is nothing to show.
	KindCanceled
	// KindOffline never got an answer, or not all of it.
	KindOffline
	// KindSignedOut has credentials Cloudflare does not know or no longer takes. With CodeAuthentication among its problems they may be good, and only lack the permission: some of the API answers that with 401 rather than 403.
	KindSignedOut
	// KindForbidden has credentials without the permission the request needs.
	KindForbidden
	// KindNotFound asked for something that is not there.
	KindNotFound
	// KindRateLimited sent too many requests.
	KindRateLimited
	// KindReadOnly was not sent, since the session is read-only.
	KindReadOnly
)

// CodeAuthentication is the code of Cloudflare's "Authentication error", for credentials it does not take as for those without the permission a request needs.
const CodeAuthentication = 10000

// KindOf classifies err.
func KindOf(err error) Kind {
	if errors.Is(err, context.Canceled) {
		return KindCanceled
	}
	if errors.Is(err, ErrReadOnly) {
		return KindReadOnly
	}
	if e, ok := AsAPIError(err); ok {
		switch e.Status {
		case http.StatusUnauthorized:
			return KindSignedOut
		case http.StatusForbidden:
			return KindForbidden
		case http.StatusNotFound:
			return KindNotFound
		case http.StatusTooManyRequests:
			return KindRateLimited
		case http.StatusBadRequest:
			// Cloudflare answers a malformed token with 400 and code 6003 rather than 401.
			for _, p := range e.Problems {
				if p.Code == 6003 {
					return KindSignedOut
				}
			}
		}
		return KindOther
	}
	if _, ok := errors.AsType[*url.Error](err); ok {
		return KindOffline
	}
	if _, ok := errors.AsType[*net.OpError](err); ok || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, io.ErrUnexpectedEOF) {
		// The answer can stop in its middle, too.
		return KindOffline
	}
	return KindOther
}

// Message is err in a sentence fit to show: what Cloudflare said, without the request the SDK's own text holds.
func Message(err error) string {
	if err == nil {
		return ""
	}
	if e, ok := AsAPIError(err); ok {
		return e.Error()
	}
	if ue, ok := errors.AsType[*url.Error](err); ok {
		return ue.Err.Error()
	}
	return err.Error()
}
