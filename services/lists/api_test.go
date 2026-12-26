package lists_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/lists"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// find is the demo account's list called name.
func find(t *testing.T, c *lists.Client, name string) lists.List {
	t.Helper()
	all, err := c.Lists(t.Context(), cftest.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(all, func(l lists.List) bool { return l.Name == name })
	if i < 0 {
		t.Fatalf("no list %s in %+v", name, all)
	}
	return all[i]
}

func items(t *testing.T, c *lists.Client, l lists.List, search string) []lists.Item {
	t.Helper()
	page, err := c.Items(t.Context(), cftest.AccountID, l.ID, lists.Query{Search: search})
	if err != nil {
		t.Fatal(err)
	}
	return page.Items
}

func TestLists(t *testing.T) {
	c := lists.NewClient(cftest.Demo().Session())
	made, err := c.Create(t.Context(), cftest.AccountID, lists.List{Name: "blocked", Kind: lists.IPs, Description: "Old"})
	if err != nil || made.ID == "" || made.Kind != lists.IPs || made.Description != "Old" {
		t.Fatalf("Create = %+v, %v", made, err)
	}
	if err := c.Describe(t.Context(), cftest.AccountID, made.ID, "New"); err != nil {
		t.Fatal(err)
	}
	if l := find(t, c, "blocked"); l.Description != "New" || l.Items != 0 || l.Expression() != "ip.src in $blocked" {
		t.Errorf("the list is %+v, %s", l, l.Expression())
	}
	if _, err := c.Create(t.Context(), cftest.AccountID, lists.List{Name: "blocked", Kind: lists.IPs}); session.Message(err) == "" {
		t.Error("two lists have one name")
	}
	if err := c.Delete(t.Context(), cftest.AccountID, find(t, c, "scrapers").ID); session.Message(err) == "" {
		t.Error("a list that a rule names was deleted")
	}
	for range 2 {
		if err := c.Delete(t.Context(), cftest.AccountID, made.ID); err != nil {
			t.Error(err)
		}
	}
	if l := find(t, c, "old_shop"); l.Kind != lists.Redirects || l.Items != 4 || l.Rules != 1 {
		t.Errorf("old_shop is %+v", l)
	}
}

// TestItems adds to a list of each kind, changes what it added and takes it off again.
func TestItems(t *testing.T) {
	c := lists.NewClient(cftest.Demo().Session())
	for name, test := range map[string]struct {
		add    lists.Item
		change func(*lists.Item)
	}{
		"office_ips":       {lists.Item{Value: "192.0.2.200", Comment: "Desk"}, func(i *lists.Item) { i.Comment = "" }},
		"partner_hosts":    {lists.Item{Value: "*.shop.example.net", Apex: true}, func(i *lists.Item) { i.Apex = false }},
		"hosting_networks": {lists.Item{Value: "4294967295"}, func(i *lists.Item) { i.Comment = "Last" }},
		"old_shop": {lists.Item{Value: "example.com/a", Redirect: lists.Redirect{Target: "https://example.com/b", Status: 308, KeepQuery: true, Subpaths: true}},
			func(i *lists.Item) {
				i.Redirect.Target, i.Redirect.Status, i.Redirect.KeepPath = "https://example.com/c", 302, true
			}},
	} {
		l := find(t, c, name)
		if err := c.Add(t.Context(), cftest.AccountID, l.ID, l.Kind, []lists.Item{test.add}); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		same := func(want lists.Item) string {
			t.Helper()
			found := items(t, c, l, want.Value)
			if len(found) != 1 {
				t.Fatalf("%s: %d items are %s", name, len(found), want.Value)
			}
			id := found[0].ID
			found[0].ID, found[0].Modified = "", want.Modified
			if found[0] != want {
				t.Errorf("%s: %+v, not %+v", name, found[0], want)
			}
			return id
		}
		id := same(test.add)
		want := test.add
		test.change(&want)
		if err := c.Update(t.Context(), cftest.AccountID, l.ID, l.Kind, id, func(i *lists.Item) error { test.change(i); i.Value = "other"; return nil }); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		same(want)
		if err := c.Remove(t.Context(), cftest.AccountID, l.ID, []string{id}); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if now := find(t, c, name); now.Items != l.Items {
			t.Errorf("%s has %d items, not %d", name, now.Items, l.Items)
		}
	}
}

func TestPages(t *testing.T) {
	c := lists.NewClient(cftest.Demo().Session())
	l := find(t, c, "scrapers")
	q := lists.Query{}
	seen := map[string]bool{}
	pages := 0
	for {
		page, err := c.Items(t.Context(), cftest.AccountID, l.ID, q)
		if err != nil {
			t.Fatal(err)
		}
		for _, i := range page.Items {
			seen[i.Value] = true
		}
		if pages++; page.Cursor == "" {
			break
		}
		q.Cursor = page.Cursor
	}
	if pages != 2 || len(seen) != l.Items {
		t.Errorf("%d items in %d pages, not %d", len(seen), pages, l.Items)
	}
}

// TestOperation says why a change that Cloudflare took did not happen.
func TestOperation(t *testing.T) {
	s := cftest.Demo()
	c := lists.NewClient(s.Session())
	l := find(t, c, "office_ips")
	many := make([]lists.Item, 9900)
	for i := range many {
		many[i].Value = fmt.Sprintf("10.%d.%d.1", i/250, i%250)
	}
	err := c.Add(t.Context(), cftest.AccountID, l.ID, l.Kind, many)
	if failed, ok := errors.AsType[*lists.OperationError](err); !ok || !strings.Contains(failed.Message, "10000 items") {
		t.Errorf("too many items gave %v", err)
	}
	if n := find(t, c, "office_ips").Items; n != l.Items {
		t.Errorf("a failed change left %d items", n)
	}
	asked := 0
	s.Handle("GET /accounts/{account}/rules/lists/bulk_operations/{operation}", func(*cftest.Request) cftest.Response {
		asked++
		return cftest.Result(map[string]any{"id": "x", "status": []string{"pending", "running", "failed"}[asked-1]})
	})
	if err := c.Remove(t.Context(), cftest.AccountID, l.ID, []string{items(t, c, l, "")[0].ID}); err == nil || asked != 3 {
		t.Errorf("a change that failed without a reason gave %v after %d questions", err, asked)
	}
	if err := c.Add(t.Context(), cftest.AccountID, l.ID, l.Kind, []lists.Item{{Value: "192.0.2.300"}}); session.Message(err) == "" {
		t.Error("something else than an address was taken")
	}
}

// TestUnknown tells a change that Cloudflare took, and of which nothing more could be learned, from one it refused.
func TestUnknown(t *testing.T) {
	for name, answer := range map[string]cftest.Response{
		"refused": cftest.Refuse(http.StatusForbidden, 10000, "Authentication error"),
		"empty":   cftest.Result(nil),
	} {
		s := cftest.Demo()
		c := lists.NewClient(s.Session())
		l := find(t, c, "office_ips")
		s.Handle("GET /accounts/{account}/rules/lists/bulk_operations/{operation}", func(*cftest.Request) cftest.Response { return answer })
		err := c.Add(t.Context(), cftest.AccountID, l.ID, l.Kind, []lists.Item{{Value: "192.0.2.9"}})
		if failed, ok := errors.AsType[*lists.OperationError](err); !ok || !failed.Unknown || failed.Message == "" {
			t.Errorf("%s: %+v", name, err)
		}
		if _, ok := session.AsAPIError(err); ok {
			t.Errorf("%s: the change passes for one that was refused", name)
		}
		if err := c.Add(t.Context(), cftest.AccountID, l.ID, l.Kind, []lists.Item{{Value: "192.0.2.300"}}); session.Message(err) == "" || errors.As(err, new(*lists.OperationError)) {
			t.Errorf("%s: a refused change gave %v", name, err)
		}
	}
}

// TestMissingItem writes nothing back from an answer that leaves the item out.
func TestMissingItem(t *testing.T) {
	s := cftest.Demo()
	c := lists.NewClient(s.Session())
	l := find(t, c, "hosting_networks")
	s.Handle("GET /accounts/{account}/rules/lists/{list}/items/{item}", func(*cftest.Request) cftest.Response { return cftest.Result(nil) })
	if err := c.Update(t.Context(), cftest.AccountID, l.ID, l.Kind, "x", func(i *lists.Item) error { i.Comment = "New"; return nil }); err == nil {
		t.Error("an item that is not there was changed")
	}
	if n := find(t, c, "hosting_networks").Items; n != l.Items {
		t.Errorf("the list has %d items, not %d", n, l.Items)
	}
}

// TestRules turns a list on, edits its rule and deletes it, and leaves every other rule as it was, with the parts this package does not know.
func TestRules(t *testing.T) {
	s := cftest.Demo()
	c := lists.NewClient(s.Session())
	raw := func() []map[string]any {
		var set struct{ Rules []map[string]any }
		if err := s.Session().JSON(t.Context(), http.MethodGet, "accounts/"+cftest.AccountID+"/rulesets/phases/http_request_redirect/entrypoint", nil, nil, &set); err != nil {
			t.Fatal(err)
		}
		return set.Rules
	}
	text := func(v any) string { b, _ := json.Marshal(v); return string(b) }
	before := raw()
	set, err := c.AddRule(t.Context(), cftest.AccountID, lists.RuleFor("uk_offers"))
	if err != nil || len(set.Rules) != 3 {
		t.Fatalf("AddRule = %+v, %v", set, err)
	}
	made := set.Rules[2]
	if made.List != "uk_offers" || made.Key != lists.FullURI || made.Expression != "http.request.full_uri in $uk_offers" || !made.Enabled {
		t.Errorf("the rule is %+v", made)
	}
	if set, err = c.EditRule(t.Context(), cftest.AccountID, made.ID, func(r *lists.Rule) error {
		r.List, r.Expression = "old_shop", "http.request.full_uri in $old_shop"
		return nil
	}); err != nil || set.Rules[2].List != "old_shop" {
		t.Errorf("EditRule = %+v, %v", set, err)
	}
	for range 2 {
		if set, err = c.DeleteRule(t.Context(), cftest.AccountID, set.ID, made.ID); err != nil || len(set.Rules) != 2 {
			t.Errorf("DeleteRule = %+v, %v", set, err)
		}
	}
	if after := raw(); text(after) != text(before) {
		t.Errorf("the other rules became %s", text(after))
	}
	theirs := set.Rules[1]
	if _, err := c.EditRule(t.Context(), cftest.AccountID, theirs.ID, func(r *lists.Rule) error { r.Enabled = true; return nil }); err != nil {
		t.Fatal(err)
	}
	after := raw()[1]
	for name, was := range before[1] {
		if name != "enabled" && name != "last_updated" && text(after[name]) != text(was) {
			t.Errorf("turning a rule on changed its %s from %s to %s", name, text(was), text(after[name]))
		}
	}
	if after["enabled"] != true {
		t.Error("the rule is still off")
	}
	if _, err := c.EditRule(t.Context(), cftest.AccountID, "gone", func(*lists.Rule) error { return nil }); !errors.Is(err, lists.ErrGone) {
		t.Errorf("a rule that is gone gave %v", err)
	}
}

// TestFirstRule makes the ruleset of an account that has none, and tells that from an account that is not there.
func TestFirstRule(t *testing.T) {
	s := cftest.Demo()
	c := lists.NewClient(s.Session())
	s.Handle("GET /accounts/{account}/rulesets/phases/{phase}/entrypoint", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusNotFound, 10003, "could not find entrypoint ruleset")
	})
	var sent map[string]any
	s.Handle("POST /accounts/{account}/rulesets", func(r *cftest.Request) cftest.Response {
		r.Decode(&sent)
		sent["id"] = "new"
		return cftest.Result(sent)
	})
	if set, err := c.Rules(t.Context(), cftest.AccountID); err != nil || set.ID != "" || len(set.Rules) != 0 {
		t.Errorf("an account without rules has %+v, %v", set, err)
	}
	set, err := c.AddRule(t.Context(), cftest.AccountID, lists.RuleFor("old_shop"))
	if err != nil || len(set.Rules) != 1 || sent["kind"] != "root" || sent["phase"] != "http_request_redirect" {
		t.Errorf("AddRule = %+v, %v, from %v", set, err, sent)
	}
	if _, err := c.Rules(t.Context(), ""); err == nil {
		t.Error("no account has no rules")
	}
}

