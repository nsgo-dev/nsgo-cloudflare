package aigateway_test

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/late"
	"github.com/nsgo-dev/nsgo-cloudflare/services/aigateway"
	"github.com/nsgo-dev/nsgo-cloudflare/services/secretsstore"
)

const (
	configs = gateways + "/{id}/provider_configs"
	aKey    = "sk-test-51H8xYz"
)

// secrets are the names of what the Secrets Store has for AI gateways, and for them alone.
func secrets(t *testing.T, s *cftest.Server) []string {
	t.Helper()
	c := secretsstore.NewClient(s.Session())
	stores, err := c.Stores(t.Context(), cftest.AccountID)
	if err != nil || len(stores) != 1 {
		t.Fatalf("Stores = %v, %v", stores, err)
	}
	list, err := c.List(t.Context(), cftest.AccountID, stores[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, one := range list {
		if slices.Equal(one.Scopes, []string{secretsstore.AIGateway}) && one.Name != "ANTHROPIC_API_KEY" {
			names = append(names, one.Name)
		}
	}
	return names
}

func TestKeys(t *testing.T) {
	s := cftest.Demo()
	c, ctx := aigateway.NewClient(s.Session(), cftest.AccountID), t.Context()
	list, err := c.Keys(ctx, "production")
	if err != nil || len(list) != 3 || list[0].Provider != "anthropic" || list[1].Alias != "batch" || list[2].Alias != aigateway.DefaultAlias || list[2].Preview == "" || list[2].LastUsed.IsZero() || !list[1].LastUsed.IsZero() || list[1].Modified.IsZero() {
		t.Fatalf("Keys = %+v, %v", list, err)
	}
	made, err := c.AddKey(ctx, "support-bot", "groq", "batch", aKey)
	if err != nil || made.ID == "" || made.Provider != "groq" || made.Alias != "batch" {
		t.Fatalf("AddKey = %+v, %v", made, err)
	}
	if got := secrets(t, s); !slices.Equal(got, []string{"support-bot_groq_batch"}) {
		t.Fatalf("the secrets are %q", got)
	}
	_, err = c.AddKey(ctx, "support-bot", "groq", "batch", aKey)
	if taken, ok := errors.AsType[*aigateway.SecretError](err); !ok || taken.Name != "support-bot_groq_batch" || !secretsstore.NameTaken(err) {
		t.Fatalf("AddKey again = %v", err)
	}
	if err := c.ReplaceKey(ctx, "support-bot", made.ID, "another"); err != nil {
		t.Fatal(err)
	}
	if now, err := c.Keys(ctx, "support-bot"); err != nil || len(now) != 1 || now[0].Preview == made.Preview {
		t.Fatalf("Keys after ReplaceKey = %+v, %v", now, err)
	}
	for range 2 {
		if err := c.DeleteKey(ctx, "support-bot", made.ID); err != nil {
			t.Fatal(err)
		}
	}
	if got := secrets(t, s); len(got) != 0 {
		t.Fatalf("the secrets of deleted keys are %q", got)
	}
}

// TestKeyNames calls a secret what its gateway will look for, in either of the two ways gateways have.
func TestKeyNames(t *testing.T) {
	for want, g := range map[string]map[string]any{
		"old_openai_default":            {"id": "old"},
		"old_openai_batch":              {"id": "old", "secret_name_format": "id", "secret_name_prefix": "old_"},
		"cf-aig-59bb-49fc-openai-batch": {"id": "new", "secret_name_format": "internal_id", "internal_id": "59bb-49fc"},
	} {
		s := cftest.Demo()
		s.Handle("GET "+gateways+"/{id}", func(*cftest.Request) cftest.Response { return cftest.Result(g) })
		sent := map[string]any{}
		s.Handle("POST "+configs, func(r *cftest.Request) cftest.Response {
			r.Decode(&sent)
			return cftest.Result(nil)
		})
		alias := want[strings.LastIndexAny(want, "_-")+1:]
		if _, err := aigateway.NewClient(s.Session(), cftest.AccountID).AddKey(t.Context(), "any", "openai", alias, aKey); err != nil {
			t.Fatal(err)
		}
		if got := secrets(t, s); !slices.Equal(got, []string{want}) {
			t.Errorf("the secrets are %q, want %q", got, want)
		}
		if sent["provider_slug"] != "openai" || sent["alias"] != alias || sent["default_config"] != (alias == "default") || sent["secret"] != nil {
			t.Errorf("the key went out as %v", sent)
		}
	}
}

// TestAddKeyUndone leaves no secret behind for a key the gateway did not take.
func TestAddKeyUndone(t *testing.T) {
	add := func(s *cftest.Server, ctx context.Context) (aigateway.Key, error) {
		return aigateway.NewClient(s.Session(), cftest.AccountID).AddKey(ctx, "support-bot", "openai", "default", aKey)
	}
	const secret = "support-bot_openai_default"
	broken := func(*cftest.Request) cftest.Response { return cftest.Refuse(http.StatusBadGateway, 0, "Bad gateway") }
	for name, answer := range map[string]cftest.Handler{
		"refused": func(*cftest.Request) cftest.Response {
			return cftest.Refuse(http.StatusBadRequest, 7001, "Input validation error")
		},
		"broken": broken,
	} {
		s := cftest.Demo()
		s.Handle("POST "+configs, answer)
		_, err := add(s, t.Context())
		if _, left := errors.AsType[*aigateway.SecretError](err); err == nil || left || len(secrets(t, s)) != 0 {
			t.Errorf("%s: AddKey = %v, and the secrets are %q", name, err, secrets(t, s))
		}
	}

	// Given up, it still takes the secret back.
	s := cftest.Demo()
	ctx, cancel := context.WithCancel(t.Context())
	s.Handle("POST "+configs, func(*cftest.Request) cftest.Response {
		cancel()
		return cftest.Refuse(http.StatusBadRequest, 7001, "Input validation error")
	})
	if _, err := add(s, ctx); err == nil || len(secrets(t, s)) != 0 {
		t.Errorf("given up: AddKey = %v, and the secrets are %q", err, secrets(t, s))
	}

	// An answer that fails though the key was taken.
	s = cftest.Demo()
	s.Handle("POST "+configs, broken)
	s.Handle("GET "+configs, func(r *cftest.Request) cftest.Response {
		return cftest.Page(r, []map[string]any{{"id": "k", "provider_slug": "openai", "alias": "default"}})
	})
	if k, err := add(s, t.Context()); err != nil || k.ID != "k" || !slices.Equal(secrets(t, s), []string{secret}) {
		t.Errorf("AddKey = %+v, %v, and the secrets are %q", k, err, secrets(t, s))
	}

	for name, broke := range map[string]string{"unknown": "GET " + configs, "kept": "DELETE /accounts/{account}/secrets_store/stores/{store}/secrets/{secret}"} {
		s := cftest.Demo()
		s.Handle("POST "+configs, broken)
		s.Handle(broke, func(*cftest.Request) cftest.Response {
			return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
		})
		_, err := add(s, t.Context())
		if left, ok := errors.AsType[*aigateway.SecretError](err); !ok || left.Name != secret || secretsstore.NameTaken(err) || strings.Contains(err.Error(), aKey) {
			t.Errorf("%s: AddKey = %v", name, err)
		}
	}

	s = cftest.Demo()
	s.Handle("GET /accounts/{account}/secrets_store/stores", func(r *cftest.Request) cftest.Response { return cftest.Page(r, []any{}) })
	if _, err := add(s, t.Context()); !errors.Is(err, aigateway.ErrNoStore) {
		t.Errorf("AddKey without a store = %v", err)
	}
}

// openKeys opens the provider keys of the gateway called id.
func openKeys(t *testing.T, s server, width core.Points, id string) *nsgotest.App {
	t.Helper()
	app := open(t, s, width, id)
	app.Press("id:tab-keys")
	app.WaitUntil(wait, func() bool { return app.Exists("id:keys") || app.Exists("id:no-keys") })
	return app
}

// choose is pick for a control that no page scrolls to.
func choose(app *nsgotest.App, id, name string) {
	app.Press("id:" + id)
	app.WaitFor("role:option >> text:"+name, wait)
	app.Press("role:option >> text:" + name)
}

// act presses an item of the menu of a key.
func act(app *nsgotest.App, key, item string) {
	app.Press("id:key-menu-" + key)
	app.WaitFor("id:"+item, wait)
	app.Press("id:" + item)
}

func TestKeysView(t *testing.T) {
	s := cftest.Demo()
	app := openKeys(t, s, 900, "support-bot")
	app.WaitFor("id:no-keys", wait)
	app.Press("id:add-key")
	app.WaitFor("id:key-form", wait)
	app.WaitFor("id:key-open", wait)
	if app.Enabled("id:key-form-submit") {
		t.Fatal("an empty form can be sent")
	}
	choose(app, "key-provider", "/^OpenAI$/")
	app.Type("id:key-value", " "+aKey+" ")
	app.Clear("id:key-alias")
	app.Type("id:key-alias", "night shift")
	app.WaitFor("role:alert Use letters, digits, _ and hyphens.", wait)
	if app.Enabled("id:key-form-submit") {
		t.Fatal("an alias with a space can be sent")
	}
	app.Clear("id:key-alias")
	app.Type("id:key-alias", "night")
	app.Press("id:key-form-submit")
	app.WaitForGone("id:key-form", wait)
	app.WaitFor("id:key-openai-night", wait)
	if got := secrets(t, s); !slices.Equal(got, []string{"support-bot_openai_night"}) {
		t.Errorf("the secrets are %q", got)
	}

	// The same alias again is refused in words that help, and the key typed does not outlive the dialog.
	app.Press("id:add-key")
	app.WaitFor("id:key-form", wait)
	if v := app.Find("id:key-value").Text; v != "" {
		t.Error("the key typed before is still there")
	}
	choose(app, "key-provider", "/^OpenAI$/")
	app.Clear("id:key-alias")
	app.Type("id:key-alias", "night")
	app.Type("id:key-value", aKey)
	app.Press("id:key-form-submit")
	app.WaitFor("id:key-form-error", wait)
	if got := app.Find("id:key-form-error").Text; !strings.Contains(got, "a secret called support-bot_openai_night") {
		t.Errorf("the refusal reads %q", got)
	}
	app.Press("id:key-form-cancel")
	app.WaitForGone("id:key-form", wait)

	before := app.Find("id:key-openai-night >> text:/night · /").Text
	act(app, "openai-night", "replace-key")
	app.WaitFor("id:key-form", wait)
	if app.Exists("id:key-alias") || app.Exists("id:key-provider") {
		t.Error("replacing a key asks what it is for")
	}
	app.Type("id:key-value", "sk-another")
	app.Press("id:key-form-submit")
	app.WaitForGone("id:key-form", wait)
	app.WaitUntil(wait, func() bool {
		return app.Exists("id:key-openai-night >> text:/night · /") && app.Find("id:key-openai-night >> text:/night · /").Text != before
	})
	act(app, "openai-night", "delete-key")
	app.WaitFor("id:confirm-action", wait)
	app.Press("id:confirm-action")
	app.WaitFor("id:no-keys", wait)
	if got := secrets(t, s); len(got) != 0 {
		t.Errorf("the secrets are %q", got)
	}
	for _, r := range s.Requests() {
		if strings.Contains(r, aKey) {
			t.Errorf("the key is in the address %s", r)
		}
	}
}

// TestKeyMenuStays loads the keys again under an open menu, as after a save: the menu stays, and works.
func TestKeyMenuStays(t *testing.T) {
	s := late.New(cftest.Demo())
	app := openKeys(t, s, 900, "production")
	app.WaitFor("id:key-openai-batch", wait)
	app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
	keys := s.Hold(http.MethodGet, "/provider_configs")
	app.Press("id:refresh")
	keys.Given()
	app.Press("id:key-menu-openai-batch")
	app.WaitFor("id:replace-key", wait)
	keys.Arrive()
	app.WaitUntil(wait, func() bool { return !app.Exists("id:refresh") || app.Enabled("id:refresh") })
	if !app.Exists("id:replace-key") {
		t.Fatal("the menu closed as the keys came")
	}
	app.Press("id:replace-key")
	app.WaitFor("id:key-form", wait)
}

// TestKeysRefused says what a key needs where the store or the gateway does not take it.
func TestKeysRefused(t *testing.T) {
	for name, c := range map[string]struct{ pattern, says string }{
		"store":   {"POST /accounts/{account}/secrets_store/stores/{store}/secrets", "Secrets Store: Edit"},
		"gateway": {"POST " + configs, "AI Gateway: Edit"},
	} {
		t.Run(name, func(t *testing.T) {
			s := cftest.Demo()
			app := openKeys(t, s, 900, "production")
			s.Handle(c.pattern, func(*cftest.Request) cftest.Response {
				return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
			})
			app.Press("id:add-key")
			app.WaitFor("id:key-form", wait)
			if app.Exists("id:key-open") {
				t.Error("a gateway that requires a token is called open")
			}
			choose(app, "key-provider", "Groq")
			app.Type("id:key-value", aKey)
			app.Press("id:key-form-submit")
			app.WaitFor("id:key-form-error", wait)
			if got := app.Find("id:key-form-error").Text; !strings.Contains(got, c.says) {
				t.Errorf("the refusal reads %q", got)
			}
			if got := secrets(t, s); len(got) != 0 {
				t.Errorf("the secrets are %q", got)
			}
		})
	}
	s := cftest.Demo()
	s.Handle("GET "+configs, func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusInternalServerError, 0, "Internal error")
	})
	app := open(t, s, 900, "production")
	app.Press("id:tab-keys")
	app.WaitFor("text:/Internal error/", wait)
}

