package hyperdrive_test

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/hyperdrive"
)

const (
	configs = "/accounts/{account}/hyperdrive/configs"
	one     = configs + "/{config}"
	caID    = "2458ce5a-0c35-4c7f-82c7-8e9487d3ff60"
)

// sample is a configuration the fake takes, with its secrets.
func sample() (hyperdrive.Config, hyperdrive.Secrets) {
	return hyperdrive.Config{Name: "acme-new", Kind: hyperdrive.Postgres, Origin: hyperdrive.Origin{Host: "new.db.example.com", Port: 5432}, Database: "app", User: "worker"}, hyperdrive.Secrets{Password: "s3cret"}
}

// find returns the demo's configuration called name.
func find(t *testing.T, c *hyperdrive.Client, name string) hyperdrive.Config {
	t.Helper()
	list, err := c.List(t.Context(), cftest.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(list, func(one hyperdrive.Config) bool { return one.Name == name })
	if i < 0 {
		t.Fatalf("no configuration %s in %+v", name, list)
	}
	return list[i]
}

func TestClient(t *testing.T) {
	c := hyperdrive.NewClient(cftest.Demo().Session())
	ctx := t.Context()
	config, secrets := sample()
	made, err := c.Create(ctx, cftest.AccountID, config, secrets)
	if err != nil || made.ID == "" || made.Origin != config.Origin || made.Caching != (hyperdrive.Caching{MaxAge: time.Minute, Stale: 15 * time.Second}) || made.TLS.Mode != hyperdrive.TLSRequire {
		t.Fatalf("Create = %+v, %v", made, err)
	}
	if now, err := c.Update(ctx, cftest.AccountID, made.ID, hyperdrive.Secrets{}, func(c *hyperdrive.Config) error { c.Name = "acme-newer"; return nil }); err != nil || now.Name != "acme-newer" || now.Origin != made.Origin {
		t.Fatalf("Update = %+v, %v", now, err)
	}
	no := errors.New("no")
	if _, err := c.Update(ctx, cftest.AccountID, made.ID, hyperdrive.Secrets{}, func(*hyperdrive.Config) error { return no }); err != no {
		t.Fatalf("Update answers %v, not the error of change", err)
	}
	if now, err := c.Restart(ctx, cftest.AccountID, made.ID); err != nil || now.Restarted.IsZero() {
		t.Fatalf("Restart = %+v, %v", now, err)
	}
	for range 2 {
		if err := c.Delete(ctx, cftest.AccountID, made.ID); err != nil {
			t.Fatal(err)
		}
	}
	list, err := c.List(ctx, cftest.AccountID)
	if err != nil || len(list) != 4 || list[0].Name != "acme-billing" {
		t.Fatalf("List = %+v, %v", list, err)
	}
	if b := list[0]; b.Kind != hyperdrive.Postgres || !b.Caching.Off || b.TLS != (hyperdrive.TLS{Mode: hyperdrive.VerifyFull, CA: caID}) || b.ConnectionLimit != 20 {
		t.Errorf("acme-billing reads as %+v", b)
	}
	if w := find(t, c, "acme-warehouse"); w.Kind != hyperdrive.MySQL || w.Origin.Port != 0 || w.Origin.AccessClientID == "" || w.Caching.MaxAge != 10*time.Minute {
		t.Errorf("acme-warehouse reads as %+v", w)
	}
	if !find(t, c, "acme-catalog").Managed() {
		t.Error("the PlanetScale configuration is not one")
	}
	if all, err := c.Certificates(ctx, cftest.AccountID); err != nil || len(all) != 2 || !all[0].CA || all[1].CA {
		t.Errorf("Certificates = %+v, %v", all, err)
	}
}

// TestPages reads past the first page.
func TestPages(t *testing.T) {
	s := cftest.New()
	var all []any
	for i := range 230 {
		all = append(all, map[string]any{"id": fmt.Sprintf("%032d", i), "name": fmt.Sprintf("db-%03d", i), "caching": map[string]any{"disabled": false}, "origin": map[string]any{"scheme": "postgres", "host": "db.example.com", "port": 5432}})
	}
	s.Handle("GET "+configs, func(r *cftest.Request) cftest.Response { return cftest.Page(r, all) })
	list, err := hyperdrive.NewClient(s.Session()).List(t.Context(), cftest.AccountID)
	if err != nil || len(list) != 230 || list[229].Name != "db-229" {
		t.Fatalf("List has %d, %v", len(list), err)
	}
}

// TestLostAnswer sends neither a creation nor a restart twice when Cloudflare's answer does not say whether the first worked.
func TestLostAnswer(t *testing.T) {
	s := cftest.Demo()
	c := hyperdrive.NewClient(s.Session())
	asked := 0
	lost := func(*cftest.Request) cftest.Response {
		asked++
		return cftest.Refuse(http.StatusBadGateway, 502, "Bad gateway")
	}
	s.Handle("POST "+configs, lost)
	s.Handle("POST "+one+"/restart", lost)
	config, secrets := sample()
	if _, err := c.Create(t.Context(), cftest.AccountID, config, secrets); err == nil || asked != 1 {
		t.Errorf("Create sent %d requests, %v", asked, err)
	}
	asked = 0
	if _, err := c.Restart(t.Context(), cftest.AccountID, "x"); err == nil || asked != 1 {
		t.Errorf("Restart sent %d requests, %v", asked, err)
	}
}

// TestCreateSends sends what each kind of origin takes, and nothing for what is left to Cloudflare.
func TestCreateSends(t *testing.T) {
	for name, test := range map[string]struct {
		change func(*hyperdrive.Config, *hyperdrive.Secrets)
		want   string
	}{
		"public": {func(*hyperdrive.Config, *hyperdrive.Secrets) {},
			`{"name":"acme-new","origin":{"database":"app","host":"new.db.example.com","password":"s3cret","port":5432,"scheme":"postgres","user":"worker"}}`},
		"access": {func(c *hyperdrive.Config, s *hyperdrive.Secrets) {
			c.Kind, c.Origin, s.AccessClientSecret = hyperdrive.MySQL, hyperdrive.Origin{Host: "t.example.com", AccessClientID: "id"}, "s4cret"
			c.Caching.Off, c.ConnectionLimit = true, 9
		}, `{"caching":{"disabled":true},"name":"acme-new","origin":{"access_client_id":"id","access_client_secret":"s4cret","database":"app","host":"t.example.com","password":"s3cret","scheme":"mysql","user":"worker"},"origin_connection_limit":9}`},
		"service": {func(c *hyperdrive.Config, _ *hyperdrive.Secrets) {
			c.Origin, c.Caching = hyperdrive.Origin{Service: "vpc"}, hyperdrive.Caching{MaxAge: time.Minute}
		},
			`{"caching":{"disabled":false,"max_age":60,"stale_while_revalidate":0},"name":"acme-new","origin":{"database":"app","password":"s3cret","scheme":"postgres","service_id":"vpc","user":"worker"}}`},
		"tls": {func(c *hyperdrive.Config, _ *hyperdrive.Secrets) {
			c.Kind, c.Origin.Port, c.TLS = hyperdrive.MySQL, 0, hyperdrive.TLS{Mode: hyperdrive.VerifyFull, CA: "ca", Client: "client"}
		},
			`{"mtls":{"ca_certificate_id":"ca","mtls_certificate_id":"client","sslmode":"VERIFY_IDENTITY"},"name":"acme-new","origin":{"database":"app","host":"new.db.example.com","password":"s3cret","port":3306,"scheme":"mysql","user":"worker"}}`},
	} {
		t.Run(name, func(t *testing.T) {
			s := cftest.New()
			var body string
			s.Handle("POST "+configs, func(r *cftest.Request) cftest.Response {
				body = string(r.Body)
				return cftest.Result(map[string]any{"id": "x"})
			})
			config, secrets := sample()
			test.change(&config, &secrets)
			if _, err := hyperdrive.NewClient(s.Session()).Create(t.Context(), cftest.AccountID, config, secrets); err != nil {
				t.Fatal(err)
			}
			same(t, body, test.want)
		})
	}
}

// TestUpdateSends sends what changed and no more, an origin whole.
func TestUpdateSends(t *testing.T) {
	type config = hyperdrive.Config
	for name, test := range map[string]struct {
		of, want string
		secrets  hyperdrive.Secrets
		change   func(*config)
	}{
		"nothing":  {"acme-orders", ``, hyperdrive.Secrets{}, func(*config) {}},
		"name":     {"acme-orders", `{"name":"x"}`, hyperdrive.Secrets{}, func(c *config) { c.Name = "x" }},
		"password": {"acme-orders", `{"origin":{"password":"n3w"}}`, hyperdrive.Secrets{Password: "n3w"}, func(*config) {}},
		"port":     {"acme-orders", `{"origin":{"host":"orders.db.example.com","port":6543}}`, hyperdrive.Secrets{}, func(c *config) { c.Origin.Port = 6543 }},
		"user":     {"acme-warehouse", `{"origin":{"user":"x"}}`, hyperdrive.Secrets{}, func(c *config) { c.User = "x" }},
		"token": {"acme-warehouse", `{"origin":{"access_client_id":"88bf3b6d86161464f6509f7219099e57.access","access_client_secret":"n3w","host":"warehouse-tunnel.example.com"}}`,
			hyperdrive.Secrets{AccessClientSecret: "n3w"}, func(*config) {}},
		"caching":   {"acme-warehouse", `{"caching":{"disabled":false,"max_age":60,"stale_while_revalidate":30}}`, hyperdrive.Secrets{}, func(c *config) { c.Caching.MaxAge = time.Minute }},
		"no cache":  {"acme-warehouse", `{"caching":{"disabled":true}}`, hyperdrive.Secrets{}, func(c *config) { c.Caching.Off = true }},
		"limit":     {"acme-orders", `{"origin_connection_limit":10}`, hyperdrive.Secrets{}, func(c *config) { c.ConnectionLimit = 10 }},
		"tls":       {"acme-billing", `{"mtls":{"sslmode":"require"}}`, hyperdrive.Secrets{}, func(c *config) { c.TLS = hyperdrive.TLS{Mode: hyperdrive.TLSRequire} }},
		"its names": {"acme-billing", `{"mtls":{"ca_certificate_id":"` + caID + `","sslmode":"VERIFY_IDENTITY"},"origin":{"scheme":"mysql"}}`, hyperdrive.Secrets{}, func(c *config) { c.Kind = hyperdrive.MySQL }},
	} {
		t.Run(name, func(t *testing.T) {
			s := cftest.Demo()
			c := hyperdrive.NewClient(s.Session())
			id, body := find(t, c, test.of).ID, ""
			s.Handle("PATCH "+one, func(r *cftest.Request) cftest.Response {
				body = string(r.Body)
				return cftest.Result(map[string]any{"id": id})
			})
			if _, err := c.Update(t.Context(), cftest.AccountID, id, test.secrets, func(c *config) error { test.change(c); return nil }); err != nil {
				t.Fatal(err)
			}
			same(t, body, test.want)
		})
	}
	s := cftest.Demo()
	c := hyperdrive.NewClient(s.Session())
	if _, err := c.Update(t.Context(), cftest.AccountID, find(t, c, "acme-warehouse").ID, hyperdrive.Secrets{}, func(c *config) error { c.Origin.Host = "x.example.com"; return nil }); err != hyperdrive.ErrAccessSecret {
		t.Errorf("a new tunnel without its secret answers %v", err)
	}
}

// TestKindOfRequire renames a mode Cloudflare keeps in the other kind's words.
func TestKindOfRequire(t *testing.T) {
	c := hyperdrive.NewClient(cftest.Demo().Session())
	id := find(t, c, "acme-billing").ID
	for _, change := range []func(*hyperdrive.Config){
		func(c *hyperdrive.Config) { c.TLS = hyperdrive.TLS{Mode: hyperdrive.TLSRequire} },
		func(c *hyperdrive.Config) { c.Kind = hyperdrive.MySQL },
	} {
		if _, err := c.Update(t.Context(), cftest.AccountID, id, hyperdrive.Secrets{}, func(c *hyperdrive.Config) error { change(c); return nil }); err != nil {
			t.Fatal(err)
		}
	}
}

func TestBinding(t *testing.T) {
	c := hyperdrive.Config{ID: "c0ffee"}
	same(t, c.WranglerJSON(), `{"hyperdrive":[{"binding":"HYPERDRIVE","id":"c0ffee"}]}`)
	if want := "[[hyperdrive]]\nbinding = \"HYPERDRIVE\"\nid = \"c0ffee\""; c.WranglerTOML() != want {
		t.Errorf("WranglerTOML is %s", c.WranglerTOML())
	}
}

func TestParseURL(t *testing.T) {
	for text, want := range map[string]hyperdrive.Config{
		"postgres://worker:pw@db.example.com/app":                              {Kind: hyperdrive.Postgres, Origin: hyperdrive.Origin{Host: "db.example.com", Port: 5432}, Database: "app", User: "worker"},
		" 'postgresql://worker:pw@db.example.com:6543/app?sslmode=require' \n": {Kind: hyperdrive.Postgres, Origin: hyperdrive.Origin{Host: "db.example.com", Port: 6543}, Database: "app", User: "worker"},
		"MySQL://wor%40ker:pw@[2001:db8::1]/my%20app":                          {Kind: hyperdrive.MySQL, Origin: hyperdrive.Origin{Host: "2001:db8::1", Port: 3306}, Database: "my app", User: "wor@ker"},
	} {
		if got, secrets, err := hyperdrive.ParseURL(text); err != nil || got != want || secrets.Password != "pw" {
			t.Errorf("ParseURL(%q) = %+v, %v", text, got, err)
		}
	}
	if _, secrets, err := hyperdrive.ParseURL("postgres://worker:p%40s%2Fs%23w@db.example.com/app"); err != nil || secrets.Password != "p@s/s#w" {
		t.Errorf("the encoded password reads as %q, %v", secrets.Password, err)
	}
	for _, text := range []string{"", "db.example.com", "mongodb://worker:hidden@db.example.com/app", "postgres://worker:hidden@db.example.com", "postgres://db.example.com/app", "postgres://worker:hid#den@db.example.com/app", "postgres://worker:[hidden]@db.example.com/app",
		"postgres://worker:hidden@db.example.com:99999/app", "postgres://worker:hidden@:5432/app"} {
		if c, secrets, err := hyperdrive.ParseURL(text); err != hyperdrive.ErrURL || c != (hyperdrive.Config{}) || secrets != (hyperdrive.Secrets{}) {
			t.Errorf("ParseURL(%q) = %+v, %v", text, c, err)
		}
	}
}

// TestRefusal keeps the secrets out of what a refused request says.
func TestRefusal(t *testing.T) {
	c := hyperdrive.NewClient(cftest.Demo().Session())
	config, secrets := sample()
	config.Origin.Host = "192.168.1.9"
	made, err := c.Create(t.Context(), cftest.AccountID, config, secrets)
	if err == nil || !strings.Contains(err.Error(), "public IP address") {
		t.Fatalf("Create = %+v, %v", made, err)
	}
	if text := fmt.Sprintf("%+v %#v", err, err); strings.Contains(text, secrets.Password) {
		t.Fatal("the error holds the password")
	}
}
