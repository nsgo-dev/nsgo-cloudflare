package console

import (
	"encoding/json"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/console/locales"
)

// asked are the permissions that address asks for, by key.
func asked(t *testing.T, address string) map[string]string {
	t.Helper()
	u, err := url.Parse(address)
	if err != nil {
		t.Fatal(err)
	}
	var list []Permission
	if err := json.Unmarshal([]byte(u.Query().Get("permissionGroupKeys")), &list); err != nil {
		t.Fatal(address, err)
	}
	all := map[string]string{}
	for _, p := range list {
		if all[p.Key] != "" {
			t.Errorf("%s is asked for twice", p.Key)
		}
		all[p.Key] = p.Type
	}
	return all
}

func only(ids ...string) []Service {
	return slices.DeleteFunc(Services(), func(s Service) bool { return !slices.Contains(ids, s.ID) })
}

// TestTokenURL asks for what the services need and no more, once each and with the most any of them needs.
func TestTokenURL(t *testing.T) {
	for _, c := range []struct {
		services []Service
		readOnly bool
		want     string
	}{
		{nil, false, `{"account_settings":"read"}`},
		{only("audit", "pages"), false, `{"account_settings":"read","page":"edit"}`},
		{only("tunnels", "members", "workers"), false, `{"account_analytics":"read","account_settings":"edit","argotunnel":"edit","dns":"edit","workers_routes":"edit","workers_scripts":"edit","zone":"read"}`},
		{only("tunnels", "members", "workers"), true, `{"account_analytics":"read","account_settings":"read","argotunnel":"read","dns":"read","workers_routes":"read","workers_scripts":"read","zone":"read"}`},
		// Its filters name websites, projects, tunnels and service tokens.
		{only("notifications"), false, `{"access_service_token":"read","account_settings":"edit","argotunnel":"read","page":"read","zone":"read"}`},
		// A rule of Access names Gateway's lists and the checks of devices.
		{only("access"), false, `{"access":"edit","access_acct":"edit","access_audit_log":"read","access_service_token":"edit","account_settings":"read","teams":"read"}`},
		{only("access", "gateway"), false, `{"access":"edit","access_acct":"edit","access_audit_log":"read","access_service_token":"edit","account_analytics":"read","account_settings":"read","teams":"edit"}`},
		{[]Service{{ID: "own", Permissions: []Permission{{"stream", "read"}, {"stream", "edit"}, {"stream", "read"}}}}, false, `{"account_settings":"read","stream":"edit"}`},
	} {
		if got, _ := json.Marshal(asked(t, TokenURL("Acme", c.services, c.readOnly))); string(got) != c.want {
			t.Errorf("asks for %s, want %s", got, c.want)
		}
	}
	u, err := url.Parse(TokenURL("Acme & Co", Services(), true))
	if q := u.Query(); err != nil || u.Host != "dash.cloudflare.com" || u.Path != "/profile/api-tokens" || q.Get("name") != "Acme & Co" || q.Get("accountId") != "*" || q.Get("zoneId") != "all" {
		t.Errorf("the token's page is %v, %v", u, err)
	}
	for key, kind := range asked(t, u.String()) {
		if kind != "read" {
			t.Errorf("reading alone asks for %s: %s", key, kind)
		}
	}
}

// TestDocumentedKeys keeps out keys that Cloudflare does not document, which its form would drop without a word.
func TestDocumentedKeys(t *testing.T) {
	documented := strings.Fields(`account_analytics account_api_tokens account_settings billing workers_scripts workers_kv_storage workers_routes workers_r2 d1 queues page stream images account_logs
		dns zone zone_settings analytics firewall_services page_rules cache ssl_and_certificates logs access access_acct access_audit_log access_custom_page teams`)
	// These are in no list of Cloudflare's, and were seen to work in its form.
	tried := strings.Fields(`ai aig argotunnel challenge_widgets vectorize query_cache access_service_token email_routing_address email_routing_rule
		zone_waf dynamic_redirect zone_transform_rules managed_headers cache_settings config_settings origin response_compression`)
	for key := range asked(t, TokenURL("", Services(), false)) {
		if !slices.Contains(documented, key) && !slices.Contains(tried, key) {
			t.Errorf("%s is no key that Cloudflare documents", key)
		}
	}
}

