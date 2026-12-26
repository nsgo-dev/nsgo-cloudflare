package workers_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workers"
)

// TestSetRuntime sends what changes alone, with every binding as one to inherit.
func TestSetRuntime(t *testing.T) {
	s := cftest.Demo()
	w := watch(t, s)
	c, ctx := workers.NewClient(w.session()), t.Context()
	before, err := c.Settings(ctx, account, "acme-api")
	if err != nil || before.CPULimit != 200*time.Millisecond {
		t.Fatalf("Settings = %+v, %v", before, err)
	}
	date, flags, none, limit, unlimited := "2026-11-20", []string{"nodejs_compat", "global_navigator"}, []string{}, 50*time.Second, time.Duration(0)
	for _, one := range []struct {
		to        workers.RuntimeChange
		key, want string
	}{
		{workers.RuntimeChange{CompatibilityDate: &date}, "compatibility_date", `"2026-11-20"`},
		{workers.RuntimeChange{CompatibilityFlags: &flags}, "compatibility_flags", `["nodejs_compat","global_navigator"]`},
		{workers.RuntimeChange{CompatibilityFlags: &none}, "compatibility_flags", `[]`},
		{workers.RuntimeChange{Placement: new("aws:us-east-1")}, "placement", `{"region":"aws:us-east-1"}`},
		{workers.RuntimeChange{Placement: new("db.example.com:5432")}, "placement", `{"host":"db.example.com:5432"}`},
		{workers.RuntimeChange{Placement: new("api.example.com")}, "placement", `{"hostname":"api.example.com"}`},
		{workers.RuntimeChange{Placement: new("smart")}, "placement", `{"mode":"smart"}`},
		{workers.RuntimeChange{Placement: new("")}, "placement", `{}`},
		// The other limit stays.
		{workers.RuntimeChange{CPULimit: &limit}, "limits", `{"cpu_ms":50000,"subrequests":500}`},
		{workers.RuntimeChange{CPULimit: &unlimited}, "limits", `{"subrequests":500}`},
	} {
		if err := c.SetRuntime(ctx, account, "acme-api", one.to); err != nil {
			t.Fatalf("SetRuntime(%s): %v", one.want, err)
		}
		sent := w.sent[len(w.sent)-1]
		if len(sent) != 2 || string(sent[one.key]) != one.want {
			t.Errorf("sent %s, not %s of %s", sent, one.want, one.key)
		}
		if got := w.bindings(t); len(got) != 12 || got["STRIPE_SECRET"] != `{"name":"STRIPE_SECRET","type":"inherit"}` {
			t.Errorf("the bindings are sent as %v", got)
		}
	}
	after, err := c.Settings(ctx, account, "acme-api")
	if err != nil || after.CompatibilityDate != date || len(after.CompatibilityFlags) != 0 || after.Placement != "" || after.CPULimit != 0 || !slices.Equal(after.Bindings, before.Bindings) {
		t.Errorf("Settings = %+v, %v", after, err)
	}
	if err := c.SetRuntime(ctx, account, "auth", workers.RuntimeChange{CPULimit: &limit}); err != nil || string(w.sent[len(w.sent)-1]["limits"]) != `{"cpu_ms":50000}` {
		t.Errorf("a first limit: %v, sent %s", err, w.sent[len(w.sent)-1])
	}
}

func TestSetRuntimeRefused(t *testing.T) {
	s := cftest.Demo()
	c, ctx := workers.NewClient(s.Session()), t.Context()
	long, unlimited := time.Hour, time.Duration(0)
	for want, to := range map[string]workers.RuntimeChange{
		"in the future":                {CompatibilityDate: new("2999-01-01")},
		"No such compatibility flag":   {CompatibilityFlags: &[]string{"Not-One"}},
		"must be between 1 and 300000": {CPULimit: &long},
	} {
		if err := c.SetRuntime(ctx, account, "acme-api", to); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("got %v, want %q", err, want)
		}
	}
	// Cloudflare may answer that nothing was cleared, which its documentation does not say how to do.
	s.Handle("PATCH /accounts/{account}/workers/scripts/{script}/settings", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"placement": map[string]any{"mode": "smart"}, "limits": map[string]any{"cpu_ms": 200}})
	})
	for _, to := range []workers.RuntimeChange{{Placement: new("")}, {CPULimit: &unlimited}} {
		if err := c.SetRuntime(ctx, account, "acme-api", to); !errors.Is(err, workers.ErrSettingKept) {
			t.Errorf("a setting that stays: %v", err)
		}
	}
	if err := c.SetRuntime(ctx, account, "nobody", workers.RuntimeChange{CPULimit: &long}); err == nil {
		t.Error("a script that is not there was changed")
	}
}

