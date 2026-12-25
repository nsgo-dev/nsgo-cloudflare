package session

import (
	"errors"
	"fmt"
	"net/http"
)

// guarded is client for requests with credentials. Go's own takes X-Auth-Key along to whatever host a redirect names, and Authorization from HTTPS to HTTP: away from where a request was sent, this one drops them, and sends no body, which may hold a secret too. client's CheckRedirect still has its say.
func guarded(client *http.Client) *http.Client {
	c := *client
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if from := via[0].URL; req.URL.Scheme != from.Scheme || req.URL.Host != from.Host {
			if req.Body != nil && req.Body != http.NoBody {
				return fmt.Errorf("the answer sends the request on to %s, which may not have what is in it", req.URL.Host)
			}
			for _, name := range []string{"Authorization", "X-Auth-Email", "X-Auth-Key"} {
				req.Header.Del(name)
			}
		}
		if client.CheckRedirect != nil {
			return client.CheckRedirect(req, via)
		}
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		return nil
	}
	return &c
}
