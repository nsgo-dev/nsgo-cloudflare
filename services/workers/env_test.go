package workers_test

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workers"
)

func TestParseEnv(t *testing.T) {
	for text, want := range map[string]string{
		"":                                  "",
		"\ufeffA=1\r\nB=2\r\n":              "A=1|B=2",
		"# note\n\n  export A = b c \n":     "A=b c",
		"A=b # note\nB=#x\nC=":              "A=b|B=|C=",
		`A="b # c" # note` + "\nB='$X \\n'": `A=b # c|B=$X \n`,
		"A=\"one\\ntwo\"":                   "A=one\ntwo",
		"KEY=\"-----BEGIN\nabc=\n-----END\"\nB=1": "KEY=-----BEGIN\nabc=\n-----END|B=1",
		"A='it\\'s'\nB=`x\"y`":                    `A=it\'s|B=x"y`,
		`A='C:\'` + "\nB=1":                       `A=C:\|B=1`,
		"A=1\nB=2\nA=3":                           "B=2|A=3",
		"A=b=c":                                   "A=b=c",
		"a.b-c=1":                                 "a.b-c=1",
	} {
		all, err := workers.ParseEnv(text)
		parts := make([]string, len(all))
		for i, v := range all {
			parts[i] = v.Name + "=" + v.Value
			if !v.Secret {
				t.Errorf("%s of %q is no secret", v.Name, text)
			}
		}
		if got := strings.Join(parts, "|"); err != nil || got != want {
			t.Errorf("ParseEnv(%q) = %q, %v, want %q", text, got, err, want)
		}
	}
	for text, line := range map[string]int{"A=1\nhunter2": 2, "A B=1": 1, "=1": 1, "\n\nA=\"open\nB=1": 3, `A="b" hunter2`: 1} {
		_, err := workers.ParseEnv(text)
		if e, ok := errors.AsType[*workers.EnvError](err); !ok || e.Line != line || strings.Contains(err.Error(), "hunter2") {
			t.Errorf("ParseEnv(%q): %v, want line %d", text, err, line)
		}
	}
}

