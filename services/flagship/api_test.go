package flagship_test

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/flagship"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

const oneFlag = "/accounts/{account}/flagship/apps/{app}/flags/{flag}"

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

func TestApps(t *testing.T) {
	c := flagship.NewClient(cftest.Demo().Session())
	apps, err := c.Apps(t.Context(), cftest.AccountID)
	if err != nil || len(apps) != 2 || apps[0].Name != "mobile-app" || apps[1].ID != cftest.FlagshipAppID || apps[1].Updated.IsZero() || apps[1].UpdatedBy == "" {
		t.Fatalf("got %+v, %v", apps, err)
	}
	made, err := c.CreateApp(t.Context(), cftest.AccountID, "internal-tools")
	if err != nil || made.ID == "" || made.Name != "internal-tools" {
		t.Fatalf("got %+v, %v", made, err)
	}
	if now, err := c.RenameApp(t.Context(), cftest.AccountID, made.ID, "tools"); err != nil || now.Name != "tools" || now.ID != made.ID {
		t.Errorf("got %+v, %v", now, err)
	}
	if err := c.DeleteApp(t.Context(), cftest.AccountID, made.ID); err != nil {
		t.Error(err)
	}
	if err := c.DeleteApp(t.Context(), cftest.AccountID, cftest.FlagshipAppID); err == nil {
		t.Error("an app that a Worker is bound to was deleted")
	}
}

func TestFlags(t *testing.T) {
	c := flagship.NewClient(cftest.Demo().Session())
	list, err := c.Flags(t.Context(), cftest.AccountID, cftest.FlagshipAppID)
	if err != nil || len(list) != 4 {
		t.Fatalf("got %+v, %v", list, err)
	}
	if f := list[0]; f.Key != "banner" || f.Type != flagship.String || !f.Enabled || f.Default != "summer" || !reflect.DeepEqual(f.Variations, []flagship.Variation{{Name: "none", Value: `""`}, {Name: "summer", Value: `"Summer sale: 20% off"`}}) || len(f.Rules) != 0 {
		t.Errorf("the first is %+v", f)
	}
	if f := list[1]; f.Type != flagship.JSON || len(f.Rules) != 1 || !f.Rules[0].Grouped() || f.Rules[0].Conditions[1].Logic != "OR" || len(f.Rules[0].Conditions[1].Clauses) != 2 {
		t.Errorf("the second is %+v", f)
	}
	names, lists := list[1].Attributes()
	if !reflect.DeepEqual(names, []string{"plan", "country", "groups"}) || !lists["groups"] || lists["plan"] {
		t.Errorf("its rules look at %v, lists %v", names, lists)
	}
	f := list[2]
	if f.Key != "new-checkout" || f.Type != flagship.Boolean || len(f.Rules) != 2 || f.Rules[0].Serve != "on" || f.Rules[0].Conditions[0].Value != "enterprise" || !reflect.DeepEqual(f.Rules[1].Rollout, &flagship.Rollout{Percentage: 20, Attribute: "userId"}) {
		t.Errorf("the third is %+v", f)
	}
}

// TestFlagPages reads every page of an app's flags.
func TestFlagPages(t *testing.T) {
	fake := cftest.New()
	flag := func(key string) map[string]any {
		return map[string]any{"key": key, "type": "boolean", "enabled": true, "default_variation": "on", "variations": map[string]any{"on": true}, "rules": nil}
	}
	fake.Handle("GET /accounts/{account}/flagship/apps/{app}/flags", func(r *cftest.Request) cftest.Response {
		answer := map[string]any{"success": true, "result": []any{flag("b")}, "result_info": map[string]any{"cursors": map[string]any{"after": "next"}}}
		if r.URL.Query().Get("cursor") == "next" {
			answer = map[string]any{"success": true, "result": []any{flag("a")}, "result_info": nil}
		}
		data, _ := json.Marshal(answer)
		return cftest.Raw("application/json", data)
	})
	list, err := flagship.NewClient(fake.Session()).Flags(t.Context(), "a", "p")
	if err != nil || len(list) != 2 || list[0].Key != "a" || list[1].Key != "b" {
		t.Errorf("got %+v, %v", list, err)
	}
}

