package session

import (
	"net/http"
	"strconv"
	"time"

	"github.com/cloudflare/cloudflare-go/v7/option"
)

// patience is the longest the SDK may wait before it sends a request again.
const patience = 10 * time.Second

// impatient has the SDK return a refusal that asks for a long wait. It would sleep for as long as Retry-After says, with nothing for the caller to see: Cloudflare blocks a user who sent too many requests for five minutes.
func impatient(r *http.Request, next option.MiddlewareNext) (*http.Response, error) {
	resp, err := next(r)
	if err == nil && retryAfter(resp.Header.Get("Retry-After")) > patience {
		resp.Header.Set("X-Should-Retry", "false")
	}
	return resp, err
}

// retryAfter is how long a Retry-After header asks to wait, in seconds or up to a date.
func retryAfter(header string) time.Duration {
	if s, err := strconv.ParseFloat(header, 64); err == nil {
		return time.Duration(s * float64(time.Second))
	}
	if at, err := http.ParseTime(header); err == nil {
		return time.Until(at)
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
