package session

import "github.com/cloudflare/cloudflare-go/v7/option"

// Once keeps the SDK from sending a request again. It does so after a conflict, a server error and a lost answer, whatever the request: a second creation then makes a second one or is refused for what the first one did, and a second rotation replaces a secret nobody has seen.
func Once() option.RequestOption { return option.WithMaxRetries(0) }

// Gone is the outcome of a deletion. The SDK sends one again after its answer was lost, so finding nothing to delete is no failure.
func Gone(err error) error {
	if KindOf(err) == KindNotFound {
		return nil
	}
	return err
}