// TestSignInAsks opens the form for the services the app has, to change things or to read alone, by the pointer and by the names a screen reader has.
func TestSignInAsks(t *testing.T) {
	for _, width := range []core.Points{360, 900} {
		app := nsgotest.Start(t, func(*core.Scope) core.Node { return SignIn{Name: "Acme", Services: only("pages")} }, nsgotest.Size(width, 700), nsgotest.Locale("en-US"))
		app.Press("role:link Create a token")
		app.Press("role:link Create a read-only token")
		if len(app.OpenedURLs) != 2 {
			t.Fatalf("opened %v", app.OpenedURLs)
		}
		if all, read := asked(t, app.OpenedURLs[0]), asked(t, app.OpenedURLs[1]); all["page"] != "edit" || read["page"] != "read" || len(all) != 2 || len(read) != 2 {
			t.Errorf("asks for %v, and to read for %v", all, read)
		}
		for _, id := range []string{"id:create-token", "id:create-read-token"} {
			if b := app.Find(id).Bounds(); b.Origin.X < 0 || b.Origin.X+b.Size.Width > width {
				t.Errorf("%s at %v is outside a window of %v", id, b, width)
			}
		}
	}
	app := nsgotest.Start(t, func(*core.Scope) core.Node { return SignIn{} }, nsgotest.Size(700, 700), nsgotest.Locale("en-US"))
	app.Press("id:create-token")
	if got := asked(t, app.OpenedURLs[0]); got["dns"] != "edit" || got["teams"] != "edit" || got["billing"] != "read" || got["account_settings"] != "edit" || got["cache"] != "purge" {
		t.Errorf("without a list it asks for %v", got)
	}
}

// TestGuides has the table of the signing-in guides say what each service asks for, in both languages.
func TestGuides(t *testing.T) {
	key := regexp.MustCompile("`(\\w+)`(?: ?[(（](\\w+)[)）])?")
	for file, locale := range map[string]string{"en": "en-US", "zh": "zh-Hans"} {
		want := map[string][]Permission{}
		nsgotest.Start(t, func(cx *core.Scope) core.Node {
			for _, s := range Services() {
				if s.ID != "zones" {
					want[s.Title(cx)] = s.Permissions
				}
			}
			// A website's pages have a row each.
			for title, list := range map[string][]Permission{locales.Zones(cx): websitePermissions, "DNS": dnsPermissions, locales.Email(cx): emailPermissions, locales.Rules(cx): rulesPermissions, locales.Firewall(cx): firewallPermissions} {
				want[title] = list
			}
			return nil
		}, nsgotest.Locale(locale))
		text, err := os.ReadFile("../docs/public/" + file + "/signing-in.md")
		if err != nil {
			t.Fatal(err)
		}
		got := map[string][]Permission{}
		for line := range strings.Lines(string(text)) {
			cells := strings.Split(line, "|")
			if len(cells) != 4 || !key.MatchString(cells[2]) {
				continue
			}
			var list []Permission
			for _, m := range key.FindAllStringSubmatch(cells[2], -1) {
				if m[2] == "" {
					m[2] = "edit"
				}
				list = append(list, Permission{m[1], m[2]})
			}
			for _, title := range strings.FieldsFunc(cells[1], func(r rune) bool { return r == ',' || r == '、' }) {
				got[strings.TrimSpace(title)] = list
			}
		}
		for title, list := range want {
			if !slices.Equal(got[title], list) {
				t.Errorf("%s: the guide has %v for %s, which asks for %v", file, got[title], title, list)
			}
			delete(got, title)
		}
		for title, list := range got {
			t.Errorf("%s: the guide has %v for %q, which is no service", file, list, title)
		}
	}
}

// TestFormNames has the name of every permission a service asks for.
func TestFormNames(t *testing.T) {
	for _, p := range permissionsOf(Services(), false) {
		if formNames[p.Key] == "" {
			t.Errorf("nothing says what the form calls %s", p.Key)
		}
	}
	if got := named([]Permission{edit("dns"), edit("unheard_of"), edit("account_logs"), edit("logs")}); !slices.Equal(got, []string{"DNS", "unheard_of", "Logs"}) {
		t.Errorf("named = %v", got)
	}
}
