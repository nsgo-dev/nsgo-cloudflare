package session_test

import (
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func TestCredential(t *testing.T) {
	s := cftest.Demo()
	invalid := func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusUnauthorized, 1000, "Invalid API Token")
	}
	private := func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 9109, "Unauthorized to access requested resource")
	}
	c, err := s.Session().Credential(t.Context(), cftest.AccountID)
	if want := (session.Credential{ID: cftest.OwnTokenID, Status: session.TokenActive, Name: "Flaredeck", Email: "dana@example.com"}); err != nil || c != want {
		t.Fatalf("Credential = %+v, %v, want %+v", c, err, want)
	}

	// Most tokens may read neither their own name nor their user.
	end := time.Date(2027, 1, 9, 0, 0, 0, 0, time.UTC)
	s.Handle("GET /user/tokens/verify", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"id": "mine", "status": "active", "expires_on": end})
	})
	s.Handle("GET /user/tokens/{token}", private)
	s.Handle("GET /user", private)
	c, err = s.Session().Credential(t.Context(), cftest.AccountID)
	if want := (session.Credential{ID: "mine", Status: session.TokenActive, Expires: end}); err != nil || c != want {
		t.Fatalf("Credential = %+v, %v, want %+v", c, err, want)
	}
	if c.State(end.Add(-time.Second)) != session.TokenActive || c.State(end) != session.TokenExpired {
		t.Fatal("the end of the token does not count")
	}
	s.Handle("GET /user", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusTooManyRequests, 971, "Rate limited")
	})
	if _, err = s.Session().Credential(t.Context(), cftest.AccountID); session.KindOf(err) != session.KindRateLimited {
		t.Fatalf("a request without an answer gave %v", err)
	}

	// The user's side does not know a token of an account.
	s.Handle("GET /user/tokens/verify", invalid)
	s.Handle("GET /accounts/{account}/tokens/verify", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"id": "theirs", "status": "active"})
	})
	s.Handle("GET /accounts/{account}/tokens/{token}", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"id": "theirs", "name": "CI deploys"})
	})
	c, err = s.Session().Credential(t.Context(), cftest.AccountID)
	if want := (session.Credential{ID: "theirs", AccountID: cftest.AccountID, Status: session.TokenActive, Name: "CI deploys"}); err != nil || c != want {
		t.Fatalf("Credential = %+v, %v, want %+v", c, err, want)
	}

	s.Handle("GET /accounts/{account}/tokens/verify", invalid)
	if _, err = s.Session().Credential(t.Context(), cftest.AccountID); session.KindOf(err) != session.KindSignedOut {
		t.Fatalf("a token nobody knows gave %v", err)
	}
}

// TestCredentialGlobalKey asks only who the user is: a key is no token to verify.
func TestCredentialGlobalKey(t *testing.T) {
	s := cftest.Demo()
	ses := session.New(session.Credentials{Email: "dana@example.com", Key: cftest.Token}, session.Config{HTTPClient: s.Session().HTTPClient()})
	c, err := ses.Credential(t.Context(), cftest.AccountID)
	if want := (session.Credential{GlobalKey: true, Email: "dana@example.com"}); err != nil || c != want {
		t.Fatalf("Credential = %+v, %v, want %+v", c, err, want)
	}
	if sent := s.Requests(); !slices.Equal(sent, []string{"GET /user"}) {
		t.Fatalf("asked %v", sent)
	}
}