func TestSetVariables(t *testing.T) {
	s := cftest.Demo()
	w := watch(t, s)
	var bulk []string
	inner := w.answer
	w.answer = func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/secrets-bulk") {
			data, _ := io.ReadAll(r.Body)
			r.Body = io.NopCloser(strings.NewReader(string(data)))
			bulk = append(bulk, string(data))
		}
		return inner(r)
	}
	c, ctx := workers.NewClient(w.session()), t.Context()
	secret := func(name, value string) workers.Variable {
		return workers.Variable{Name: name, Value: value, Secret: true}
	}

	// Secrets alone go by their own request, which says nothing of the rest.
	if err := c.SetVariables(ctx, account, "acme-api", []workers.Variable{secret("SESSION_KEY", "new"), secret("API_TOKEN", "t")}); err != nil {
		t.Fatal(err)
	}
	if want := `{"secrets":{"API_TOKEN":{"name":"API_TOKEN","text":"t","type":"secret_text"},"SESSION_KEY":{"name":"SESSION_KEY","text":"new","type":"secret_text"}}}`; len(bulk) != 1 || bulk[0] != want || len(w.sent) != 0 {
		t.Fatalf("sent %s and %d changes", bulk, len(w.sent))
	}
	if !has(t, s, workers.Binding{Name: "API_TOKEN", Type: "secret_text"}) || !has(t, s, workers.Binding{Name: "DB", Type: "d1", Target: "7f3c1a52-0f0b-4a8e-9c57-2c5b7a9d1e42"}) {
		t.Error("the secrets are not all that changed")
	}

	// With a variable among them they are one change, which keeps the rest by name.
	if err := c.SetVariables(ctx, account, "acme-api", []workers.Variable{{Name: "HOST", Value: "h"}, {Name: "REGION", Value: "us"}, secret("STRIPE_SECRET", "s")}); err != nil {
		t.Fatal(err)
	}
	got := w.bindings(t)
	if len(bulk) != 1 || len(w.sent) != 1 || len(got) != 14 || got["HOST"] != `{"name":"HOST","text":"h","type":"plain_text"}` || got["REGION"] != `{"name":"REGION","text":"us","type":"plain_text"}` ||
		got["STRIPE_SECRET"] != `{"name":"STRIPE_SECRET","text":"s","type":"secret_text"}` || got["SESSION_KEY"] != `{"name":"SESSION_KEY","type":"inherit"}` {
		t.Errorf("sent %v", got)
	}

	// A variable becomes a secret by the same change, as the secrets' own request refuses its name.
	if err := c.SetVariables(ctx, account, "acme-api", []workers.Variable{secret("REGION", "eu")}); err != nil || len(w.sent) != 2 || !has(t, s, workers.Binding{Name: "REGION", Type: "secret_text"}) {
		t.Errorf("a variable that becomes a secret: %v, %d changes", err, len(w.sent))
	}

	for _, one := range []struct {
		v    workers.Variable
		want error
	}{{workers.Variable{Name: "SESSION_KEY", Value: "x"}, workers.ErrSecretExists}, {workers.Variable{Name: "DB", Value: "x"}, workers.ErrBindingExists}, {secret("DB", "x"), workers.ErrBindingExists}} {
		if err := c.SetVariables(ctx, account, "acme-api", []workers.Variable{secret("FINE", "x"), one.v}); !errors.Is(err, one.want) || !strings.Contains(err.Error(), one.v.Name) {
			t.Errorf("SetVariables(%+v) = %v, want %v", one.v, err, one.want)
		}
	}
	if err := c.SetVariables(ctx, account, "acme-api", nil); err != nil || len(w.sent) != 2 || len(bulk) != 1 {
		t.Errorf("setting nothing: %v, %d changes", err, len(w.sent)+len(bulk))
	}

	many := make([]workers.Variable, 110)
	for i := range many {
		many[i] = secret(fmt.Sprintf("KEY_%d", i), "x")
	}
	// More than their request takes are one change all the same, so that a refusal never leaves a part of them.
	if err := c.SetVariables(ctx, account, "auth", many); err != nil || len(bulk) != 1 || len(w.sent) != 3 || w.bindings(t)["SIGNING_KEY"] != `{"name":"SIGNING_KEY","type":"inherit"}` {
		t.Errorf("more secrets than a request takes: %v, %d requests and %d changes", err, len(bulk), len(w.sent))
	}
	if now, err := c.Secrets(ctx, account, "auth"); err != nil || len(now) != 111 {
		t.Errorf("%d secrets, %v", len(now), err)
	}
	if err := c.SetVariables(ctx, account, "acme-api", []workers.Variable{secret("BIG", strings.Repeat("x", 6<<10))}); err == nil || !strings.Contains(err.Error(), "size limit") {
		t.Errorf("a secret that is too long: %v", err)
	}
}

const envText = "# The payment provider\nSTRIPE_SECRET=sk_test_1\nWEBHOOK_KEY=\"two words\"\nREGION=us\nLOG_LEVEL=info\n"