func TestRuntimeFlow(t *testing.T) {
	s := cftest.Demo()
	w := watch(t, s)
	app := show(t, w.session(), 900, desktop)
	open(t, app, "acme-api", "overview")
	app.WaitFor("id:runtime >> text:200 ms", wait)
	app.Press("id:edit-runtime")
	app.WaitFor("id:runtime-form", wait)
	app.WaitFor("id:wrangler-note", wait)
	if app.Enabled("id:runtime-form-submit") || app.Exists("id:runtime-near") {
		t.Fatal("the form offers to save what there is, or asks for a place")
	}
	replace := func(id, text string) {
		app.Clear(id)
		app.Type(id, text)
	}
	replace("id:runtime-date", "2999-01-01")
	app.WaitFor("text:/A date up to today/", wait)
	replace("id:runtime-date", "2026-11-20")
	app.WaitForGone("text:/A date up to today/", wait)
	replace("id:runtime-limit", "300001")
	app.WaitFor("text:/From 1 to 300,000/", wait)
	if app.Enabled("id:runtime-form-submit") {
		t.Fatal("a limit past the most can be saved")
	}
	replace("id:runtime-limit", "5000")
	app.Press("id:runtime-placement")
	app.Press("id:placed-near")
	app.WaitFor("id:runtime-near", wait)
	if app.Enabled("id:runtime-form-submit") {
		t.Fatal("a place without a name can be saved")
	}
	app.Type("id:runtime-near", "aws:us-east-1")
	app.Type("id:runtime-flags", ", global_navigator")
	app.WaitUntil(wait, func() bool { return app.Enabled("id:runtime-form-submit") })
	app.Press("id:runtime-form-submit")
	app.WaitForGone("id:runtime-form", wait)
	app.WaitFor("id:runtime >> text:aws:us-east-1", wait)
	app.WaitFor("id:runtime >> text:nodejs_compat, global_navigator", wait)
	app.WaitFor("id:runtime >> text:/5,000/", wait)
	has(t, s, workers.Binding{})

	// Only what was touched is sent, so that places the form cannot tell stay.
	app.Press("id:edit-runtime")
	app.WaitFor("id:runtime-form >> id:runtime-near", wait)
	replace("id:runtime-limit", "")
	app.WaitUntil(wait, func() bool { return app.Enabled("id:runtime-form-submit") })
	app.Press("id:runtime-form-submit")
	app.WaitForGone("id:runtime-form", wait)
	if last := w.sent[len(w.sent)-1]; len(last) != 2 || last["limits"] == nil {
		data, _ := json.Marshal(last)
		t.Errorf("sent %s", data)
	}
}

// TestRuntimeRefused says what Cloudflare said, and keeps the form.
func TestRuntimeRefused(t *testing.T) {
	s := cftest.Demo()
	s.Handle("PATCH /accounts/{account}/workers/scripts/{script}/settings", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusBadRequest, 100328, "CPU limits are not supported for the Free plan.")
	})
	app := start(t, s, 900)
	open(t, app, "acme-api", "overview")
	app.WaitFor("id:edit-runtime", wait)
	app.Press("id:edit-runtime")
	app.Type("id:runtime-limit", "0")
	app.Press("id:runtime-form-submit")
	says(app, "id:runtime-form-error", "not supported for the Free plan")
	s.Handle("PATCH /accounts/{account}/workers/scripts/{script}/settings", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"placement": map[string]any{"mode": "smart"}})
	})
	app.Press("id:runtime-placement")
	app.Press("id:placed-default")
	app.WaitForGone("id:placed-default", wait)
	app.Press("id:runtime-form-submit")
	says(app, "id:runtime-form-error", "Clear it in its dashboard")
}

func TestRuntimePhone(t *testing.T) {
	app := start(t, cftest.Demo(), 360)
	open(t, app, "acme-api", "overview")
	app.WaitFor("id:edit-runtime", wait)
	app.ScrollIntoView("id:edit-runtime")
	app.Press("id:edit-runtime")
	app.WaitFor("id:runtime-form", wait)
	app.Press("id:runtime-placement")
	app.Press("id:placed-near")
	app.WaitFor("id:runtime-near", wait)
	app.Advance(time.Second)
	for id, label := range map[string]string{"id:runtime-date": "Compatibility date", "id:runtime-flags": "Compatibility flags", "id:runtime-placement": "Placement", "id:runtime-near": "Region or host", "id:runtime-limit": "CPU limit in ms, with Workers Paid"} {
		if !app.Exists("label:" + label) {
			t.Errorf("nothing is called %s", label)
		}
		if at := app.Find(id).WindowFrame(); at.Origin.X < 0 || at.Origin.X+at.Size.Width > 360 || at.Size.Width < 40 {
			t.Errorf("%s is at %+v", id, at)
		}
	}
	for _, id := range []string{"id:runtime-form-submit", "id:runtime-form-cancel"} {
		if at := app.Find(id).WindowFrame(); at.Origin.Y+at.Size.Height > 760 {
			t.Errorf("%s is at %+v", id, at)
		}
	}
}

// TestLookRuntime saves how the runtime and its form look.
func TestLookRuntime(t *testing.T) {
	look := func(prefix string, width core.Points) {
		app := show(t, cftest.Demo().Session(), width, desktop)
		open(t, app, "acme-api", "overview")
		app.WaitFor("id:edit-runtime", wait)
		app.WaitFor("id:chart", wait)
		app.ScrollIntoView("id:edit-runtime")
		shot := func(name string) {
			app.Advance(time.Second)
			app.Screenshot(prefix + name)
		}
		shot("runtime")
		app.Press("id:edit-runtime")
		app.WaitFor("id:runtime-form", wait)
		app.Press("id:runtime-placement")
		app.Press("id:placed-near")
		app.WaitFor("id:runtime-near", wait)
		shot("runtime-form")
	}
	look("", 960)
	look("phone-", 360)
}