// TestOddKeys shows keys whatever they leave out, and replaces none that is more than a key.
func TestOddKeys(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET "+configs, func(r *cftest.Request) cftest.Response {
		return cftest.Page(r, []map[string]any{
			{"id": "1", "provider_slug": "aws-bedrock", "alias": "default", "aws_role": map[string]any{"role_arn": "arn:aws:iam::111122223333:role/ai-gateway-bedrock"}, "secret_preview": "", "last_used_at": nil},
			{"id": "2", "provider_slug": "custom-lab", "alias": "default", "aws_role": nil, "secret_preview": nil, "modified_at": nil},
			{"id": "3"},
		})
	})
	app := openKeys(t, s, 900, "production")
	app.WaitFor("text:/role.ai-gateway-bedrock/", wait)
	app.Press("id:key-menu-aws-bedrock-default")
	app.WaitFor("id:delete-key", wait)
	if app.Exists("id:replace-key") {
		t.Error("a role can be replaced by a key")
	}
	app.Key("escape")
	app.WaitForGone("id:delete-key", wait)
	app.Press("id:key-menu-custom-lab-default")
	app.WaitFor("id:replace-key", wait)
}

func TestKeysPhone(t *testing.T) {
	app := openKeys(t, cftest.Demo(), 360, "production")
	within(t, app, 360, "tab-keys", "tab-endpoints", "key-menu-openai-default", "key-menu-anthropic-default")
	if f := app.Find("id:key-openai-default").WindowFrame(); f.Origin.X < 0 || f.Origin.X+f.Size.Width > 360 {
		t.Errorf("a key spans %v", f)
	}
	if v := app.Find("id:add-key"); v.WindowFrame().Origin.X+v.WindowFrame().Size.Width > 360 {
		t.Errorf("the button spans %v", v.WindowFrame())
	}
	app.Press("id:add-key")
	app.WaitFor("id:key-form", wait)
	within(t, app, 360, "key-provider", "key-alias", "key-value")
}

// TestLookKeys saves how the provider keys look; only a run on a platform draws.
func TestLookKeys(t *testing.T) {
	for name, width := range map[string]core.Points{"": 1000, "-phone": 390} {
		app := openKeys(t, cftest.Demo(), width, "production")
		app.Advance(time.Second)
		app.Screenshot("keys" + name)
		app.Press("id:add-key")
		app.WaitFor("id:key-form", wait)
		choose(app, "key-provider", "Mistral AI")
		app.Type("id:key-value", aKey)
		app.Advance(time.Second)
		app.Screenshot("key-add" + name)
		app.Press("id:key-form-cancel")
		app.WaitForGone("id:key-form", wait)
		act(app, "openai-batch", "replace-key")
		app.WaitFor("id:key-form", wait)
		app.Advance(time.Second)
		app.Screenshot("key-replace" + name)
	}
}
