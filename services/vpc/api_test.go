package vpc_test

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strconv"
	"testing"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/vpc"
)

const (
	all = "/accounts/{account}/connectivity/directory/services"
	one = all + "/{service}"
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

func TestList(t *testing.T) {
	list, err := vpc.NewClient(cftest.Demo().Session()).List(t.Context(), cftest.AccountID)
	if err != nil || len(list) != 3 {
		t.Fatalf("got %+v, %v", list, err)
	}
	if s := list[0]; s.Name != "inventory-api" || s.Kind != vpc.HTTP || s.Host.IPv4 != "10.0.4.20" || s.Host.TunnelID != cftest.TunnelID || s.HTTPPort != 0 || s.HTTPSPort != 8443 || s.TLS != (vpc.TLS{Mode: vpc.VerifyNone}) || s.Address() != "10.0.4.20:8443" {
		t.Errorf("the first is %+v at %s", s, s.Address())
	}
	if s := list[1]; s.ID != cftest.VPCServiceID || s.Kind != vpc.TCP || s.Protocol != vpc.Postgres || s.TCPPort != 5432 || s.Host.Name != "orders.db.internal" || s.Host.TunnelID != cftest.TunnelID || !slices.Equal(s.Host.Resolvers, []string{"10.0.0.53"}) || s.TLS.CA == "" || s.Created.IsZero() {
		t.Errorf("the second is %+v", s)
	}
	if got := list[2].Address(); got != "10.0.4.31, fd00:4::31" {
		t.Errorf("the third is at %s", got)
	}
}

// TestPages reads on after a page shorter than asked for, since Cloudflare may give fewer at once than this client wants.
func TestPages(t *testing.T) {
	fake := cftest.New()
	fake.Handle("GET "+all, func(r *cftest.Request) cftest.Response {
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		if page > 3 {
			return cftest.Result([]any{})
		}
		return cftest.Result([]any{map[string]any{"service_id": strconv.Itoa(page), "name": "n", "type": "http"}})
	})
	if list, err := vpc.NewClient(fake.Session()).List(t.Context(), "a"); err != nil || len(list) != 3 {
		t.Errorf("got %+v, %v", list, err)
	}
}

func TestAddress(t *testing.T) {
	for want, s := range map[string]vpc.Service{
		"db:5432":                {Host: vpc.Host{Name: "db"}, TCPPort: 5432},
		"[fd00::1]:80, 443":      {Host: vpc.Host{IPv6: "fd00::1"}, HTTPPort: 80, HTTPSPort: 443},
		"10.0.0.1, fd00::1 :443": {Host: vpc.Host{IPv4: "10.0.0.1", IPv6: "fd00::1"}, HTTPSPort: 443},
	} {
		if got := s.Address(); got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	}
}

func TestParseHost(t *testing.T) {
	for text, want := range map[string]vpc.Host{
		"10.0.0.5":              {IPv4: "10.0.0.5"},
		" fd00::0001 ":          {IPv6: "fd00::1"},
		"[fd00::1], 10.0.0.5":   {IPv4: "10.0.0.5", IPv6: "fd00::1"},
		"１０．０．０．５":              {IPv4: "10.0.0.5"},
		"DB.internal":           {Name: "db.internal"},
		"nas":                   {Name: "nas"},
		"my_db.internal":        {Name: "my_db.internal"},
		"https://nas.internal/": {Name: "nas.internal"},
	} {
		if got, ok := vpc.ParseHost(text); !ok || !got.Equal(want) {
			t.Errorf("%q is %+v, %v", text, got, ok)
		}
	}
	for _, text := range []string{"", "  ", "10.0.0.5, 10.0.0.6", "db.internal, 10.0.0.5", "10.0.0.300", "a b", "fe80::1%en0", "db..internal", "-db", "*.internal"} {
		if got, ok := vpc.ParseHost(text); ok {
			t.Errorf("%q is %+v", text, got)
		}
	}
}

func TestCreate(t *testing.T) {
	for name, c := range map[string]struct {
		service vpc.Service
		body    string
	}{
		"http": {vpc.Service{Name: "api", Kind: vpc.HTTP, Host: vpc.Host{IPv4: "10.0.0.5", IPv6: "fd00::5", TunnelID: "t"}},
			`{"name":"api","type":"http","host":{"ipv4":"10.0.0.5","ipv6":"fd00::5","network":{"tunnel_id":"t"}}}`},
		"one scheme": {vpc.Service{Name: "api", Kind: vpc.HTTP, HTTPSPort: 8443, Host: vpc.Host{Name: "api.internal", TunnelID: "t"}, TLS: vpc.TLS{Client: "c"}},
			`{"name":"api","type":"http","https_port":8443,"host":{"hostname":"api.internal","resolver_network":{"tunnel_id":"t"}},"tls_settings":{"cert_verification_mode":"verify_full","client_certificate":"c"}}`},
		"tcp": {vpc.Service{Name: "db", Kind: vpc.TCP, TCPPort: 3306, Protocol: vpc.MySQL, Host: vpc.Host{Name: "db.internal", TunnelID: "t", Resolvers: []string{"10.0.0.53"}}, TLS: vpc.TLS{Mode: vpc.VerifyCA, CA: "a"}},
			`{"name":"db","type":"tcp","tcp_port":3306,"app_protocol":"mysql","host":{"hostname":"db.internal","resolver_network":{"tunnel_id":"t","resolver_ips":["10.0.0.53"]}},"tls_settings":{"cert_verification_mode":"verify_ca","certificate_authority":"a"}}`},
	} {
		t.Run(name, func(t *testing.T) {
			s := cftest.Demo()
			client := vpc.NewClient(s.Session())
			made, err := client.Create(t.Context(), cftest.AccountID, c.service)
			if err != nil || made.ID == "" || !made.Host.Equal(c.service.Host) {
				t.Errorf("made %+v, %v", made, err)
			}
			var sent []byte
			s.Handle("POST "+all, func(r *cftest.Request) cftest.Response { sent = r.Body; return cftest.Result(map[string]any{}) })
			if _, err := client.Create(t.Context(), cftest.AccountID, c.service); err != nil {
				t.Fatal(err)
			}
			same(t, sent, c.body)
		})
	}
}

// TestUpdate replaces the service with what was changed elsewhere meanwhile and what the package does not know.
func TestUpdate(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET "+one, func(*cftest.Request) cftest.Response {
		return cftest.Raw("application/json", []byte(`{"success":true,"errors":[],"messages":[],"result":{"service_id":"s","name":"db","type":"tcp","tcp_port":5432,"http_port":null,"app_protocol":null,"weight":3,"created_at":"2026-01-02T00:00:00Z","updated_at":"2026-01-02T00:00:00Z",
			"host":{"hostname":"db.internal","zone":"b","resolver_network":{"tunnel_id":"t","resolver_ips":null,"region":"eu"}},"tls_settings":{"cert_verification_mode":"verify_ca","certificate_authority":"a","alpn":"h2"}}}`))
	})
	var sent []byte
	s.Handle("PUT "+one, func(r *cftest.Request) cftest.Response { sent = r.Body; return cftest.Result(map[string]any{}) })
	c := vpc.NewClient(s.Session())
	update := func(change func(*vpc.Service)) {
		t.Helper()
		if _, err := c.Update(t.Context(), cftest.AccountID, "s", func(s *vpc.Service) error { change(s); return nil }); err != nil {
			t.Fatal(err)
		}
	}
	update(func(s *vpc.Service) { s.Name = "orders" })
	same(t, sent, `{"name":"orders","type":"tcp","tcp_port":5432,"weight":3,"host":{"hostname":"db.internal","zone":"b","resolver_network":{"tunnel_id":"t","region":"eu"}},"tls_settings":{"cert_verification_mode":"verify_ca","certificate_authority":"a","alpn":"h2"}}`)
	update(func(s *vpc.Service) { s.Host, s.TLS = vpc.Host{IPv4: "10.0.0.5", TunnelID: "u"}, vpc.TLS{} })
	same(t, sent, `{"name":"db","type":"tcp","tcp_port":5432,"weight":3,"host":{"ipv4":"10.0.0.5","zone":"b","network":{"tunnel_id":"u"}}}`)
	sent = nil
	no := errors.New("no")
	if _, err := c.Update(t.Context(), cftest.AccountID, "s", func(*vpc.Service) error { return no }); !errors.Is(err, no) || sent != nil {
		t.Errorf("got %v, and sent %s", err, sent)
	}
}

func TestDelete(t *testing.T) {
	c := vpc.NewClient(cftest.Demo().Session())
	for range 2 {
		if err := c.Delete(t.Context(), cftest.AccountID, cftest.VPCServiceID); err != nil {
			t.Fatal(err)
		}
	}
	if list, err := c.List(t.Context(), cftest.AccountID); err != nil || len(list) != 2 {
		t.Errorf("%d are left, %v", len(list), err)
	}
}

// TestUnknown reads what a newer API may answer: a kind and a host of another shape, null and nothing.
func TestUnknown(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET "+all, func(*cftest.Request) cftest.Response {
		return cftest.Raw("application/json", []byte(`{"success":true,"errors":[],"messages":[],"result":[{"service_id":"a","type":"udp","host":{"socket":"/x"}},{"service_id":"b","host":null,"tls_settings":null}]}`))
	})
	list, err := vpc.NewClient(s.Session()).List(t.Context(), cftest.AccountID)
	if err != nil || len(list) != 2 || list[0].Kind != "udp" || list[0].Address() != "" {
		t.Errorf("got %+v, %v", list, err)
	}
}
