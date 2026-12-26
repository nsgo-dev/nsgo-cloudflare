package session

import (
	"net/http"
	"net/url"
	"sync"
	"time"
)

// silence is how long a connection may bring nothing before it is asked for a sign of life, and how long that may take.
const silence = 15 * time.Second

// own is the watched copy of http.DefaultTransport that sessions share, with its connections.
var own struct {
	sync.Mutex
	of, watched *http.Transport
}

// ownClient is http.DefaultClient with an eye on its connections. One that a sleep or a change of networks cut off looks alive to HTTP/2, which would send the next requests into it and wait for minutes.
func ownClient() *http.Client {
	t, ok := http.DefaultTransport.(*http.Transport)
	if !ok || http.DefaultClient.Transport != nil {
		return http.DefaultClient
	}
	own.Lock()
	defer own.Unlock()
	if own.of != t {
		own.of, own.watched = t, watched(t, silence)
	}
	c := *http.DefaultClient
	c.Transport = own.watched
	return &c
}

// Transport is what sessions send their requests through by themselves, with proxy in place of the environment's variables, for an app's Config.HTTPClient. A nil proxy goes straight.
func Transport(proxy func(*http.Request) (*url.URL, error)) *http.Transport {
	t, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		t = &http.Transport{ForceAttemptHTTP2: true}
	}
	t = watched(t, silence)
	t.Proxy = proxy
	return t
}

// watched is t giving up connections that are silent for twice after.
func watched(t *http.Transport, after time.Duration) *http.Transport {
	t = t.Clone()
	if t.HTTP2 == nil {
		t.HTTP2 = &http.HTTP2Config{}
	}
	t.HTTP2.SendPingTimeout, t.HTTP2.PingTimeout = after, after
	return t
}
