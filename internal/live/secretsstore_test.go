package live

import (
	"context"
	"testing"

	"github.com/nsgo-dev/nsgo-cloudflare/services/secretsstore"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func init() { reads["secretsstore"] = readSecrets }

func readSecrets(t *testing.T, ctx context.Context, s *session.Session, account string) {
	c := secretsstore.NewClient(s)
	report[secretsstore.Quota](t, "quota", nil)(c.Quota(ctx, account))
	for _, store := range first(report(t, "stores", many[secretsstore.Store])(c.Stores(ctx, account))) {
		for _, secret := range first(report(t, "secrets", many[secretsstore.Secret])(c.List(ctx, account, store.ID))) {
			report[secretsstore.Secret](t, "secret", nil)(c.Get(ctx, account, store.ID, secret.ID))
		}
	}
}

// writeSecrets writes to the store the account has: it can have no second one, and the first is not the check's to delete.
func writeSecrets(b *bench, ctx context.Context) {
	c := secretsstore.NewClient(b.s)
	stores, err := c.Stores(ctx, b.account)
	b.begin("stores", err)
	if len(stores) == 0 {
		b.Skip("the account has no store")
	}
	store := stores[0].ID
	made, err := c.Create(ctx, b.account, store, secretsstore.Secret{Name: b.name, Comment: "one", Scopes: []string{secretsstore.Workers}}, "first")
	b.begin("create secret", err)
	b.later("secret", func(ctx context.Context) error { return c.Delete(ctx, b.account, store, made.ID) })
	_, err = c.Create(ctx, b.account, store, secretsstore.Secret{Name: b.name, Scopes: []string{secretsstore.Workers}}, "again")
	b.is("a name taken", secretsstore.NameTaken(err))
	_, err = c.Update(ctx, b.account, store, made.ID, func(s *secretsstore.Secret) error {
		s.Comment, s.Scopes = "two", append(s.Scopes, secretsstore.AIGateway)
		return nil
	})
	b.do("update", err)
	got, err := c.Get(ctx, b.account, store, made.ID)
	b.do("get", err)
	b.is("update", got.Comment == "two" && len(got.Scopes) == 2)
	_, err = c.Rotate(ctx, b.account, store, made.ID, "second")
	b.do("rotate", err)
	copied, err := c.Duplicate(ctx, b.account, store, made.ID, secretsstore.Secret{Name: b.name + "-copy", Scopes: []string{secretsstore.Workers}})
	b.do("duplicate", err)
	b.later("copy", func(ctx context.Context) error { return c.Delete(ctx, b.account, store, copied.ID) })
}
