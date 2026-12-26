package session_test

import (
	"context"
	"net/http"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func contextFor(t *testing.T, d time.Duration) (context.Context, context.CancelFunc) {
	t.Helper()
	return context.WithTimeout(t.Context(), d)
}

// paced returns a session at pace, and the times its requests were sent at.
func paced(pace *session.Pace) (*session.Session, func() []time.Time) {
	var mu sync.Mutex
	var at []time.Time
	s := session.New(session.Credentials{Token: "t"}, session.Config{Pace: pace, HTTPClient: &http.Client{Timeout: time.Second, Transport: transport(func(r *http.Request) (*http.Response, error) {
		mu.Lock()
		defer mu.Unlock()
		at = append(at, time.Now())
		if r.URL.Query().Get("page") == "2" {
			return answer(r, 200, `{"success":true,"result":[]}`), nil
		}
		return answer(r, 200, `{"success":true,"result":[{"id":"a","name":"A"}]}`), nil
	})}})
	return s, func() []time.Time {
		mu.Lock()
		defer mu.Unlock()
		return at
	}
}

// TestPace never starts more requests within five minutes than it may, whoever sends them, and has the rest wait without failing.
func TestPace(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pace := &session.Pace{Requests: 10}
		s, sent := paced(pace)
		upload := s.WithToken("short-lived")
		var all sync.WaitGroup
		for i := range 30 {
			all.Go(func() {
				time.Sleep(time.Duration(i) * time.Second)
				var err error
				switch i % 3 {
				case 0:
					err = s.JSON(t.Context(), http.MethodGet, "x", nil, nil, nil)
				case 1:
					err = upload.JSON(t.Context(), http.MethodPost, "x", nil, i, nil)
				case 2:
					_, err = s.Accounts(t.Context())
				}
				if err != nil {
					t.Error(err)
				}
			})
		}
		all.Wait()
		at := sent()
		// Reading all accounts takes a second request, for the page after the last.
		if len(at) != 40 {
			t.Fatalf("%d requests", len(at))
		}
		for i := 10; i < len(at); i++ {
			if gap := at[i].Sub(at[i-10]); gap < 5*time.Minute {
				t.Errorf("request %d came %v after the tenth before it", i, gap)
			}
		}
		if took := at[len(at)-1].Sub(at[0]); took > 16*time.Minute {
			t.Errorf("they took %v", took)
		}
	})
}

// TestPaceLetsGo has a request that waits end with its context, without taking the turn of another.
func TestPaceLetsGo(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, sent := paced(&session.Pace{Requests: 1})
		read := func(ctx context.Context) error { return s.JSON(ctx, http.MethodGet, "x", nil, nil, nil) }
		if err := read(t.Context()); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		time.AfterFunc(time.Minute, cancel)
		if err := read(ctx); session.KindOf(err) != session.KindCanceled || len(sent()) != 1 {
			t.Errorf("given up: %v after %d requests", err, len(sent()))
		}
		if err := read(t.Context()); err != nil {
			t.Fatal(err)
		}
		if at := sent(); at[1].Sub(at[0]) != 5*time.Minute {
			t.Errorf("the next one waited %v", at[1].Sub(at[0]))
		}
	})
}

// TestUsualPace stays under Cloudflare's 1,200 without being told a number, and a session without a pace sends as it is asked to.
func TestUsualPace(t *testing.T) {
	for _, c := range []struct {
		pace *session.Pace
		want int
	}{{&session.Pace{}, 1000}, {nil, 1300}} {
		synctest.Test(t, func(t *testing.T) {
			s, sent := paced(c.pace)
			ctx, cancel := contextFor(t, time.Minute)
			defer cancel()
			for range 1300 {
				_ = s.JSON(ctx, http.MethodGet, "x", nil, nil, nil)
			}
			if n := len(sent()); n != c.want {
				t.Errorf("%d requests in a minute, want %d", n, c.want)
			}
		})
	}
}
