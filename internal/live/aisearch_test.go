package live

import (
	"context"
	"slices"
	"testing"

	"github.com/nsgo-dev/nsgo-cloudflare/services/aisearch"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func init() { reads["aisearch"] = readSearch }

func readSearch(t *testing.T, ctx context.Context, s *session.Session, account string) {
	c := aisearch.NewClient(s)
	for _, n := range first(report(t, "namespaces", many[aisearch.Namespace])(c.Namespaces(ctx, account))) {
		for _, i := range first(report(t, "instances", many[aisearch.Instance])(c.Instances(ctx, account, n.Name))) {
			report[aisearch.Instance](t, "instance", nil)(c.Get(ctx, account, i.Ref))
			report[aisearch.Stats](t, "stats", nil)(c.Stats(ctx, account, i.Ref))
			report(t, "syncs", many[aisearch.Job])(c.Jobs(ctx, account, i.Ref))
			page := report(t, "items", func(p aisearch.ItemPage) int { return p.Total })(c.Items(ctx, account, i.Ref, aisearch.ItemQuery{}, 1))
			if len(page.Items) > 0 {
				report(t, "log", many[aisearch.Event])(c.Log(ctx, account, i.Ref, page.Items[0].ID))
			}
		}
	}
}

// writeSearch makes an instance without a source, which needs neither a bucket nor a service token, and indexes nothing.
func writeSearch(b *bench, ctx context.Context) {
	c := aisearch.NewClient(b.s)
	ref := aisearch.Ref{Namespace: aisearch.DefaultNamespace, ID: b.name}
	made, err := c.Create(ctx, b.account, aisearch.Instance{Ref: ref})
	b.begin("create instance", err)
	b.later("instance", func(ctx context.Context) error { return c.Delete(ctx, b.account, ref) })
	b.is("create instance", made.Ref == ref && made.Type == "")
	list, err := c.Instances(ctx, b.account, ref.Namespace)
	b.do("instances", err)
	b.is("instances", slices.ContainsFunc(list, func(i aisearch.Instance) bool { return i.Ref == ref }))
	_, err = c.Stats(ctx, b.account, ref)
	b.do("stats", err)
	_, err = c.Search(ctx, b.account, ref, "anything")
	b.do("search", err)
}
