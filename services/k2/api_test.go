package k2_test

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/k2"
)

const (
	all = "/accounts/{account}/k2/streams"
	one = all + "/{stream}"
)

// same compares JSON whatever the order of its keys.
func same(t *testing.T, got []byte, want string) {
	t.Helper()
	var a, b any
	_ = json.Unmarshal(got, &a)
	_ = json.Unmarshal([]byte(want), &b)
	if !reflect.DeepEqual(a, b) {
		t.Errorf("the request is\n%s\nnot\n%s", got, want)
	}
}

func TestStreams(t *testing.T) {
	c := k2.NewClient(cftest.Demo().Session())
	list, err := c.Streams(t.Context(), cftest.AccountID)
	if err != nil || len(list) != 3 {
		t.Fatalf("got %+v, %v", list, err)
	}
	if s := list[0]; s.Name != "audit" || s.HTTP.Enabled || !s.Workers || s.Retention != k2.MaxRetention {
		t.Errorf("the first is %+v", s)
	}
	if s := list[1]; s.ID != cftest.K2StreamID || !s.HTTP.Enabled || !s.HTTP.Authentication || len(s.HTTP.Origins) != 0 || s.Endpoint != "https://"+cftest.K2StreamID+".k2.cloudflarestorage.com" || s.Retention != k2.DefaultRetention || s.Created.IsZero() {
		t.Errorf("the second is %+v", s)
	}
	if s := list[2]; s.HTTP.Authentication || !slices.Equal(s.HTTP.Origins, []string{"https://example.com", "https://shop.example.com"}) || s.Workers {
		t.Errorf("the third is %+v", s)
	}
}

func TestSubscriptions(t *testing.T) {
	c := k2.NewClient(cftest.Demo().Session())
	list, err := c.Subscriptions(t.Context(), cftest.AccountID, cftest.K2StreamID)
	if err != nil || len(list) != 3 {
		t.Fatalf("got %+v, %v", list, err)
	}
	if s := list[0]; s.Name != "warehouse" || !s.FromStart || s.Lag != k2.Known || s.Behind != 0 {
		t.Errorf("the first is %+v", s)
	}
	if s := list[1]; s.FromStart || s.Behind != 1284 {
		t.Errorf("the second is %+v", s)
	}
	if s := list[2]; s.Lag != k2.Unavailable {
		t.Errorf("the third is %+v", s)
	}
}

func TestCreateAndDelete(t *testing.T) {
	c := k2.NewClient(cftest.Demo().Session())
	made, err := c.Create(t.Context(), cftest.AccountID, "clicks", k2.Settings{Retention: time.Hour, HTTP: k2.HTTP{Enabled: true, Authentication: true, Origins: []string{"*"}}})
	if err != nil || made.ID == "" || made.Name != "clicks" || made.Retention != time.Hour || made.Workers || !made.HTTP.Equal(k2.HTTP{Enabled: true, Authentication: true, Origins: []string{"*"}}) {
		t.Fatalf("got %+v, %v", made, err)
	}
	if _, err := c.Create(t.Context(), cftest.AccountID, "CLICKS", k2.Settings{Retention: time.Hour, Workers: true}); err == nil {
		t.Error("a second stream has the name")
	}
	for range 2 {
		if err := c.Delete(t.Context(), cftest.AccountID, made.ID); err != nil {
			t.Error(err)
		}
	}
	if list, err := c.Streams(t.Context(), cftest.AccountID); err != nil || len(list) != 3 {
		t.Errorf("got %+v, %v", list, err)
	}
}

// TestUpdate sends only what differs, and the HTTP input whole with what this package does not know of it.
func TestUpdate(t *testing.T) {
	fake := cftest.New()
	fake.Handle("GET "+one, func(*cftest.Request) cftest.Response {
		return cftest.Result(json.RawMessage(`{"id":"s","name":"n","retention_seconds":3600,"http":{"enabled":true,"authentication":true,"cors":{"origins":["https://a.example","https://b.example"],"max_age":5},"limit":9},"worker_binding":{"enabled":true}}`))
	})
	var sent []byte
	fake.Handle("PATCH "+one, func(r *cftest.Request) cftest.Response {
		sent = r.Body
		return cftest.Result(map[string]any{"id": "s"})
	})
	c := k2.NewClient(fake.Session())
	update := func(change func(*k2.Settings) error) error {
		sent = nil
		_, err := c.Update(t.Context(), "a", "s", change)
		return err
	}
	for want, change := range map[string]func(*k2.Settings){
		`{"retention_seconds":7200}`:           func(s *k2.Settings) { s.Retention = 2 * time.Hour },
		`{"worker_binding":{"enabled":false}}`: func(s *k2.Settings) { s.Workers = false },
		`{"http":{"enabled":false}}`:           func(s *k2.Settings) { s.HTTP.Enabled = false },
		`{"http":{"enabled":true,"authentication":true,"cors":{"origins":[],"max_age":5},"limit":9}}`: func(s *k2.Settings) { s.HTTP.Origins = nil },
	} {
		if err := update(func(s *k2.Settings) error { change(s); return nil }); err != nil {
			t.Error(err)
		}
		same(t, sent, want)
	}
	if err := update(func(s *k2.Settings) error { slices.Reverse(s.HTTP.Origins); return nil }); err != nil || sent != nil {
		t.Errorf("the same websites in another order sent %s, %v", sent, err)
	}
	no := errors.New("no")
	if err := update(func(*k2.Settings) error { return no }); !errors.Is(err, no) || sent != nil {
		t.Errorf("got %v, sent %s", err, sent)
	}
}

func TestParseOrigin(t *testing.T) {
	for text, want := range map[string]string{"https://Example.com/a?b": "https://example.com", "http://localhost:3000": "http://localhost:3000", "example.com": "https://example.com", " * ": "*", "": "", "ftp://example.com": "", "https://me@example.com": "", "https://*.example.com": ""} {
		if got, ok := k2.ParseOrigin(text); got != want || ok != (want != "") {
			t.Errorf("%q is %q, %v", text, got, ok)
		}
	}
}

// TestStrange reads answers with nothing in them.
func TestStrange(t *testing.T) {
	fake := cftest.New()
	fake.Handle("GET "+all, func(*cftest.Request) cftest.Response { return cftest.Result([]any{map[string]any{"id": "s"}}) })
	fake.Handle("GET "+one, func(*cftest.Request) cftest.Response { return cftest.Result(nil) })
	fake.Handle("GET "+one+"/subscriptions", func(*cftest.Request) cftest.Response { return cftest.Result([]any{map[string]any{"id": "r"}}) })
	c := k2.NewClient(fake.Session())
	if list, err := c.Streams(t.Context(), "a"); err != nil || len(list) != 1 {
		t.Errorf("got %+v, %v", list, err)
	}
	if s, err := c.Stream(t.Context(), "a", "s"); err == nil {
		t.Errorf("no stream passes for %+v", s)
	}
	if list, err := c.Subscriptions(t.Context(), "a", "s"); err != nil || len(list) != 1 || list[0].Lag == k2.Known {
		t.Errorf("got %+v, %v", list, err)
	}
}
