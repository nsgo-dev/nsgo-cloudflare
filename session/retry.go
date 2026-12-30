package session

import (
	"context"
	"errors"
	"math/rand/v2"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/cloudflare/cloudflare-go/v7/option"
)

const (
	// patience is the longest wait before a request is sent again.
	patience = 10 * time.Second
	// repeats is how often a read is sent again, as the SDK's default is.
	repeats = 2
)

// reads reports whether a request of method changes nothing.
func reads(method string) bool { return method == http.MethodGet || method == http.MethodHead }

// onlyAsks reports whether query, in GraphQL, has nothing in it that could change something.
func onlyAsks(query string) bool { return !strings.Contains(query, "mutation") }

// again calls read, which must change nothing, until it ends otherwise than in a failure that passes, and waits between the attempts as the SDK does.
func again(ctx context.Context, read func() error) error {
	for n := 0; ; n++ {
		err := read()
		if n == repeats || ctx.Err() != nil || !passes(err) {
			return err
		}
		wait := time.Second / 2 << n
		wait -= rand.N(wait / 4)
		if e, ok := AsAPIError(err); ok && e.RetryAfter > 0 {
			wait = e.RetryAfter
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
	}
}

// passes reports whether the same request may well succeed in a moment: a gateway had no answer, the connection broke, or Cloudflare asks for a short wait.
func passes(err error) bool {
	e, ok := AsAPIError(err)
	if !ok {
		_, came := errors.AsType[answered](err)
		return !came && KindOf(err) == KindOffline
	}
	switch e.Status {
	case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return e.RetryAfter <= patience
	case http.StatusTooManyRequests:
		return e.RetryAfter > 0 && e.RetryAfter <= patience
	}
	return false
}

// impatient has the SDK return a refusal that asks for a long wait. It would sleep for as long as Retry-After says, with nothing for the caller to see: Cloudflare blocks a user who sent too many requests for five minutes.
func impatient(r *http.Request, next option.MiddlewareNext) (*http.Response, error) {
	resp, err := next(r)
	if err == nil {
		if h := resp.Header.Get("Retry-After"); h != "" && retryAfter(h) > patience {
			resp.Header.Set("X-Should-Retry", "false")
		}
	}
	return resp, err
}

// retryAfter is how long a Retry-After header asks to wait, in seconds or up to a date.
func retryAfter(header string) time.Duration {
	if header == "" {
		return 0
	}
	if s, err := strconv.ParseFloat(header, 64); err == nil {
		return time.Duration(s * float64(time.Second))
	}
	if at, err := http.ParseTime(header); err == nil {
		return max(0, time.Until(at))
	}
	return 0
}

// Once keeps the SDK from sending a request again. It does so after a conflict, a server error and a lost answer, whatever the request: a second creation then makes a second one or is refused for what the first one did, and a second rotation replaces a secret nobody has seen.
func Once() option.RequestOption { return option.WithMaxRetries(0) }

// Gone is the outcome of a deletion. The SDK sends one again after its answer was lost, so finding nothing to delete is no failure.
func Gone(err error) error {
	if KindOf(err) == KindNotFound {
		return nil
	}
	return err
}
