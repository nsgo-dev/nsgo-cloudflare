package secretsstore_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/secretsstore"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

const (
	storesPath = "/accounts/{account}/secrets_store/stores"
	listPath   = storesPath + "/{store}/secrets"
	secretPath = listPath + "/{id}"
)

// demo is the client of a demo account with its store's ID.
func demo(t *testing.T, s *cftest.Server) (*secretsstore.Client, string) {
	t.Helper()
	c := secretsstore.NewClient(s.Session())
	stores, err := c.Stores(t.Context(), cftest.AccountID)
	if err != nil || len(stores) != 1 || stores[0].Name != "default_secrets_store" || stores[0].Created.IsZero() {
		t.Fatalf("Stores = %+v, %v", stores, err)
	}
	return c, stores[0].ID
}

func find(t *testing.T, c *secretsstore.Client, store, name string) secretsstore.Secret {
	t.Helper()
	list, err := c.List(t.Context(), cftest.AccountID, store)
	i := slices.IndexFunc(list, func(s secretsstore.Secret) bool { return s.Name == name })
	if err != nil || i < 0 {
		t.Fatalf("List has no %s: %+v, %v", name, list, err)
	}
	return list[i]
}

func TestClient(t *testing.T) {
	ctx, a := t.Context(), cftest.AccountID
	c, store := demo(t, cftest.Demo())
	list, err := c.List(ctx, a, store)
	if err != nil || len(list) != 5 || list[0].Name != "ANTHROPIC_API_KEY" || list[0].StoreID != store {
		t.Fatalf("List = %+v, %v", list, err)
	}
	if s := find(t, c, store, "ORDERS_WEBHOOK_SECRET"); s.Scopes != nil {
		t.Errorf("a secret with its store's scopes has %q", s.Scopes)
	}
	made, err := c.Create(ctx, a, store, secretsstore.Secret{Name: "MAIL_KEY", Comment: "Receipts", Scopes: []string{secretsstore.Workers}}, "v1")
	if err != nil || made.ID == "" || made.StoreID != store || made.Comment != "Receipts" || made.Status != secretsstore.Pending || !slices.Equal(made.Scopes, []string{"workers"}) {
		t.Fatalf("Create = %+v, %v", made, err)
	}
	copied, err := c.Duplicate(ctx, a, store, made.ID, secretsstore.Secret{Name: "MAIL_KEY_2"})
	if err != nil || copied.ID == made.ID || copied.Name != "MAIL_KEY_2" || copied.Scopes != nil {
		t.Fatalf("Duplicate = %+v, %v", copied, err)
	}
	for name, err := range map[string]error{
		"Create": func() error {
			_, err := c.Create(ctx, a, store, secretsstore.Secret{Name: "MAIL_KEY"}, "v")
			return err
		}(),
		"Duplicate": func() error {
			_, err := c.Duplicate(ctx, a, store, made.ID, secretsstore.Secret{Name: "MAIL_KEY"})
			return err
		}(),
	} {
		if !secretsstore.NameTaken(err) {
			t.Errorf("%s of a name that is there: %v", name, err)
		}
	}
	if _, err := c.CreateStore(ctx, a, "second"); !secretsstore.HasStore(err) {
		t.Errorf("a second store: %v", err)
	}
	if q, err := c.Quota(ctx, a); err != nil || q != (secretsstore.Quota{Used: 7, Max: 100}) {
		t.Errorf("Quota = %+v, %v", q, err)
	}
	for range 2 {
		// The second finds nothing.
		if err := c.Delete(ctx, a, store, made.ID); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := c.Get(ctx, a, store, made.ID); err == nil {
		t.Error("the deleted secret is there")
	}
	for range 2 {
		if err := c.DeleteStore(ctx, a, store); err != nil {
			t.Fatal(err)
		}
	}
	if q, err := c.Quota(ctx, a); err != nil || q.Used != 0 {
		t.Errorf("after the store's deletion Quota = %+v, %v", q, err)
	}
	if s, err := c.CreateStore(ctx, a, "main"); err != nil || s.ID == "" || s.Name != "main" {
		t.Errorf("CreateStore = %+v, %v", s, err)
	}
}

// TestNothingMade gives an error for an answer without the secret, which has no page to show then.
func TestNothingMade(t *testing.T) {
	s := cftest.Demo()
	c, store := demo(t, s)
	for _, answer := range []any{nil, []map[string]any{}, []any{nil}} {
		s.Handle("POST "+listPath, func(*cftest.Request) cftest.Response { return cftest.Result(answer) })
		if made, err := c.Create(t.Context(), cftest.AccountID, store, secretsstore.Secret{Name: "A"}, "v"); err == nil {
			t.Errorf("Create answered with %v gives %+v", answer, made)
		}
	}
	s.Handle("POST "+secretPath+"/duplicate", func(*cftest.Request) cftest.Response { return cftest.Result(nil) })
	if made, err := c.Duplicate(t.Context(), cftest.AccountID, store, "id", secretsstore.Secret{Name: "A"}); err == nil {
		t.Errorf("Duplicate gives %+v", made)
	}
}

// TestManySecrets reads every page.
func TestManySecrets(t *testing.T) {
	s := cftest.Demo()
	c, store := demo(t, s)
	all := make([]map[string]any, 230)
	for i := range all {
		all[i] = map[string]any{"id": s.ID(), "name": "K", "status": "active"}
	}
	s.Handle("GET "+listPath, func(r *cftest.Request) cftest.Response { return cftest.Page(r, all) })
	if list, err := c.List(t.Context(), cftest.AccountID, store); err != nil || len(list) != len(all) {
		t.Fatalf("List has %d secrets, %v", len(list), err)
	}
}

// TestGoneInWords takes a deletion that finds nothing as done whatever status says so.
func TestGoneInWords(t *testing.T) {
	s := cftest.Demo()
	c, store := demo(t, s)
	s.Handle("DELETE "+secretPath, func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusBadRequest, 1001, "secret_not_found")
	})
	s.Handle("DELETE "+storesPath+"/{store}", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusBadRequest, 1001, "store_not_found")
	})
	if err := errors.Join(c.Delete(t.Context(), cftest.AccountID, store, "gone"), c.DeleteStore(t.Context(), cftest.AccountID, "gone")); err != nil {
		t.Fatal(err)
	}
}