// TestUpdateKeeps sends a flag back whole, with what this package does not know of it and the words of what did not change.
func TestUpdateKeeps(t *testing.T) {
	fake := cftest.New()
	fake.Handle("GET "+oneFlag, func(*cftest.Request) cftest.Response {
		return cftest.Result(json.RawMessage(`{"key":"f","description":"d","type":"number","enabled":true,"default_variation":"a","variations":{"a":1.50,"b":2},"metadata":{"team":"web"},"updated_at":"2026-12-01T00:00:00Z","updated_by":"x",
			"rules":[{"priority":7,"conditions":[{"attribute":"n","operator":"equals","value":12345678901234567890,"note":1}],"serve_variation":"b","rollout":{"percentage":5,"attribute":"id","seed":"s"},"label":"l"}]}`))
	})
	var sent []byte
	fake.Handle("PUT "+oneFlag, func(r *cftest.Request) cftest.Response {
		sent = r.Body
		return cftest.Result(json.RawMessage(r.Body))
	})
	c := flagship.NewClient(fake.Session())
	if _, err := c.UpdateFlag(t.Context(), "a", "p", "f", func(f *flagship.Flag) error { f.Default = "b"; return nil }); err != nil {
		t.Fatal(err)
	}
	same(t, sent, `{"key":"f","description":"d","enabled":true,"default_variation":"b","variations":{"a":1.50,"b":2},"metadata":{"team":"web"},
		"rules":[{"priority":1,"conditions":[{"attribute":"n","operator":"equals","value":12345678901234567890,"note":1}],"serve_variation":"b","rollout":{"percentage":5,"attribute":"id","seed":"s"},"label":"l"}]}`)
	sent = nil
	no := errors.New("no")
	if _, err := c.UpdateFlag(t.Context(), "a", "p", "f", func(*flagship.Flag) error { return no }); !errors.Is(err, no) || sent != nil {
		t.Errorf("got %v, sent %s", err, sent)
	}
	if _, err := c.UpdateFlag(t.Context(), "a", "p", "f", func(f *flagship.Flag) error {
		f.Description = ""
		f.Rules = []flagship.Rule{{Serve: "a", Conditions: []flagship.Condition{{Attribute: "tags", Operator: flagship.Has, Value: "beta"}, {Logic: "OR", Clauses: []flagship.Condition{{Attribute: "x", Operator: flagship.In, Value: []any{"1", true}}}}}}, {Serve: "b", Rollout: &flagship.Rollout{Percentage: 12.5}}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	same(t, sent, `{"key":"f","enabled":true,"default_variation":"a","variations":{"a":1.50,"b":2},"metadata":{"team":"web"},"rules":[
		{"priority":1,"conditions":[{"attribute":"tags","operator":"has","value":"beta"},{"logical_operator":"OR","clauses":[{"attribute":"x","operator":"in","value":["1",true]}]}],"serve_variation":"a"},
		{"priority":2,"conditions":[],"serve_variation":"b","rollout":{"percentage":12.5}}]}`)
}

func TestSwitchAndDelete(t *testing.T) {
	c := flagship.NewClient(cftest.Demo().Session())
	f, err := c.Switch(t.Context(), cftest.AccountID, cftest.FlagshipAppID, "new-checkout", false)
	if err != nil || f.Enabled || len(f.Rules) != 2 {
		t.Errorf("got %+v, %v", f, err)
	}
	if err := c.DeleteFlag(t.Context(), cftest.AccountID, cftest.FlagshipAppID, "new-checkout"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Flag(t.Context(), cftest.AccountID, cftest.FlagshipAppID, "new-checkout"); session.KindOf(err) != session.KindNotFound {
		t.Errorf("got %v", err)
	}
}

func TestChanges(t *testing.T) {
	c := flagship.NewClient(cftest.Demo().Session())
	list, next, err := c.Changes(t.Context(), cftest.AccountID, cftest.FlagshipAppID, "new-checkout", "")
	if err != nil || next != "" || len(list) != 3 || list[0].Event != "update" || list[2].Event != "create" || list[2].Flag.Enabled || !list[1].Flag.Enabled || list[0].Flag.UpdatedBy != "ci@example.com" {
		t.Errorf("got %+v, %q, %v", list, next, err)
	}
}

func TestEvaluate(t *testing.T) {
	c := flagship.NewClient(cftest.Demo().Session())
	for _, one := range []struct {
		key     string
		context map[string]any
		want    flagship.Evaluation
	}{
		{"new-checkout", map[string]any{"plan": "enterprise"}, flagship.Evaluation{Value: "true", Variant: "on", Reason: flagship.Matched}},
		{"new-checkout", nil, flagship.Evaluation{Value: "false", Variant: "off", Reason: flagship.Fallback}},
		{"banner", nil, flagship.Evaluation{Value: `"Summer sale: 20% off"`, Variant: "summer", Reason: flagship.Static}},
		{"results-per-page", map[string]any{"country": "JP", "appVersion": 12}, flagship.Evaluation{Value: "24", Variant: "few", Reason: flagship.Disabled}},
		{"layout", map[string]any{"plan": "pro", "groups": []string{"beta"}}, flagship.Evaluation{Value: `{"columns":2,"zoom":true}`, Variant: "wide", Reason: flagship.Matched}},
	} {
		if got, err := c.Evaluate(t.Context(), cftest.AccountID, cftest.FlagshipAppID, one.key, one.context); err != nil || got != one.want {
			t.Errorf("%s for %v: got %+v, %v", one.key, one.context, got, err)
		}
	}
	if _, err := c.Evaluate(t.Context(), cftest.AccountID, cftest.FlagshipAppID, "none", nil); session.KindOf(err) != session.KindNotFound {
		t.Errorf("a flag there is not: %v", err)
	}
}

// TestParseValue takes what is typed for what it looks like, and gives back text that reads as the same.
func TestParseValue(t *testing.T) {
	for _, one := range []struct {
		op   flagship.Operator
		text string
		want any
	}{
		{flagship.Equals, " pro ", "pro"},
		{flagship.Equals, "true", true},
		{flagship.Equals, "18", json.Number("18")},
		{flagship.Equals, "-1.5", json.Number("-1.5")},
		{flagship.Equals, "１８", json.Number("18")},
		{flagship.Equals, "007", "007"},
		{flagship.Equals, `"18"`, "18"},
		{flagship.Equals, "2026-01-31T00:00:00Z", "2026-01-31T00:00:00Z"},
		{flagship.EndsWith, "18", "18"},
		{flagship.Contains, `"`, `"`},
		{flagship.In, "US, JP，DE", []any{"US", "JP", "DE"}},
		{flagship.In, `"a, b", 3, "true"`, []any{"a, b", json.Number("3"), "true"}},
	} {
		got, ok := flagship.ParseValue(one.op, one.text)
		if !ok || !reflect.DeepEqual(got, one.want) {
			t.Errorf("%s %s is %#v", one.op, one.text, got)
		}
		if again, _ := flagship.ParseValue(one.op, flagship.ValueText(one.op, got)); !reflect.DeepEqual(again, got) {
			t.Errorf("%#v comes back as %#v", got, again)
		}
	}
	for _, text := range []string{"", "  "} {
		if _, ok := flagship.ParseValue(flagship.Equals, text); ok {
			t.Errorf("%q is a value", text)
		}
	}
	if _, ok := flagship.ParseValue(flagship.In, " , "); ok {
		t.Error("nothing between commas is a list")
	}
}

// TestStrange reads answers with nothing in them.
func TestStrange(t *testing.T) {
	fake := cftest.New()
	for _, pattern := range []string{"GET /accounts/{account}/flagship/apps", "GET /accounts/{account}/flagship/apps/{app}/flags", "GET " + oneFlag, "GET " + oneFlag + "/changelog"} {
		fake.Handle(pattern, func(*cftest.Request) cftest.Response { return cftest.Result(nil) })
	}
	c := flagship.NewClient(fake.Session())
	if list, err := c.Apps(t.Context(), "a"); err != nil || len(list) != 0 {
		t.Errorf("got %v, %v", list, err)
	}
	if list, err := c.Flags(t.Context(), "a", "p"); err != nil || len(list) != 0 {
		t.Errorf("got %v, %v", list, err)
	}
	if list, _, err := c.Changes(t.Context(), "a", "p", "f", ""); err != nil || len(list) != 0 {
		t.Errorf("got %v, %v", list, err)
	}
	fake.Handle("PUT "+oneFlag, func(r *cftest.Request) cftest.Response {
		t.Errorf("a flag that could not be read is replaced by %s", r.Body)
		return cftest.Result(nil)
	})
	if f, err := c.Flag(t.Context(), "a", "p", "f"); err == nil {
		t.Errorf("no flag passes for %+v", f)
	}
	if _, err := c.UpdateFlag(t.Context(), "a", "p", "f", func(f *flagship.Flag) error { f.Description = "new"; return nil }); err == nil {
		t.Error("a flag that could not be read is changed")
	}
}
