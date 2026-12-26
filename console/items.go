package console

import (
	"context"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/d1"
	"github.com/nsgo-dev/nsgo-cloudflare/services/kv"
	"github.com/nsgo-dev/nsgo-cloudflare/services/pages"
	"github.com/nsgo-dev/nsgo-cloudflare/services/queues"
	"github.com/nsgo-dev/nsgo-cloudflare/services/r2"
	"github.com/nsgo-dev/nsgo-cloudflare/services/tunnels"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workers"
	"github.com/nsgo-dev/nsgo-cloudflare/services/zones"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// itemsOf has the finder read a list as what each of it is called.
func itemsOf[T any](read func(ctx context.Context, s *session.Session, account string) ([]T, error), item func(T) kit.Item) func(context.Context, *session.Session, string) ([]kit.Item, error) {
	return func(ctx context.Context, s *session.Session, account string) ([]kit.Item, error) {
		all, err := read(ctx, s, account)
		if err != nil {
			return nil, err
		}
		items := make([]kit.Item, len(all))
		for i, one := range all {
			items[i] = item(one)
		}
		return items, nil
	}
}

// The lists that the finder asks for itself: those of the services that people have most in, each of one request or a few.
var (
	zoneItems = itemsOf(func(ctx context.Context, s *session.Session, account string) ([]zones.Zone, error) {
		return zones.NewClient(s).List(ctx, account)
	}, func(z zones.Zone) kit.Item { return kit.Item{ID: z.ID, Name: z.Name} })
	workerItems = itemsOf(func(ctx context.Context, s *session.Session, account string) ([]workers.Script, error) {
		return workers.NewClient(s).List(ctx, account)
	}, func(w workers.Script) kit.Item { return kit.Item{ID: w.Name, Name: w.Name} })
	projectItems = itemsOf(func(ctx context.Context, s *session.Session, account string) ([]pages.Project, error) {
		return pages.NewClient(s).Projects(ctx, account)
	}, func(p pages.Project) kit.Item { return kit.Item{ID: p.Name, Name: p.Name} })
	bucketItems = itemsOf(func(ctx context.Context, s *session.Session, account string) ([]r2.Bucket, error) {
		return r2.NewClient(s).Buckets(ctx, account)
	}, func(b r2.Bucket) kit.Item {
		if b.Jurisdiction != "" {
			return kit.Item{ID: b.Jurisdiction + "/" + b.Name, Name: b.Name}
		}
		return kit.Item{ID: b.Name, Name: b.Name}
	})
	databaseItems = itemsOf(func(ctx context.Context, s *session.Session, account string) ([]d1.Database, error) {
		return d1.NewClient(s).List(ctx, account)
	}, func(d d1.Database) kit.Item { return kit.Item{ID: d.ID, Name: d.Name} })
	namespaceItems = itemsOf(func(ctx context.Context, s *session.Session, account string) ([]kv.Namespace, error) {
		return kv.NewClient(s).Namespaces(ctx, account)
	}, func(n kv.Namespace) kit.Item { return kit.Item{ID: n.ID, Name: n.Title} })
	queueItems = itemsOf(func(ctx context.Context, s *session.Session, account string) ([]queues.Queue, error) {
		return queues.NewClient(s).List(ctx, account)
	}, func(q queues.Queue) kit.Item { return kit.Item{ID: q.ID, Name: q.Name} })
	tunnelItems = itemsOf(func(ctx context.Context, s *session.Session, account string) ([]tunnels.Tunnel, error) {
		return tunnels.NewClient(s).List(ctx, account)
	}, func(t tunnels.Tunnel) kit.Item { return kit.Item{ID: t.ID, Name: t.Name} })
)
