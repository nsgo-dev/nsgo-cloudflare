package devices_test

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
	"github.com/nsgo-dev/nsgo-cloudflare/services/devices"
)

func TestMain(m *testing.M) {
	i18n.SetApp(i18n.NewCatalog("en", "zh-Hans"))
	nsgotest.Main(m)
}

const wait = 5 * time.Second

func client(s *cftest.Server) *devices.Client { return devices.NewClient(s.Session()) }

// device returns the account's device called name.
func device(t *testing.T, s *cftest.Server, name string) devices.Device {
	t.Helper()
	page, err := client(s).Devices(t.Context(), cftest.AccountID, devices.Query{Search: name}, "")
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(page.Devices, func(d devices.Device) bool { return d.Name == name })
	if i < 0 {
		t.Fatalf("no device %q", name)
	}
	return page.Devices[i]
}

func profiles(t *testing.T, s *cftest.Server) []devices.Profile {
	t.Helper()
	list, err := client(s).Profiles(t.Context(), cftest.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	return list
}

// profile returns the account's profile called name, the default one for "".
func profile(t *testing.T, s *cftest.Server, name string) devices.Profile {
	t.Helper()
	list := profiles(t, s)
	i := slices.IndexFunc(list, func(p devices.Profile) bool { return p.Name == name })
	if i < 0 {
		t.Fatalf("no profile %q", name)
	}
	return list[i]
}

func names(list []devices.Profile) string {
	var out []string
	for _, p := range list {
		out = append(out, p.Name)
	}
	return strings.Join(out, ",")
}

func TestDevices(t *testing.T) {
	s := cftest.Demo()
	c, ctx := client(s), t.Context()
	first, err := c.Devices(ctx, cftest.AccountID, devices.Query{}, "")
	if err != nil || len(first.Devices) != devices.PageSize || first.Cursor == "" {
		t.Fatalf("Devices = %d, %q, %v", len(first.Devices), first.Cursor, err)
	}
	if d := first.Devices[0]; d.Name != "Maya's MacBook Pro" || d.Email != "maya@example.com" || d.System != "mac" || d.Active != 1 || d.Profile != "Engineers" || d.Seen.IsZero() {
		t.Fatalf("the first is %+v", d)
	}
	rest, err := c.Devices(ctx, cftest.AccountID, devices.Query{}, first.Cursor)
	if err != nil || len(rest.Devices) != 8 || rest.Cursor != "" {
		t.Fatalf("the rest is %d, %q, %v", len(rest.Devices), rest.Cursor, err)
	}
	if last := rest.Devices[7]; last.Name != "" || !last.Seen.IsZero() {
		t.Fatalf("the last is %+v", last)
	}
	for q, want := range map[devices.Query]int{{Search: "leo@"}: 2, {Access: devices.Inactive}: 6, {Search: "contract", Access: devices.Active}: 0, {Search: "contract", Access: devices.Inactive}: 1} {
		if got, err := c.Devices(ctx, cftest.AccountID, q, ""); err != nil || len(got.Devices) != want {
			t.Errorf("%+v finds %d, %v", q, len(got.Devices), err)
		}
	}
	if d := device(t, s, "berlin-scanner"); d.Email+d.User != "" {
		t.Errorf("a device without a user is of %q", d.Email)
	}
}

func TestRevoke(t *testing.T) {
	s := cftest.Demo()
	c, ctx := client(s), t.Context()
	d := device(t, s, "Maya's MacBook Pro")
	before, err := c.Registrations(ctx, cftest.AccountID, d.ID)
	if err != nil || len(before) != 2 || !before[0].Revoked.IsZero() || before[1].Revoked.IsZero() || before[0].IPv4 == "" || before[0].Profile != "Engineers" {
		t.Fatalf("Registrations = %+v, %v", before, err)
	}
	if err := c.Revoke(ctx, cftest.AccountID, d.ID); err != nil {
		t.Fatal(err)
	}
	if now, err := c.Device(ctx, cftest.AccountID, d.ID); err != nil || now.Active != 0 {
		t.Fatalf("after revoking %+v, %v", now, err)
	}
	if err := c.Restore(ctx, cftest.AccountID, before[0].ID); err != nil {
		t.Fatal(err)
	}
	after, _ := c.Registrations(ctx, cftest.AccountID, d.ID)
	if !after[0].Revoked.IsZero() || after[1].Revoked.IsZero() {
		t.Fatalf("restored %+v", after)
	}
	if err := c.DeleteDevice(ctx, cftest.AccountID, d.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Device(ctx, cftest.AccountID, d.ID); err == nil {
		t.Fatal("the device is still there")
	}
}

func TestProfiles(t *testing.T) {
	s := cftest.Demo()
	c, ctx := client(s), t.Context()
	if got := names(profiles(t, s)); got != "Engineers,Contractors,Kiosks," {
		t.Fatalf("Profiles = %s", got)
	}
	made, err := c.AddProfile(ctx, cftest.AccountID, devices.Profile{Name: "Interns", Match: `identity.email == "sam@example.com"`, Enabled: true, Mode: devices.DNSOnly, Protocol: devices.MASQUE, Locked: true})
	if err != nil || made.ID == "" || made.Mode != devices.DNSOnly || !made.Locked || made.Leave || made.Precedence <= 300 {
		t.Fatalf("AddProfile = %+v, %v", made, err)
	}
	if list, err := c.MoveProfile(ctx, cftest.AccountID, made.ID, profile(t, s, "Engineers").ID); err != nil || names(list) != "Interns,Engineers,Contractors,Kiosks," || names(profiles(t, s)) != names(list) {
		t.Fatalf("moved to %s, %v", names(list), err)
	}
	if err := c.DeleteProfile(ctx, cftest.AccountID, made.ID); err != nil {
		t.Fatal(err)
	}
	if err := c.DeleteProfile(ctx, cftest.AccountID, ""); err == nil {
		t.Fatal("the default profile was deleted")
	}
	if got := names(profiles(t, s)); got != "Engineers,Contractors,Kiosks," {
		t.Fatalf("after deleting %s", got)
	}
}

// TestUpdateProfile sends what was changed alone, keeps what was changed elsewhere, and notices a change of the same setting.
func TestUpdateProfile(t *testing.T) {
	s := cftest.Demo()
	c, ctx := client(s), t.Context()
	old := profile(t, s, "Kiosks")
	next := old
	next.Name = "Kiosk"
	other := old
	other.SupportURL = "https://help.example.com"
	if _, err := c.UpdateProfile(ctx, cftest.AccountID, old, other); err != nil {
		t.Fatal(err)
	}
	now, err := c.UpdateProfile(ctx, cftest.AccountID, old, next)
	if err != nil || now.Name != "Kiosk" || now.SupportURL != "https://help.example.com" || now.Mode != devices.Proxy {
		t.Fatalf("UpdateProfile = %+v, %v", now, err)
	}
	if !slices.Contains(now.Settings(), devices.Setting{Name: "service_mode_v2.port", Value: "40000"}) {
		t.Fatalf("the port is not among %v", now.Settings())
	}
	next.Name = "Stand"
	if _, err := c.UpdateProfile(ctx, cftest.AccountID, old, next); !errors.Is(err, devices.ErrChanged) {
		t.Fatalf("a name changed elsewhere was replaced: %v", err)
	}
	usual := profile(t, s, "")
	next = usual
	next.Leave = false
	if now, err := c.UpdateProfile(ctx, cftest.AccountID, usual, next); err != nil || now.Leave || !now.Default {
		t.Fatalf("the default profile is %+v, %v", now, err)
	}
}

func TestSplit(t *testing.T) {
	s := cftest.Demo()
	c, ctx := client(s), t.Context()
	id := profile(t, s, "Engineers").ID
	now, err := c.Split(ctx, cftest.AccountID, id)
	if err != nil || !now.Only || len(now.Routes) != 3 || now.Routes[2].Host != "*.intra.example.com" {
		t.Fatalf("Split = %+v, %v", now, err)
	}
	now, err = c.AddRoutes(ctx, cftest.AccountID, id, true, devices.Route{Address: "10.30.0.0/16", Description: "Lab"}, devices.Route{Address: "10.20.0.0/16"})
	if err != nil || len(now.Routes) != 4 || now.Routes[0].Description != "Offices" {
		t.Fatalf("AddRoutes = %+v, %v", now, err)
	}
	if _, err := c.AddRoutes(ctx, cftest.AccountID, id, false, devices.Route{Address: "10.40.0.0/16"}); !errors.Is(err, devices.ErrChanged) {
		t.Fatalf("a route was added the wrong way round: %v", err)
	}
	if now, err = c.RemoveRoutes(ctx, cftest.AccountID, id, true, "10.30.0.0/16"); err != nil || len(now.Routes) != 3 {
		t.Fatalf("RemoveRoutes = %+v, %v", now, err)
	}
	seen, next := now, devices.Split{Routes: []devices.Route{{Address: "10.0.0.0/8"}}}
	if now, err = c.AddRoutes(ctx, cftest.AccountID, id, true, devices.Route{Address: "10.50.0.0/16"}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.SetSplit(ctx, cftest.AccountID, id, seen, next); !errors.Is(err, devices.ErrChanged) {
		t.Fatalf("a route added meanwhile was replaced unseen: %v", err)
	}
	for range 2 {
		if _, err := c.SetSplit(ctx, cftest.AccountID, id, now, next); err != nil {
			t.Fatal(err)
		}
	}
	if now, err = c.Split(ctx, cftest.AccountID, id); err != nil || now.Only || len(now.Routes) != 1 {
		t.Fatalf("turned round it is %+v, %v", now, err)
	}
	if now, err = c.Split(ctx, cftest.AccountID, ""); err != nil || now.Only || len(now.Routes) != 12 {
		t.Fatalf("the default one is %+v, %v", now, err)
	}
}

func TestLocals(t *testing.T) {
	s := cftest.Demo()
	c, ctx := client(s), t.Context()
	id := profile(t, s, "Engineers").ID
	list, err := c.Locals(ctx, cftest.AccountID, id)
	if err != nil || len(list) != 15 || !slices.Equal(list[14].Servers, []string{"10.20.0.53", "10.20.1.53"}) {
		t.Fatalf("Locals = %+v, %v", list, err)
	}
	old, next := list[14], list[14]
	next.Servers = []string{"10.20.0.54"}
	if list, err = c.SaveLocal(ctx, cftest.AccountID, id, old, next); err != nil || len(list) != 15 || !slices.Equal(list[14].Servers, next.Servers) || list[14].Description != "Wiki and tickets" {
		t.Fatalf("SaveLocal = %+v, %v", list, err)
	}
	if _, err = c.SaveLocal(ctx, cftest.AccountID, id, old, next); !errors.Is(err, devices.ErrChanged) {
		t.Fatalf("a domain changed elsewhere was replaced: %v", err)
	}
	if _, err = c.SaveLocal(ctx, cftest.AccountID, id, devices.Local{}, devices.Local{Suffix: "corp"}); !errors.Is(err, devices.ErrChanged) {
		t.Fatalf("a domain was added twice: %v", err)
	}
	if list, err = c.SaveLocal(ctx, cftest.AccountID, id, devices.Local{}, devices.Local{Suffix: "lab.example.com"}); err != nil || len(list) != 16 {
		t.Fatalf("adding gives %+v, %v", list, err)
	}
	if list, err = c.RemoveLocals(ctx, cftest.AccountID, id, "lab.example.com", "corp"); err != nil || len(list) != 14 {
		t.Fatalf("RemoveLocals = %+v, %v", list, err)
	}
}

func TestParse(t *testing.T) {
	routes, bad := devices.ParseRoutes("10.1.2.3/8, Offices\n\n2001:DB8::/32\t v6 \nhttps://Wiki.Example.com/x\n*.example.com，全部\n10.0.0.0/8\n192.0.2.1")
	want := []devices.Route{{Address: "10.0.0.0/8", Description: "Offices"}, {Address: "2001:db8::/32", Description: "v6"}, {Host: "wiki.example.com"}, {Host: "*.example.com", Description: "全部"}, {Address: "192.0.2.1"}}
	if bad != "" || !reflect.DeepEqual(routes, want) {
		t.Errorf("ParseRoutes = %+v, %q", routes, bad)
	}
	for text, want := range map[string]string{"10.0.0.0/33": "10.0.0.0/33", "a b": "a b", "wiki": "wiki", "example.com\n, only words": ", only words", "a b, Wiki": "a b, Wiki"} {
		if routes, bad := devices.ParseRoutes(text); routes != nil || bad != want {
			t.Errorf("ParseRoutes(%q) = %v, %q", text, routes, bad)
		}
	}
	for text, want := range map[string]string{"corp": "corp", "*.Intra.example.com": "intra.example.com", ".local": "local"} {
		if s, ok := devices.ParseSuffix(text); !ok || s != want {
			t.Errorf("ParseSuffix(%q) = %q, %v", text, s, ok)
		}
	}
	for _, text := range []string{"", "a b", "-x"} {
		if s, ok := devices.ParseSuffix(text); ok {
			t.Errorf("ParseSuffix(%q) = %q", text, s)
		}
	}
	if servers, bad := devices.ParseServers(" 10.0.0.1，10.0.0.2 10.0.0.1\n2001:DB8::53"); bad != "" || !slices.Equal(servers, []string{"10.0.0.1", "10.0.0.2", "2001:db8::53"}) {
		t.Errorf("ParseServers = %v, %q", servers, bad)
	}
	if _, bad := devices.ParseServers("10.0.0.1, dns.example.com"); bad != "dns.example.com" {
		t.Errorf("the bad server is %q", bad)
	}
}

// TestOddAnswers reads answers without their fields, or null in place of a list.
func TestOddAnswers(t *testing.T) {
	for _, body := range []string{`{"success":true,"result":null}`, `{"success":true,"result":[]}`, `{"success":true,"result":[{}]}`, `{"success":true,"result":[{"id":"a","policy_id":"a","last_seen_user":null,"last_seen_registration":null,"service_mode_v2":null,"dns_server":null,"user":null}]}`} {
		s := cftest.Demo()
		answer := func(path string, body string) {
			s.Handle("GET /accounts/{account}/devices/"+path, func(*cftest.Request) cftest.Response { return cftest.Raw("application/json", []byte(body)) })
		}
		for _, path := range []string{"physical-devices", "registrations", "policies", "policy/include", "policy/exclude", "policy/fallback_domains"} {
			answer(path, body)
		}
		answer("policy", `{"success":true,"result":{}}`)
		c, ctx := client(s), t.Context()
		_, err := c.Devices(ctx, cftest.AccountID, devices.Query{}, "")
		_, err2 := c.Registrations(ctx, cftest.AccountID, "d")
		list, err3 := c.Profiles(ctx, cftest.AccountID)
		_, err4 := c.Split(ctx, cftest.AccountID, "")
		_, err5 := c.Locals(ctx, cftest.AccountID, "")
		if err := errors.Join(err, err2, err3, err4, err5); err != nil {
			t.Errorf("%s: %v", body, err)
		}
		if len(list) == 0 || !list[len(list)-1].Default {
			t.Errorf("%s: no default profile in %+v", body, list)
		}
	}
}

func TestRefused(t *testing.T) {
	s := cftest.Demo()
	s.Handle("POST /accounts/{account}/devices/physical-devices/{id}/revoke", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	if err := client(s).Revoke(t.Context(), cftest.AccountID, "d"); err == nil {
		t.Fatal("no error")
	}
}
