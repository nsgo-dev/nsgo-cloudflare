package faulty_test

import (
	"net/http"
	"testing"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/faulty"
	"github.com/nsgo-dev/nsgo-cloudflare/services/aigateway"
	"github.com/nsgo-dev/nsgo-cloudflare/services/durableobjects"
	"github.com/nsgo-dev/nsgo-cloudflare/services/kv"
	"github.com/nsgo-dev/nsgo-cloudflare/services/pages"
)

// TestNullAnswers has the clients that read a page of the SDK's themselves get null for it.
func TestNullAnswers(t *testing.T) {
	s := faulty.New(cftest.Demo())
	s.Fail(faulty.Every, faulty.Answer(http.StatusOK, "application/json", "null"))
	c, ctx, a := s.Session(), t.Context(), cftest.AccountID
	for name, ask := range map[string]func() error{
		"gateway logs": func() error {
			_, err := aigateway.NewClient(c, a).Logs(ctx, "production", aigateway.LogQuery{})
			return err
		},
		"objects":     func() error { _, err := durableobjects.NewClient(c).Objects(ctx, a, "ns", "", 10); return err },
		"keys":        func() error { _, err := kv.NewClient(c).List(ctx, a, "ns", kv.Query{}); return err },
		"projects":    func() error { _, err := pages.NewClient(c).Projects(ctx, a); return err },
		"deployments": func() error { _, err := pages.NewClient(c).Deployments(ctx, a, "p", pages.Production, 1); return err },
	} {
		if ask() == nil {
			t.Errorf("%s: null passes for an answer", name)
		}
	}
}