func TestEnvFlow(t *testing.T) {
	s := cftest.Demo()
	w := watch(t, s)
	app := show(t, w.session(), 900, desktop)
	open(t, app, "acme-api", "overview")
	app.WaitFor("id:import-env", wait)
	app.Press("id:import-env")
	app.WaitFor("id:env-text", wait)
	if app.Enabled("id:env-form-submit") {
		t.Fatal("nothing can be saved")
	}
	app.Type("id:env-text", envText+"oops")
	says(app, "id:env-problem", "Line 6 is not NAME=value.")
	if app.Enabled("id:env-form-submit") {
		t.Fatal("a text that cannot be read can be saved")
	}
	app.Clear("id:env-text")
	app.Type("id:env-text", envText+"DB=x")
	app.WaitFor("text:In use: D1 database", wait)
	if app.Enabled("id:env-form-submit") {
		t.Fatal("a variable can take the place of a database")
	}
	app.Clear("id:env-text")
	app.Type("id:env-text", envText)
	app.WaitFor("text:Replaces: Secret", wait)
	app.WaitFor("text:Replaces: Variable", wait)
	if app.Enabled("label:STRIPE_SECRET is a secret") {
		t.Fatal("a secret can become a variable")
	}
	if app.Exists("id:env-form >> id:wrangler-note") {
		t.Error("the form says that Wrangler overwrites secrets")
	}
	app.Press("label:REGION is a secret")
	app.Press("label:LOG_LEVEL is a secret")
	app.WaitFor("id:env-form >> id:wrangler-note", wait)
	app.Press("id:env-form-submit")
	app.WaitForGone("id:env-form", wait)
	app.WaitFor("id:binding-LOG_LEVEL", wait)
	for _, b := range []workers.Binding{{Name: "REGION", Type: "plain_text", Target: "us"}, {Name: "LOG_LEVEL", Type: "plain_text", Target: "info"}, {Name: "WEBHOOK_KEY", Type: "secret_text"}} {
		if !has(t, s, b) {
			t.Errorf("no %+v", b)
		}
	}
	if len(w.sent) != 1 {
		t.Errorf("%d changes, not one", len(w.sent))
	}
	app.Press("id:import-env")
	app.WaitFor("id:env-text", wait)
	if app.Exists("id:env-name") {
		t.Error("the values stay in the form after it closed")
	}
}

// TestEnvFile reads a file from the secrets' tab, and takes away the copy of it that a phone hands over.
func TestEnvFile(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	file := filepath.Join(t.TempDir(), ".env.production")
	if err := os.WriteFile(file, []byte(envText), 0o600); err != nil {
		t.Fatal(err)
	}
	app.PickFiles = func(nsgotest.FilePick) []core.File {
		return []core.File{{Name: ".env.production", Path: file, Temporary: true}}
	}
	open(t, app, "auth", "secrets")
	app.WaitFor("id:import-env", wait)
	app.Press("id:import-env")
	app.WaitFor("id:env-file", wait)
	app.Press("id:env-file")
	app.WaitFor("label:LOG_LEVEL is a secret", wait)
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Errorf("the copy stays: %v", err)
	}
	app.Press("id:env-form-submit")
	app.WaitForGone("id:env-form", wait)
	app.WaitFor("id:secret-WEBHOOK_KEY", wait)
	if got := sent(s, "PATCH /accounts/"+account+"/workers/scripts/auth/"); !slices.Equal(got, []string{"PATCH /accounts/" + account + "/workers/scripts/auth/secrets-bulk"}) {
		t.Errorf("sent %v", got)
	}
}

// TestEnvFileLate forgets a file whose text comes after the form closed.
func TestEnvFileLate(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("a pipe has no path there")
	}
	app := start(t, cftest.Demo(), 900)
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	app.PickFiles = func(nsgotest.FilePick) []core.File {
		return []core.File{{Name: ".env", Path: fmt.Sprintf("/dev/fd/%d", r.Fd())}}
	}
	open(t, app, "auth", "secrets")
	app.WaitFor("id:import-env", wait)
	app.Press("id:import-env")
	app.WaitFor("id:env-file", wait)
	app.Press("id:env-file")
	app.Press("id:env-form-cancel")
	app.WaitForGone("id:env-form", wait)
	if _, err := w.WriteString(envText); err != nil {
		t.Fatal(err)
	}
	w.Close()
	time.Sleep(100 * time.Millisecond)
	app.Press("id:import-env")
	app.WaitFor("id:env-text", wait)
	if app.Exists("id:env-name") {
		t.Error("the form opens with the values of a file from before")
	}
}

// TestEnvRefresh learns from a refresh of the secrets' tab which names are taken by now.
func TestEnvRefresh(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	open(t, app, "auth", "secrets")
	app.WaitFor("id:import-env", wait)
	if err := workers.NewClient(s.Session()).AddBindings(t.Context(), account, "auth", workers.Binding{Name: "STORE", Type: "d1", Target: "x"}); err != nil {
		t.Fatal(err)
	}
	app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
	app.Press("id:refresh")
	app.Press("id:import-env")
	app.Type("id:env-text", "STORE=x")
	app.WaitFor("text:In use: D1 database", wait)
}

