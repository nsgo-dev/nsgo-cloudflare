package session_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	cloudflare "github.com/cloudflare/cloudflare-go/v7"
	"github.com/cloudflare/cloudflare-go/v7/accounts"

	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// failing returns a session whose first request ends as fail has it and whose later ones succeed, and the count of them.
func failing(config session.Config, fail func(r *http.Request) (*http.Response, error)) (*session.Session, *int) {
	sent := new(int)
	config.HTTPClient = &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		if *sent++; *sent == 1 {
			return fail(r)
		}
		return answer(r, 200, `{"success":true,"data":{"id":"a"},"result":{"id":"a"}}`), nil
	})}
	return session.New(session.Credentials{Token: "t"}, config), sent
}

// refusing answers status, and the header Retry-After unless empty.
func refusing(status int, after string) func(r *http.Request) (*http.Response, error) {
	return func(r *http.Request) (*http.Response, error) {
		resp := answer(r, status, `{"success":false,"errors":[{"code":1,"message":"No"}]}`)
		if after != "" {
			resp.Header.Set("Retry-After", after)
		}
		return resp, nil
	}
}

// TestReadsAgain sends what reads again after a failure that passes, and nothing else.
func TestReadsAgain(t *testing.T) {
	type thing struct{ ID string }
	calls := map[string]func(ctx context.Context, s *session.Session) error{
		"Do": func(ctx context.Context, s *session.Session) error {
			resp, err := s.Do(ctx, http.MethodGet, "x", nil, "", nil)
			if err == nil {
				err = resp.Body.Close()
			}
			return err
		},
		"JSON": func(ctx context.Context, s *session.Session) error {
			return s.JSON(ctx, http.MethodGet, "x", nil, nil, &thing{})
		},
		"GraphQL": func(ctx context.Context, s *session.Session) error {
			return s.GraphQL(ctx, "{viewer{id}}", nil, &thing{})
		},
		"mutation": func(ctx context.Context, s *session.Session) error {
			return s.GraphQL(ctx, "mutation{x}", nil, &thing{})
		},
		"POST": func(ctx context.Context, s *session.Session) error {
			return s.JSON(ctx, http.MethodPost, "x", nil, thing{}, &thing{})
		},
		"DELETE": func(ctx context.Context, s *session.Session) error {
			return s.JSON(ctx, http.MethodDelete, "x", nil, nil, nil)
		},
		"PUT": func(ctx context.Context, s *session.Session) error {
			_, err := s.Do(ctx, http.MethodPut, "x", nil, "text/plain", strings.NewReader("v"))
			return err
		},
	}
	broken := func(*http.Request) (*http.Response, error) { return nil, errors.New("connection reset by peer") }
	for name, fail := range map[string]func(r *http.Request) (*http.Response, error){
		"502": refusing(502, ""), "503": refusing(503, "3"), "504": refusing(504, ""), "429 with a short wait": refusing(429, "2"), "a broken connection": broken,
	} {
		for call, send := range calls {
			synctest.Test(t, func(t *testing.T) {
				s, sent := failing(session.Config{}, fail)
				err := send(t.Context(), s)
				if reads := call == "Do" || call == "JSON" || call == "GraphQL"; reads != (err == nil) || reads != (*sent == 2) {
					t.Errorf("%s after %s: %v, sent %d times", call, name, err, *sent)
				}
			})
		}
	}
	for name, fail := range map[string]func(r *http.Request) (*http.Response, error){
		"500": refusing(500, ""), "404": refusing(404, ""), "429": refusing(429, ""), "429 with a long wait": refusing(429, "300"), "503 with a long wait": refusing(503, "60"),
	} {
		for _, call := range []string{"Do", "JSON", "GraphQL"} {
			synctest.Test(t, func(t *testing.T) {
				s, sent := failing(session.Config{}, fail)
				if err := calls[call](t.Context(), s); err == nil || *sent != 1 {
					t.Errorf("%s after %s: %v, sent %d times", call, name, err, *sent)
				}
			})
		}
	}
}

// TestReadsAgainWhatBrokeOff asks for an answer anew that stopped in its middle, and says of a change that it got none.
func TestReadsAgainWhatBrokeOff(t *testing.T) {
	half := func(r *http.Request) (*http.Response, error) {
		resp := answer(r, 200, "")
		resp.Body = io.NopCloser(breaking{strings.NewReader(`{"success":tr`)})
		return resp, nil
	}
	synctest.Test(t, func(t *testing.T) {
		var out struct{ ID string }
		s, sent := failing(session.Config{}, half)
		if err := s.JSON(t.Context(), http.MethodGet, "x", nil, nil, &out); err != nil || out.ID != "a" || *sent != 2 {
			t.Errorf("read %+v and %v in %d requests", out, err, *sent)
		}
		s, sent = failing(session.Config{}, half)
		if err := s.JSON(t.Context(), http.MethodPost, "x", nil, out, &out); session.KindOf(err) != session.KindOffline || *sent != 1 {
			t.Errorf("a change ended with %v after %d requests", err, *sent)
		}
	})
}

// TestGivesUpReading ends after the third attempt, and as soon as the caller does.
func TestGivesUpReading(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		sent := 0
		s := session.New(session.Credentials{Token: "t"}, session.Config{HTTPClient: &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
			sent++
			return refusing(502, "")(r)
		})}})
		start := time.Now()
		err := s.JSON(t.Context(), http.MethodGet, "x", nil, nil, nil)
		if e, ok := session.AsAPIError(err); !ok || e.Status != 502 || sent != 3 || time.Since(start) > 2*time.Second {
			t.Errorf("%v after %d requests and %v", err, sent, time.Since(start))
		}
		ctx, cancel := contextFor(t, 100*time.Millisecond)
		defer cancel()
		sent, start = 0, time.Now()
		if err := s.JSON(ctx, http.MethodGet, "x", nil, nil, nil); session.KindOf(err) != session.KindOffline || sent != 1 || time.Since(start) != 100*time.Millisecond {
			t.Errorf("given up: %v after %d requests and %v", err, sent, time.Since(start))
		}
	})
}

// TestRefusalSays has the wait and the Ray ID of a refusal, whoever sent the request and however it was refused.
func TestRefusalSays(t *testing.T) {
	fail := func(status int) func(r *http.Request) (*http.Response, error) {
		return func(r *http.Request) (*http.Response, error) {
			resp, _ := refusing(status, "300")(r)
			resp.Header.Set("CF-Ray", "8f2b3c4d5e6f7a8b-NRT")
			return resp, nil
		}
	}
	for name, send := range map[string]func(s *session.Session) error{
		"JSON": func(s *session.Session) error { return s.JSON(t.Context(), http.MethodGet, "x", nil, nil, nil) },
		"the SDK": func(s *session.Session) error {
			_, err := accounts.NewAccountService(s.Options()...).Get(t.Context(), accounts.AccountGetParams{AccountID: cloudflare.F("a")})
			return err
		},
	} {
		for _, status := range []int{200, 429} {
			s, _ := failing(session.Config{}, fail(status))
			if e, ok := session.AsAPIError(send(s)); !ok || e.Status != status || e.RetryAfter != 5*time.Minute || e.RayID != "8f2b3c4d5e6f7a8b-NRT" {
				t.Errorf("%s, %d: %+v", name, status, e)
			}
		}
	}
}
