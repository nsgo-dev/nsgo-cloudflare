package r2_test

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/r2"
	"github.com/nsgo-dev/nsgo-cloudflare/services/tokens"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

var backups = r2.Ref{Name: "acme-backups"}

// keyNamed is the account's key of that name.
func keyNamed(t *testing.T, c *r2.Client, name string) r2.Key {
	t.Helper()
	list, err := c.Keys(t.Context(), account)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(list, func(k r2.Key) bool { return k.Name == name })
	if i < 0 {
		t.Fatalf("there is no key %s", name)
	}
	return list[i]
}

func TestAccessKeys(t *testing.T) {
	s := cftest.Demo()
	c := r2.NewClient(s.Session())
	ctx := t.Context()
	list, err := c.Keys(ctx, account)
	if err != nil || len(list) != 3 {
		t.Fatalf("Keys = %+v, %v: the tokens for something else are none", list, err)
	}
	if g := keyNamed(t, c, "Contract archive").Grants; len(g) != 1 || !g[0].Write || g[0].Admin || g[0].All || !slices.Equal(g[0].Buckets, []r2.Ref{backups, records}) {
		t.Errorf("a key on two buckets has %+v", g)
	}
	if g := keyNamed(t, c, "Media mirror").Grants; len(g) != 1 || g[0].Write || g[0].Admin || !g[0].All {
		t.Errorf("a key on every bucket has %+v", g)
	}
	if k := keyNamed(t, c, "Migration"); len(k.Grants) != 1 || !k.Grants[0].Write || !k.Grants[0].Admin || !k.Grants[0].All || k.Status != tokens.Expired {
		t.Errorf("an old key for everything is %+v", k)
	}

	until := time.Now().Add(48 * time.Hour).UTC().Truncate(time.Second)
	made, pair, err := c.CreateKey(ctx, account, r2.NewKey{Name: "site", KeyGrant: r2.KeyGrant{Write: true, Buckets: []r2.Ref{assets, records}}, Expires: until})
	if err != nil || made.ID == "" || pair.ID != made.ID || len(pair.Secret) != 64 {
		t.Fatalf("CreateKey = %+v, %v, %v", made, pair, err)
	}
	token, err := tokens.NewClient(s.Session()).Get(ctx, tokens.Owner{AccountID: account}, made.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := []tokens.Resource{{Name: "com.cloudflare.edge.r2.bucket." + account + "_default_acme-assets", Access: "*"}, {Name: "com.cloudflare.edge.r2.bucket." + account + "_eu_acme-customer-records", Access: "*"}}
	if p := token.Policies; len(p) != 1 || len(p[0].Groups) != 1 || p[0].Groups[0].Name != "Workers R2 Storage Bucket Item Write" || !slices.Equal(p[0].Resources, want) || !token.Expires.Equal(until) {
		t.Fatalf("the key is the token %+v", token)
	}
	if got := keyNamed(t, c, "site"); got.ID != made.ID || !slices.Equal(got.Grants[0].Buckets, made.Grants[0].Buckets) {
		t.Fatalf("the list has the new key as %+v", got)
	}
	if _, _, err := c.CreateKey(ctx, account, r2.NewKey{Name: "all", KeyGrant: r2.KeyGrant{All: true}}); err != nil {
		t.Fatal(err)
	}
	all := keyNamed(t, c, "all")
	if g := all.Grants[0]; g.Write || !g.All {
		t.Fatalf("a key to read every bucket has %+v", g)
	}
	// Cloudflare takes a "*" for every bucket only within an account.
	want = []tokens.Resource{{Name: "com.cloudflare.edge.r2.bucket.*", In: "com.cloudflare.api.account." + account, Access: "*"}}
	if token, err := tokens.NewClient(s.Session()).Get(ctx, tokens.Owner{AccountID: account}, all.ID); err != nil || !slices.Equal(token.Policies[0].Resources, want) {
		t.Fatalf("a key to read every bucket is the token %+v, %v", token, err)
	}
	if _, _, err := c.CreateKey(ctx, account, r2.NewKey{Name: "none"}); !errors.Is(err, r2.ErrNoBucket) {
		t.Fatalf("a key for no bucket: %v", err)
	}
	// One that is gone already counts as revoked.
	for range 2 {
		if err := c.DeleteKey(ctx, account, made.ID); err != nil {
			t.Fatal(err)
		}
	}
}

// TestSecret makes the secret as Cloudflare documents it: not the token's value, which the S3 API refuses, but its SHA-256.
func TestSecret(t *testing.T) {
	s := cftest.Demo()
	s.Handle("POST /accounts/{account}/tokens", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"id": pair.ID, "name": "site", "status": "active", "value": "cfat_example", "policies": []any{}})
	})
	c := r2.NewClient(s.Session())
	k := r2.NewKey{Name: "site", KeyGrant: r2.KeyGrant{All: true}}
	if _, got, err := c.CreateKey(t.Context(), account, k); err != nil || got.ID != pair.ID || got.Secret != "7cc98f6102d14504591961950bc270e4f88ac3767658273cb12d199257d3b328" {
		t.Fatalf("CreateKey = %v, %v", got, err)
	}
	s.Handle("GET /accounts/{account}/tokens/permission_groups", func(*cftest.Request) cftest.Response { return cftest.Result([]any{}) })
	if _, _, err := c.CreateKey(t.Context(), account, k); !errors.Is(err, r2.ErrNoGrant) {
		t.Fatalf("a key nobody may give: %v", err)
	}
}

