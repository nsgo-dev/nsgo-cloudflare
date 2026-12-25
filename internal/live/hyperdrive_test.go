package live

import (
	"context"
	"testing"

	"github.com/nsgo-dev/nsgo-cloudflare/services/hyperdrive"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func init() { reads["hyperdrive"] = readHyperdrive }

func readHyperdrive(t *testing.T, ctx context.Context, s *session.Session, account string) {
	c := hyperdrive.NewClient(s)
	for _, h := range first(report(t, "configurations", many[hyperdrive.Config])(c.List(ctx, account))) {
		report[hyperdrive.Config](t, "configuration", nil)(c.Get(ctx, account, h.ID))
	}
	report(t, "certificates", many[hyperdrive.Certificate])(c.Certificates(ctx, account))
}
