package live

import (
	"context"
	"testing"

	"github.com/nsgo-dev/nsgo-cloudflare/services/vectorize"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func init() { reads["vectorize"] = readVectorize }

func readVectorize(t *testing.T, ctx context.Context, s *session.Session, account string) {
	c := vectorize.NewClient(s)
	for _, i := range first(report(t, "indexes", many[vectorize.Index])(c.Indexes(ctx, account))) {
		report[vectorize.Index](t, "index", nil)(c.Get(ctx, account, i.Name))
		report[vectorize.Info](t, "info", nil)(c.Info(ctx, account, i.Name))
		report(t, "metadata indexes", many[vectorize.MetadataIndex])(c.MetadataIndexes(ctx, account, i.Name))
		page := report(t, "vectors", func(p vectorize.Page) int { return len(p.IDs) })(c.List(ctx, account, i.Name, ""))
		if len(page.IDs) > 0 {
			report(t, "values", many[vectorize.Vector])(c.Vectors(ctx, account, i.Name, page.IDs[0]))
			report(t, "matches by ID", many[vectorize.Match])(c.Query(ctx, account, i.Name, vectorize.Query{ID: page.IDs[0], TopK: 3}))
		}
	}
}