// openKeys shows the page of keys from that of the buckets.
func openKeys(t *testing.T, s *cftest.Server) *nsgotest.App {
	t.Helper()
	app := start(t, s, 360)
	app.WaitFor("id:bucket-acme-assets", 5*time.Second)
	app.Press("id:more")
	app.WaitFor("id:access-keys", 5*time.Second)
	app.Press("id:access-keys")
	app.WaitFor("text:Contract archive", 5*time.Second)
	return app
}

// TestCreateKey makes a key for two buckets in a phone's window, and shows its secret once.
func TestCreateKey(t *testing.T) {
	s := cftest.Demo()
	app := openKeys(t, s)
	within := func(ids ...string) {
		t.Helper()
		app.Advance(time.Second)
		for _, id := range ids {
			for _, n := range app.Query("id:" + id) {
				if f := n.Bounds(); f.Origin.X < 0 || f.Origin.X+f.Size.Width > 360 {
					t.Errorf("%s stands at %v, past a window 360 points wide", id, f)
				}
			}
		}
	}
	within("add-key", "more")
	app.WaitFor("text:Never expires", 5*time.Second)
	app.Press("id:add-key")
	app.WaitFor("id:key-form", 5*time.Second)
	for id, label := range map[string]string{"key-write": "Permission", "key-all": "Buckets", "key-life": "Works for"} {
		if got := app.Find("id:" + id).Props.Label; got != label {
			t.Errorf("%s is called %q, not %q", id, got, label)
		}
	}
	app.Type("id:key-name", "site")
	if app.Enabled("id:key-form-submit") {
		t.Fatal("a key can be made for no bucket")
	}
	for _, bucket := range []string{"acme-assets", "acme-customer-records (European Union)"} {
		app.Clear("id:key-buckets >> role:combobox")
		app.Type("id:key-buckets >> role:combobox", bucket)
		app.WaitFor("role:option", 5*time.Second)
		app.Press("role:option")
	}
	app.WaitFor("id:key-chosen", 5*time.Second)
	if says := app.Find("id:key-chosen").Text; says != "acme-assets, acme-customer-records (European Union)" {
		t.Fatalf("the form has chosen %q", says)
	}
	app.Key("Escape")
	app.WaitUntil(5*time.Second, func() bool { return !app.Exists("role:option") })
	app.Press("id:key-write")
	app.WaitFor("id:key-write-on", 5*time.Second)
	app.Press("id:key-write-on")
	app.Press("id:key-life")
	app.WaitFor("id:key-life-30", 5*time.Second)
	app.Press("id:key-life-30")
	within("key-name", "key-write", "key-all", "key-buckets", "key-life", "key-form-submit")
	app.Press("id:key-form-submit")
	app.WaitFor("id:made-secret", 5*time.Second)
	within("made-id", "made-secret", "made-endpoint", "copy-secret", "key-made-done")
	made := keyNamed(t, r2.NewClient(s.Session()), "site")
	if g := made.Grants[0]; !g.Write || g.Admin || g.All || !slices.Equal(g.Buckets, []r2.Ref{assets, records}) || made.Expires.Before(time.Now().AddDate(0, 0, 29)) {
		t.Fatalf("the form made %+v", made)
	}
	secret := app.Find("id:made-secret").Text
	app.Key("Escape")
	app.Press("id:copy-secret")
	if len(secret) != 64 || app.Clipboard != secret || !app.ClipboardSensitive {
		t.Fatalf("copied %d characters of %d, sensitive %v", len(app.Clipboard), len(secret), app.ClipboardSensitive)
	}
	app.Press("label:Copy Access Key ID")
	if app.Clipboard != made.ID {
		t.Fatalf("copied %q as the ID", app.Clipboard)
	}
	app.Press("label:Copy Endpoint, European Union")
	if want := "https://" + account + ".eu.r2.cloudflarestorage.com"; app.Clipboard != want {
		t.Fatalf("copied %q as the endpoint, not %q", app.Clipboard, want)
	}
	app.Press("label:Copy Endpoint")
	if want := "https://" + account + ".r2.cloudflarestorage.com"; app.Clipboard != want {
		t.Fatalf("copied %q as the endpoint, not %q", app.Clipboard, want)
	}
	app.Press("id:key-made-done")
	app.WaitForGone("id:key-made", 5*time.Second)
	app.WaitFor(`text:"site"`, 5*time.Second)
	if slices.ContainsFunc(app.Texts(), func(text string) bool { return strings.Contains(text, secret) }) {
		t.Fatal("the secret is still there")
	}
}