func TestParse(t *testing.T) {
	for name, test := range map[string]struct {
		kind lists.Kind
		text string
		want []lists.Item
	}{
		"lines": {lists.IPs, "\ufeff192.0.2.1\r\n\r\n 2001:DB8::/32 ,\"The VPN, in Lisbon\"\n192.0.2.1,Again", []lists.Item{{Value: "192.0.2.1", Comment: "Again"}, {Value: "2001:db8::/32", Comment: "The VPN, in Lisbon"}}},
		// A description may read like another item, which nobody asked to block.
		"address as description": {lists.IPs, "192.0.2.1,10.0.0.7", []lists.Item{{Value: "192.0.2.1", Comment: "10.0.0.7"}}},
		"number as description":  {lists.ASNs, "64496,2024", []lists.Item{{Value: "64496", Comment: "2024"}}},
		"host as description":    {lists.Hostnames, "new.example.com,old.example.com", []lists.Item{{Value: "new.example.com", Comment: "old.example.com"}}},
		"commas":                 {lists.IPs, "192.0.2.1,Lisbon, first floor\n192.0.2.2，大阪", []lists.Item{{Value: "192.0.2.1", Comment: "Lisbon, first floor"}, {Value: "192.0.2.2", Comment: "大阪"}}},
		"hosts":                  {lists.Hostnames, "https://WWW.Example.com/a\n*.bücher.example,Books", []lists.Item{{Value: "www.example.com"}, {Value: "*.xn--bcher-kva.example", Comment: "Books"}}},
		"numbers":                {lists.ASNs, "AS13335,Us\n4294967295\n６４４９６", []lists.Item{{Value: "13335", Comment: "Us"}, {Value: "4294967295"}, {Value: "64496"}}},
		"redirects": {lists.Redirects, "example.com/a,https://example.com/b\nhttp://EXAMPLE.com/Q,\"https://example.com/x?a=1,2\",308,TRUE,false,true,",
			[]lists.Item{{Value: "example.com/a", Redirect: lists.Redirect{Target: "https://example.com/b", Status: 301}}, {Value: "http://example.com/Q", Redirect: lists.Redirect{Target: "https://example.com/x?a=1,2", Status: 308, KeepQuery: true, Subpaths: true}}}},
		"no site": {lists.Redirects, "example.com,magnet:?xt=urn:x,,,,,true", []lists.Item{{Value: "example.com", Redirect: lists.Redirect{Target: "magnet:?xt=urn:x", Status: 301, KeepPath: true}}}},
		"nothing": {lists.IPs, " \n,\n", nil},
	} {
		got, err := lists.Parse(test.kind, test.text)
		if err != nil || !slices.Equal(got, test.want) {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}
	for text, want := range map[string]struct {
		kind lists.Kind
		line int
		what lists.Problem
	}{
		"192.0.2.1\n\nhost":                     {lists.IPs, 3, lists.BadValue},
		"192.0.0.0/7":                           {lists.IPs, 1, lists.BadValue},
		"2001:db8::/11":                         {lists.IPs, 1, lists.BadValue},
		"fe80::1%en0":                           {lists.IPs, 1, lists.BadValue},
		"192.0.2.1," + strings.Repeat("x", 501): {lists.IPs, 1, lists.LongComment},
		"localhost":                             {lists.Hostnames, 1, lists.BadValue},
		"a.*.example.com":                       {lists.Hostnames, 1, lists.BadValue},
		"-1":                                    {lists.ASNs, 1, lists.BadValue},
		"4294967296":                            {lists.ASNs, 1, lists.BadValue},
		"example.com":                           {lists.Redirects, 1, lists.BadTarget},
		"example.com,/b":                        {lists.Redirects, 1, lists.BadTarget},
		"example.com,example.com:443/b":         {lists.Redirects, 1, lists.BadTarget},
		"example.com:8443,https://e.com":        {lists.Redirects, 1, lists.BadValue},
		"example.com?a,https://e.com":           {lists.Redirects, 1, lists.BadValue},
		"example.com,https://e.com,303":         {lists.Redirects, 1, lists.BadStatus},
		"example.com,https://e.com,,maybe":      {lists.Redirects, 1, lists.BadFlag},
		"192.0.2.1\n192.0.2.2,\"a\"b":           {lists.IPs, 2, lists.BadQuotes},
		"\xff\xfe1":                             {lists.IPs, 0, lists.NotText},
	} {
		_, err := lists.Parse(want.kind, text)
		if bad, ok := errors.AsType[*lists.LineError](err); !ok || bad.Line != want.line || bad.Problem != want.what || bad.Error() == "" {
			t.Errorf("%.40q: %+v, not %+v", text, err, want)
		}
	}
}

// TestLost sends no change twice when the answer does not say whether the first one worked.
func TestLost(t *testing.T) {
	s := cftest.Demo()
	c := lists.NewClient(s.Session())
	asked := 0
	lost := func(*cftest.Request) cftest.Response {
		asked++
		return cftest.Refuse(http.StatusBadGateway, 502, "Bad gateway")
	}
	const all = "POST /accounts/{account}/rules/lists"
	s.Handle(all, lost)
	s.Handle(all+"/{list}/items", lost)
	for name, do := range map[string]func() error{
		"Create": func() error {
			_, err := c.Create(t.Context(), cftest.AccountID, lists.List{Name: "a", Kind: lists.IPs})
			return err
		},
		"Add": func() error {
			return c.Add(t.Context(), cftest.AccountID, "x", lists.IPs, []lists.Item{{Value: "192.0.2.1"}})
		},
	} {
		asked = 0
		if err := do(); err == nil || asked != 1 {
			t.Errorf("%s sent %d requests, %v", name, asked, err)
		}
	}
}