// TestUpdate sends what a change differs in and nothing else, with null for the store's own scopes.
func TestUpdate(t *testing.T) {
	s := cftest.Demo()
	c, store := demo(t, s)
	secret := find(t, c, store, "OPENAI_API_KEY")
	var sent []string
	s.Handle("PATCH "+secretPath, func(r *cftest.Request) cftest.Response {
		sent = append(sent, string(r.Body))
		answer := map[string]any{"id": secret.ID, "name": secret.Name, "comment": secret.Comment, "scopes": secret.Scopes, "status": "active"}
		r.Decode(&answer)
		return cftest.Result(answer)
	})
	refused := errors.New("no")
	for _, one := range []struct {
		change func(*secretsstore.Secret) error
		want   string
	}{
		{func(s *secretsstore.Secret) error { s.Comment = ""; return nil }, `{"comment":""}`},
		{func(s *secretsstore.Secret) error { s.Scopes = append(s.Scopes, secretsstore.Agents); return nil }, `{"scopes":["workers","ai_gateway","agents"]}`},
		{func(s *secretsstore.Secret) error { s.Scopes = nil; return nil }, `{"scopes":null}`},
		{func(s *secretsstore.Secret) error { slices.Reverse(s.Scopes); return nil }, ""},
		{func(s *secretsstore.Secret) error { s.Comment = "x"; return refused }, ""},
	} {
		sent = nil
		if _, err := c.Update(t.Context(), cftest.AccountID, store, secret.ID, one.change); err != nil && err != refused {
			t.Errorf("%s: %v", one.want, err)
		}
		if got := strings.Join(sent, "; "); got != one.want {
			t.Errorf("Update sent %q for %q", got, one.want)
		}
	}
}

// TestValueStaysOut has no answer, error or secret carry a value.
func TestValueStaysOut(t *testing.T) {
	const value = "sk_live_do_not_show"
	s := cftest.Demo()
	c, store := demo(t, s)
	secret := find(t, c, store, "STRIPE_API_KEY")
	var got struct{ Value string }
	s.Handle("PATCH "+secretPath, func(r *cftest.Request) cftest.Response {
		r.Decode(&got)
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	_, err := c.Rotate(t.Context(), cftest.AccountID, store, secret.ID, value)
	if got.Value != value || err == nil || strings.Contains(err.Error()+session.Message(err), value) {
		t.Fatalf("Rotate sent %d bytes, %v", len(got.Value), err)
	}
	made, err := c.Create(t.Context(), cftest.AccountID, store, secretsstore.Secret{Name: "NEW"}, value)
	if err != nil {
		t.Fatal(err)
	}
	if text, _ := json.Marshal(made); strings.Contains(string(text), value) {
		t.Fatal("the secret made has its value")
	}
}

func TestRules(t *testing.T) {
	for name, want := range map[string]bool{"API_KEY": true, "api-key.v2": true, "密钥": true, "": false, "API KEY": false, "KEY\n": false} {
		if secretsstore.ValidName(name) != want {
			t.Errorf("ValidName(%q) is %v", name, !want)
		}
	}
	for _, one := range []struct {
		a, b []string
		want bool
	}{
		{nil, nil, true}, {nil, []string{}, false}, {[]string{"a", "b"}, []string{"b", "a"}, true}, {[]string{"a", "a"}, []string{"a"}, true}, {[]string{"a"}, []string{"a", "b"}, false},
	} {
		if secretsstore.SameScopes(one.a, one.b) != one.want || secretsstore.SameScopes(one.b, one.a) != one.want {
			t.Errorf("SameScopes(%q, %q) is %v", one.a, one.b, !one.want)
		}
	}
}