// TestRevokeKey shows what a key may do, and revokes it once asked.
func TestRevokeKey(t *testing.T) {
	s := cftest.Demo()
	app := openKeys(t, s)
	app.Press("text:Contract archive")
	app.WaitFor("id:key-info", 5*time.Second)
	app.WaitFor("id:key-grant >> text:acme-backups, acme-customer-records (European Union)", 5*time.Second)
	if n := len(app.Query("id:key-endpoint")); n != 2 {
		t.Fatalf("a key in two jurisdictions has %d endpoints", n)
	}
	app.Press("id:revoke-key")
	app.WaitFor("text:Revoke Contract archive?", 5*time.Second)
	if sent(s, "DELETE") != 0 {
		t.Fatal("the key went without a question")
	}
	app.Press("id:confirm-action")
	app.WaitForGone(`text:"Contract archive"`, 5*time.Second)
	app.WaitFor("text:Contract archive revoked", 5*time.Second)
}

// TestKeyForBucket starts a key with the bucket whose settings show.
func TestKeyForBucket(t *testing.T) {
	app := start(t, cftest.Demo(), 900)
	app.WaitFor("id:bucket-eu/acme-customer-records", 5*time.Second)
	app.Press("id:bucket-eu/acme-customer-records")
	app.WaitFor("id:settings", 5*time.Second)
	app.Press("id:settings")
	app.WaitFor("text:https://"+account+".eu.r2.cloudflarestorage.com", 5*time.Second)
	app.Press("id:bucket-keys")
	app.WaitFor("id:add-key", 5*time.Second)
	app.Press("id:add-key")
	app.WaitFor("id:key-chosen", 5*time.Second)
	if says := app.Find("id:key-chosen").Text; says != "acme-customer-records (European Union)" {
		t.Fatalf("the form has chosen %q", says)
	}
	app.Type("id:key-name", "contracts")
	if !app.Enabled("id:key-form-submit") {
		t.Fatal("the key cannot be made")
	}
}

// TestKeysRefused names the permission that keys take, which few sign in with.
func TestKeysRefused(t *testing.T) {
	const needs = "text:/Account API Tokens: Edit/"
	refuse := func(status, code int, message string) cftest.Handler {
		return func(*cftest.Request) cftest.Response { return cftest.Refuse(status, code, message) }
	}
	s := cftest.Demo()
	s.Handle("POST /accounts/{account}/tokens", refuse(http.StatusForbidden, 9109, "Unauthorized to access requested resource"))
	app := openKeys(t, s)
	app.Press("id:add-key")
	app.WaitFor("id:key-form", 5*time.Second)
	app.Type("id:key-name", "site")
	app.Press("id:key-all")
	app.WaitFor("id:key-all-on", 5*time.Second)
	app.Press("id:key-all-on")
	app.Press("id:key-form-submit")
	app.WaitFor("id:key-form-error", 5*time.Second)
	app.WaitFor(needs, 5*time.Second)
	// The permission is not always what is missing, so what Cloudflare said stays.
	app.WaitFor("text:/Unauthorized to access requested resource/", 5*time.Second)
	if app.Exists("id:key-made") {
		t.Fatal("a refused key shows")
	}
	app.Press("id:key-form-cancel")

	s = cftest.Demo()
	s.Handle("GET /accounts/{account}/tokens", refuse(http.StatusUnauthorized, session.CodeAuthentication, "Authentication error"))
	app = start(t, s, 360)
	app.WaitFor("id:bucket-acme-assets", 5*time.Second)
	app.Press("id:more")
	app.Press("id:access-keys")
	app.WaitFor(needs, 5*time.Second)
}
