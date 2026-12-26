package gateway_test

import (
	"errors"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	_ "github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/gateway"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func TestMain(m *testing.M) {
	i18n.SetApp(i18n.NewCatalog("en", "zh-Hans"))
	nsgotest.Main(m)
}

const wait = 5 * time.Second

func client(s *cftest.Server) *gateway.Client { return gateway.NewClient(s.Session()) }

func dns(t *testing.T, s *cftest.Server) []gateway.Policy {
	t.Helper()
	list, err := client(s).Policies(t.Context(), cftest.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	return gateway.OfKind(list, gateway.DNS)
}

// policy returns the account's policy called name, of whatever kind.
func policy(t *testing.T, s *cftest.Server, name string) gateway.Policy {
	t.Helper()
	list, err := client(s).Policies(t.Context(), cftest.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(list, func(p gateway.Policy) bool { return p.Name == name })
	if i < 0 {
		t.Fatalf("no policy %q", name)
	}
	return list[i]
}

func location(t *testing.T, s *cftest.Server, name string) gateway.Location {
	t.Helper()
	list, err := client(s).Locations(t.Context(), cftest.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(list, func(l gateway.Location) bool { return l.Name == name })
	if i < 0 {
		t.Fatalf("no location %q", name)
	}
	return list[i]
}

func list(t *testing.T, s *cftest.Server, name string) gateway.List {
	t.Helper()
	all, err := client(s).Lists(t.Context(), cftest.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(all, func(l gateway.List) bool { return l.Name == name })
	if i < 0 {
		t.Fatalf("no list %q", name)
	}
	return all[i]
}

// kept is what the API has of a path now.
func kept(t *testing.T, s *cftest.Server, path string) map[string]any {
	t.Helper()
	var got map[string]any
	if err := s.Session().JSON(t.Context(), http.MethodGet, "accounts/"+cftest.AccountID+"/gateway/"+path, nil, nil, &got); err != nil {
		t.Fatal(err)
	}
	return got
}

func names(list []gateway.Policy) string {
	var out []string
	for _, p := range list {
		out = append(out, p.Name)
	}
	return strings.Join(out, ", ")
}

func TestPolicies(t *testing.T) {
	s := cftest.Demo()
	c, ctx := client(s), t.Context()
	list := dns(t, s)
	if list[0].Name != "Acme Group baseline" || !list[0].ReadOnly || list[1].Name != "Vendors" || len(list) != 9 {
		t.Fatalf("the DNS policies are %s", names(list))
	}
	made, err := c.AddPolicy(ctx, cftest.AccountID, gateway.Policy{Name: "Wiki", Action: gateway.Override, OverrideIPs: []string{"192.0.2.1"}, Traffic: `host == "wiki.example.net"`, Enabled: true})
	if err != nil || made.ID == "" || !made.Enabled || made.Kind != gateway.DNS || made.Precedence <= list[8].Precedence {
		t.Fatalf("AddPolicy = %+v, %v", made, err)
	}
	made, err = c.UpdatePolicy(ctx, cftest.AccountID, made.ID, func(p *gateway.Policy) error {
		p.Action, p.BlockPage, p.BlockReason = gateway.Block, true, "No"
		return nil
	})
	if err != nil || made.OverrideIPs != nil || !made.BlockPage || made.BlockReason != "No" {
		t.Fatalf("UpdatePolicy = %+v, %v", made, err)
	}
	no := errors.New("no")
	if _, err := c.UpdatePolicy(ctx, cftest.AccountID, made.ID, func(*gateway.Policy) error { return no }); err != no {
		t.Fatalf("UpdatePolicy answers %v, not the error of change", err)
	}
	if _, err := c.EnablePolicy(ctx, cftest.AccountID, list[0].ID, false); err != gateway.ErrReadOnly {
		t.Fatalf("a shared policy was changed: %v", err)
	}
	for range 2 {
		if err := c.DeletePolicy(ctx, cftest.AccountID, made.ID); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := c.Policy(ctx, cftest.AccountID, made.ID); session.KindOf(err) != session.KindNotFound {
		t.Fatalf("a deleted policy answers %v", err)
	}
}

// TestPolicyKeepsSettings switches policies of every kind and nothing else of what Cloudflare keeps of them.
func TestPolicyKeepsSettings(t *testing.T) {
	s := cftest.Demo()
	all, err := client(s).Policies(t.Context(), cftest.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range all {
		if p.ReadOnly {
			continue
		}
		before := kept(t, s, "rules/"+p.ID)
		if _, err := client(s).EnablePolicy(t.Context(), cftest.AccountID, p.ID, !p.Enabled); err != nil {
			t.Fatalf("%s: %v", p.Name, err)
		}
		after := kept(t, s, "rules/"+p.ID)
		if after["enabled"] == p.Enabled {
			t.Errorf("%s was not switched", p.Name)
		}
		for _, o := range []map[string]any{before, after} {
			for _, k := range []string{"enabled", "updated_at", "version"} {
				delete(o, k)
			}
			prune(o)
		}
		if !reflect.DeepEqual(before, after) {
			t.Errorf("%s was %v and is %v", p.Name, before, after)
		}
	}
}

// prune takes out what says that something is not set.
func prune(o map[string]any) {
	for k, v := range o {
		if inner, ok := v.(map[string]any); ok {
			prune(inner)
			if len(inner) == 0 {
				delete(o, k)
			}
		}
		if v == nil || v == "" || v == false {
			delete(o, k)
		}
	}
}

// TestActionChange leaves out the settings of the action a policy had, and keeps those any action has.
func TestActionChange(t *testing.T) {
	s := cftest.Demo()
	id := policy(t, s, "Security threats").ID
	if _, err := client(s).UpdatePolicy(t.Context(), cftest.AccountID, id, func(p *gateway.Policy) error { p.Action = gateway.Allow; return nil }); err != nil {
		t.Fatal(err)
	}
	if got := kept(t, s, "rules/"+id)["rule_settings"]; !reflect.DeepEqual(got, map[string]any{"ip_categories": true}) {
		t.Fatalf("the settings are %v", got)
	}
}

// TestMovePolicy moves each DNS policy to each place, against a server that refuses a precedence two policies would share.
func TestMovePolicy(t *testing.T) {
	s := cftest.Demo()
	c := client(s)
	for range 2 {
		list := dns(t, s)
		for from := 1; from < len(list); from++ {
			for to := 1; to <= len(list); to++ {
				now := dns(t, s)
				moved, before := now[from], ""
				want := slices.Delete(slices.Clone(now), from, from+1)
				at := to
				if to < len(now) {
					if before = now[to].ID; before == moved.ID {
						continue
					}
				}
				if from < to {
					at--
				}
				want = slices.Insert(want, at, moved)
				got, err := c.MovePolicy(t.Context(), cftest.AccountID, moved.ID, before)
				if err != nil {
					t.Fatalf("moving %s from %d to %d: %v", moved.Name, from, to, err)
				}
				if names(gateway.OfKind(got, gateway.DNS)) != names(want) || names(dns(t, s)) != names(want) {
					t.Fatalf("moving %s from %d to %d gives %s, not %s", moved.Name, from, to, names(dns(t, s)), names(want))
				}
			}
		}
	}
	if _, err := c.MovePolicy(t.Context(), cftest.AccountID, dns(t, s)[0].ID, ""); err != gateway.ErrReadOnly {
		t.Fatalf("a shared policy was moved: %v", err)
	}
	if _, err := c.MovePolicy(t.Context(), cftest.AccountID, "gone", ""); err == nil {
		t.Fatal("a policy that is not there was moved")
	}
}

func TestLists(t *testing.T) {
	s := cftest.Demo()
	c, ctx := client(s), t.Context()
	blocked := list(t, s, "Blocked domains")
	items, err := c.Items(ctx, cftest.AccountID, blocked.ID)
	if err != nil || len(items) != 126 || blocked.Count != 126 {
		t.Fatalf("Items has %d of %d, %v", len(items), blocked.Count, err)
	}
	made, err := c.AddList(ctx, cftest.AccountID, gateway.List{Name: "New", Type: gateway.IPs}, []gateway.Item{{Value: "192.0.2.0/24", Description: "Test"}})
	if err != nil || made.Count != 1 || made.Type != gateway.IPs {
		t.Fatalf("AddList = %+v, %v", made, err)
	}
	if err := c.AddItems(ctx, cftest.AccountID, made.ID, []gateway.Item{{Value: "192.0.2.1"}}); err != nil {
		t.Fatal(err)
	}
	if err := c.AddItems(ctx, cftest.AccountID, made.ID, []gateway.Item{{Value: "192.0.2.1"}}); err == nil {
		t.Fatal("a value was added twice")
	}
	if err := c.RemoveItems(ctx, cftest.AccountID, made.ID, "192.0.2.0/24"); err != nil {
		t.Fatal(err)
	}
	made, err = c.UpdateList(ctx, cftest.AccountID, made.ID, func(l *gateway.List) error { l.Name = "Newer"; return nil })
	if err != nil || made.Name != "Newer" || made.Count != 1 {
		t.Fatalf("UpdateList = %+v, %v", made, err)
	}
	if items, err = c.Items(ctx, cftest.AccountID, made.ID); err != nil || len(items) != 1 || items[0].Value != "192.0.2.1" {
		t.Fatalf("Items = %+v, %v", items, err)
	}
	for range 2 {
		if err := c.DeleteList(ctx, cftest.AccountID, made.ID); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.DeleteList(ctx, cftest.AccountID, blocked.ID); err == nil {
		t.Fatal("a list a policy uses was deleted")
	}
}

func TestParseItems(t *testing.T) {
	for _, c := range []struct{ kind, text, want, bad string }{
		{gateway.Domains, "Example.com, ours\n\n https://例子.com/x\nexample.com\n", "example.com=ours xn--fsqu00a.com=", ""},
		{gateway.Domains, "example.com\n*.example.com", "", "*.example.com"},
		{gateway.IPs, "203.0.113.7/24，Berlin\n2001:db8::1\tserver", "203.0.113.0/24=Berlin 2001:db8::1=server", ""},
		{gateway.IPs, "203.0.113.300", "", "203.0.113.300"},
		{gateway.URLs, "https://example.com/a,b\tfiles", "https://example.com/a,b=files", ""},
		{gateway.URLs, "example.com/a", "", "example.com/a"},
		{gateway.Emails, "Ana@Example.com", "ana@example.com=", ""},
		{gateway.Emails, "ana", "", "ana"},
		{gateway.Serials, "C02ACME0001, Maya", "C02ACME0001=Maya", ""},
	} {
		items, bad := gateway.ParseItems(c.kind, c.text)
		var got []string
		for _, i := range items {
			got = append(got, i.Value+"="+i.Description)
		}
		if strings.Join(got, " ") != c.want || bad != c.bad {
			t.Errorf("ParseItems(%s, %q) = %q, %q", c.kind, c.text, got, bad)
		}
	}
}

func TestLocations(t *testing.T) {
	s := cftest.Demo()
	c, ctx := client(s), t.Context()
	all, err := c.Locations(ctx, cftest.AccountID)
	if err != nil || len(all) != 4 || !all[0].Default || all[1].Name != "Berlin office" {
		t.Fatalf("Locations = %+v, %v", all, err)
	}
	old := location(t, s, "Warehouse")
	if !old.Dedicated || len(old.Off) != 0 || !strings.HasPrefix(old.HTTPS(), "https://") || old.TLS() != old.Subdomain+".cloudflare-gateway.com" {
		t.Fatalf("the location from before endpoints is %+v", old)
	}
	made, err := c.AddLocation(ctx, cftest.AccountID, gateway.Location{Name: "Lisbon", Off: []gateway.Endpoint{gateway.OverIPv4, gateway.OverIPv6}})
	if err != nil || made.Subdomain == "" || made.Answers(gateway.OverIPv4) || !made.Answers(gateway.OverHTTPS) {
		t.Fatalf("AddLocation = %+v, %v", made, err)
	}
	if _, err := c.UpdateLocation(ctx, cftest.AccountID, made.ID, func(l *gateway.Location) error { l.Off = nil; return nil }); err == nil {
		t.Fatal("IPv4 answers without a source network")
	}
	for range 2 {
		if err := c.DeleteLocation(ctx, cftest.AccountID, made.ID); err != nil {
			t.Fatal(err)
		}
	}
}

// TestLocationKeepsSettings renames locations, and changes nothing else of what Cloudflare keeps of them.
func TestLocationKeepsSettings(t *testing.T) {
	for _, name := range []string{"Berlin office", "Roaming devices", "Warehouse", "Guest Wi-Fi"} {
		s := cftest.Demo()
		id := location(t, s, name).ID
		before := kept(t, s, "locations/"+id)
		if _, err := client(s).UpdateLocation(t.Context(), cftest.AccountID, id, func(l *gateway.Location) error { l.Name += "!"; return nil }); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		after := kept(t, s, "locations/"+id)
		if after["name"] != name+"!" {
			t.Errorf("%s is called %v", name, after["name"])
		}
		for _, o := range []map[string]any{before, after} {
			delete(o, "name")
			delete(o, "updated_at")
			if n, _ := o["networks"].([]any); len(n) == 0 {
				delete(o, "networks")
			}
			prune(o)
		}
		if !reflect.DeepEqual(before, after) {
			t.Errorf("%s was %v and is %v", name, before, after)
		}
	}
}

// TestCatalog leaves out the categories no policy can name.
func TestCatalog(t *testing.T) {
	c := client(cftest.Demo())
	categories, err := c.Categories(t.Context(), cftest.AccountID)
	if err != nil || len(categories) != 8 || categories[1].Name != "Adult Themes" || len(categories[1].Children) != 3 {
		t.Fatalf("Categories = %+v, %v", categories, err)
	}
	apps, err := c.Apps(t.Context(), cftest.AccountID)
	if err != nil || len(apps.Types) != 4 || len(apps.Apps) != 7 || apps.Apps[0].Name != "ChatGPT" || apps.Apps[0].Type != 25 {
		t.Fatalf("Apps = %+v, %v", apps, err)
	}
}

// TestOddAnswers reads answers without their fields, or null in place of a list.
func TestOddAnswers(t *testing.T) {
	for _, body := range []string{`{"success":true,"result":null}`, `{"success":true,"result":[]}`, `{"success":true,"result":[{}]}`, `{"success":true,"result":[{"id":"a","filters":null,"rule_settings":null,"expiration":null,"networks":null,"endpoints":null,"subcategories":null}]}`} {
		s := cftest.Demo()
		for _, path := range []string{"rules", "lists", "lists/{id}/items", "locations", "categories", "app_types"} {
			s.Handle("GET /accounts/{account}/gateway/"+path, func(*cftest.Request) cftest.Response { return cftest.Raw("application/json", []byte(body)) })
		}
		c, ctx := client(s), t.Context()
		_, err := c.Policies(ctx, cftest.AccountID)
		_, err2 := c.Lists(ctx, cftest.AccountID)
		_, err3 := c.Items(ctx, cftest.AccountID, "l")
		_, err4 := c.Locations(ctx, cftest.AccountID)
		_, err5 := c.Categories(ctx, cftest.AccountID)
		_, err6 := c.Apps(ctx, cftest.AccountID)
		if err := errors.Join(err, err2, err3, err4, err5, err6); err != nil {
			t.Errorf("%s: %v", body, err)
		}
	}
}