func TestEnvRefused(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	open(t, app, "auth", "secrets")
	app.WaitFor("id:import-env", wait)
	app.Press("id:import-env")
	app.WaitFor("id:env-text", wait)
	s.Handle("PATCH /accounts/{account}/workers/scripts/{script}/secrets-bulk", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusBadRequest, 10054, "Variable 'BIG' exceeds the size limit of 5 KB.")
	})
	app.Type("id:env-text", "BIG=x")
	app.WaitUntil(wait, func() bool { return app.Enabled("id:env-form-submit") })
	app.Press("id:env-form-submit")
	says(app, "id:env-form-error", "exceeds the size limit")

	// Someone binds a database of that name while the form is open.
	app.Clear("id:env-text")
	app.Type("id:env-text", "STORE=x")
	if err := workers.NewClient(s.Session()).AddBindings(t.Context(), account, "auth", workers.Binding{Name: "STORE", Type: "d1", Target: "x"}); err != nil {
		t.Fatal(err)
	}
	app.Press("id:env-form-submit")
	says(app, "id:env-form-error", "has one of these names by now")
}

func TestEnvPhone(t *testing.T) {
	app := start(t, cftest.Demo(), 360)
	open(t, app, "acme-api", "secrets")
	app.WaitFor("id:import-env", wait)
	within := func(ids ...string) {
		t.Helper()
		app.Advance(time.Second)
		for _, id := range ids {
			if at := app.Find(id).WindowFrame(); at.Origin.X < 0 || at.Origin.X+at.Size.Width > 360 || at.Origin.Y+at.Size.Height > 760 {
				t.Errorf("%s is at %+v", id, at)
			}
		}
	}
	within("id:search", "id:import-env", "id:add-secret")
	if w := app.Find("id:search").WindowFrame().Size.Width; w < 120 {
		t.Errorf("the search field is %v wide", w)
	}
	if !app.Exists("label:Import .env") {
		t.Error("the button has no name")
	}
	app.Press("id:import-env")
	app.Type("id:env-text", envText)
	app.WaitFor("label:LOG_LEVEL is a secret", wait)
	within("id:env-text", "id:env-file", "id:env-form-cancel", "id:env-form-submit", "label:STRIPE_SECRET is a secret")
	if !app.Exists("label:.env") {
		t.Error("the field has no name")
	}
}

func TestEnvChinese(t *testing.T) {
	i18n.SetApp(i18n.NewCatalog("en", "zh-Hans"))
	defer i18n.SetApp(nil)
	env := desktop
	env.Locale = "zh-Hans"
	app := show(t, cftest.Demo().Session(), 900, env)
	open(t, app, "acme-api", "overview")
	app.WaitFor("text:导入 .env", wait)
	app.Press("id:import-env")
	app.Type("id:env-text", "REGION=us\nx")
	app.WaitFor("text:第 2 行不是 NAME=value。", wait)
}

// TestLookEnv saves how the import looks.
func TestLookEnv(t *testing.T) {
	look := func(prefix string, width core.Points) {
		app := show(t, cftest.Demo().Session(), width, desktop)
		open(t, app, "acme-api", "secrets")
		app.WaitFor("id:import-env", wait)
		app.Advance(time.Second)
		app.Press("id:import-env")
		app.Type("id:env-text", envText)
		app.WaitFor("label:LOG_LEVEL is a secret", wait)
		app.Press("label:LOG_LEVEL is a secret")
		app.Advance(time.Second)
		app.Screenshot(prefix + "import-env")
		app.Press("id:env-form-submit")
		app.WaitForGone("id:env-form", wait)
		app.WaitFor("id:secret-WEBHOOK_KEY", wait)
		app.Advance(time.Second)
		app.Screenshot(prefix + "secrets-import")
	}
	look("", 960)
	look("phone-", 360)
}
