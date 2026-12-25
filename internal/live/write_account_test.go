package live

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo-cloudflare/services/access"
	"github.com/nsgo-dev/nsgo-cloudflare/services/durableobjects"
	"github.com/nsgo-dev/nsgo-cloudflare/services/hyperdrive"
	"github.com/nsgo-dev/nsgo-cloudflare/services/tokens"
	"github.com/nsgo-dev/nsgo-cloudflare/services/vectorize"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workers"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workflows"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// writeAccess guards a host that has no DNS record, with a policy that lets nobody in.
func writeAccess(b *bench, ctx context.Context) {
	c, host := access.NewClient(b.s), b.host(ctx)
	// twice removes something, and once more, which is no error either.
	twice := func(remove func(ctx context.Context, account, id string) error, id string) func(ctx context.Context) error {
		return func(ctx context.Context) error {
			if err := remove(ctx, b.account, id); err != nil {
				return err
			}
			return remove(ctx, b.account, id)
		}
	}
	nobody := access.Rules{Include: []access.Rule{access.NewRule(access.Email, "nobody@example.com")}}
	group, err := c.CreateGroup(ctx, b.account, access.Group{Name: b.name, Rules: nobody})
	if access.NotEnabled(err) {
		b.Skip("the account has no Zero Trust")
	}
	b.begin("create group", err)
	b.later("group", twice(c.DeleteGroup, group.ID))
	policy, err := c.CreatePolicy(ctx, b.account, access.Policy{Name: b.name, Action: access.Block, Rules: access.Rules{Include: []access.Rule{access.NewRule(access.InGroup, group.ID)}}})
	b.do("create policy", err)
	b.later("policy", twice(c.DeletePolicy, policy.ID))
	app, err := c.CreateApp(ctx, b.account, access.App{Name: b.name, Type: access.SelfHosted, Session: "24h", Policies: []access.Policy{policy}, Destinations: []access.Destination{{Type: access.Public, Address: host}}})
	b.do("create application", err)
	b.later("application", twice(c.DeleteApp, app.ID))
	read := func() access.App {
		b.Helper()
		got, err := c.App(ctx, b.account, app.ID)
		b.do("application", err)
		return got
	}
	hasPolicy := func(a access.App) bool { return len(a.Policies) == 1 && a.Policies[0].ID == policy.ID }
	made := read()
	b.is("create application", made.Domain == host && len(made.Destinations) == 1 && made.Destinations[0].Address == host && made.Session == "24h" && !made.Launcher && made.Audience != "" && hasPolicy(made))

	// The request leaves the policies out, which has to keep them.
	_, err = c.UpdateApp(ctx, b.account, app.ID, func(a *access.App) error { a.Name = b.name + "-b"; return nil })
	b.do("rename", err)
	got := read()
	b.is("rename", got.Name == b.name+"-b" && got.Audience == made.Audience && got.Session == "24h" && !got.Launcher && got.Domain == host)
	if !hasPolicy(got) {
		b.Error("renaming the application took its policy away")
	}
	_, err = c.UpdateApp(ctx, b.account, app.ID, func(a *access.App) error {
		a.Destinations = append(a.Destinations, access.Destination{Type: access.Public, Address: host + "/admin"})
		return nil
	})
	b.do("add destination", err)
	got = read()
	b.is("add destination", len(got.Destinations) == 2 && got.Domain == host && hasPolicy(got))
	b.tell("delete a policy in use", c.DeletePolicy(ctx, b.account, policy.ID))
	b.tell("delete a group in use", c.DeleteGroup(ctx, b.account, group.ID))

	_, err = c.UpdatePolicy(ctx, b.account, policy.ID, func(p *access.Policy) error {
		p.Exclude = append(p.Exclude, access.NewRule(access.EmailDomain, "example.net"))
		return nil
	})
	b.do("edit policy", err)
	p, err := c.Policy(ctx, b.account, policy.ID)
	b.do("policy", err)
	b.is("edit policy", len(p.Exclude) == 1 && len(p.Include) == 1 && p.Include[0].Value == group.ID && p.Action == access.Block && p.Name == b.name)
	_, err = c.UpdateGroup(ctx, b.account, group.ID, func(g *access.Group) error {
		g.Require = append(g.Require, access.NewRule(access.Country, "DE"))
		return nil
	})
	b.do("edit group", err)
	g, err := c.Group(ctx, b.account, group.ID)
	b.do("group", err)
	b.is("edit group", len(g.Require) == 1 && len(g.Include) == 1 && g.Name == b.name)

	token, err := c.CreateToken(ctx, b.account, b.name, "8760h")
	b.do("create service token", err)
	b.later("service token", twice(c.DeleteToken, token.ID))
	b.is("create service token", token.ClientID != "" && token.ClientSecret != "" && !token.Expires.IsZero())
	for _, on := range []bool{false, true} {
		t, err := c.EnableToken(ctx, b.account, token.ID, on)
		b.do(fmt.Sprintf("enable token: %v", on), err)
		b.is("enable token", t.Disabled == !on && t.Name == b.name && t.Expires.Equal(token.Expires))
	}
	_, err = c.RefreshToken(ctx, b.account, token.ID)
	b.do("refresh token", err)
	rotated, err := c.RotateToken(ctx, b.account, token.ID, time.Hour)
	b.do("rotate token", err)
	b.is("rotate token", rotated.ClientID == token.ClientID && rotated.ClientSecret != "" && rotated.ClientSecret != token.ClientSecret)
	forever, err := c.CreateToken(ctx, b.account, b.name+"-forever", access.Forever)
	b.do("token for ever", err)
	b.later("token for ever", twice(c.DeleteToken, forever.ID))
	b.Logf("%-22s has an expiry: %v", "", !forever.Expires.IsZero())

	uses, err := c.CreatePolicy(ctx, b.account, access.Policy{Name: b.name + "-token", Action: access.ServiceAuth, Rules: access.Rules{Include: []access.Rule{access.NewRule(access.WithToken, token.ID)}}})
	b.do("policy with token", err)
	b.later("policy with token", twice(c.DeletePolicy, uses.ID))
	err = c.DeleteToken(ctx, b.account, token.ID)
	b.tell("delete a token in use", err)
	if err != nil && !access.InUse(err) {
		b.Error("InUse does not know this refusal")
	}
}

// writeTokens makes a token of the account that reads one account's zones, from addresses nobody has.
func writeTokens(b *bench, ctx context.Context) {
	c, owner := tokens.NewClient(b.s), tokens.Owner{AccountID: b.account}
	own, err := c.Own(ctx, b.account)
	b.do("own token", err)
	if own == "" {
		b.Fatal("which token signs these requests is not known")
	}
	groups, err := c.Groups(ctx, owner)
	b.begin("permissions", err)
	pick := func(name string) tokens.Group {
		i := slices.IndexFunc(groups, func(g tokens.Group) bool { return g.Name == name })
		if i < 0 {
			b.Fatalf("no permission is called %s", name)
		}
		return groups[i]
	}
	policies := []tokens.Policy{
		tokens.Grant{Scope: tokens.ScopeZone, Groups: []tokens.Group{pick("Zone Read"), pick("DNS Read")}, Reach: tokens.Within, IDs: []string{b.account}}.Policy(),
		tokens.Grant{Scope: tokens.ScopeAccount, Groups: []tokens.Group{pick("Account Settings Read")}, Reach: tokens.Chosen, IDs: []string{b.account}}.Policy(),
	}
	hour := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	allow, deny := []string{"192.0.2.0/24"}, []string{"192.0.2.77/32"}
	made, value, err := c.Create(ctx, owner, tokens.Token{Name: b.name, Policies: policies, Allow: allow, Deny: deny, Expires: hour})
	b.begin("create token", err)
	if made.ID == own {
		b.Fatal("the new token has the ID of the one that signs these requests")
	}
	b.later("token", func(ctx context.Context) error {
		if err := c.Delete(ctx, owner, made.ID); err != nil {
			return err
		}
		if err := c.Delete(ctx, owner, made.ID); err != nil {
			return err
		}
		if _, err := c.Get(ctx, owner, made.ID); session.KindOf(err) != session.KindNotFound {
			b.Errorf("a deleted token answers %v", session.KindOf(err))
		}
		return nil
	})
	read := func() tokens.Token {
		b.Helper()
		t, err := c.Get(ctx, owner, made.ID)
		b.do("token", err)
		return t
	}
	same := func(x, y tokens.Token) bool {
		// Cloudflare gives policies in another order from answer to answer.
		written := func(policies []tokens.Policy) []string {
			var list []string
			for _, p := range policies {
				data, _ := json.Marshal(p)
				list = append(list, string(data))
			}
			slices.Sort(list)
			return list
		}
		return slices.Equal(written(x.Policies), written(y.Policies))
	}
	first := read()
	b.is("create token", value != "" && first.State(time.Now()) == tokens.Active && len(first.Policies) == 2 && first.Expires.Equal(hour))
	if !slices.Equal(first.Allow, allow) || !slices.Equal(first.Deny, deny) {
		b.Error("the new token has other IP limits than it was asked for")
	}
	change := func(what string, f func(*tokens.Token)) (tokens.Token, error) {
		b.Helper()
		if made.ID == own {
			b.Fatal("not this one")
		}
		_, err := c.Update(ctx, owner, made.ID, func(t *tokens.Token) error { f(t); return nil })
		if err != nil {
			return tokens.Token{}, err
		}
		b.Logf("%-22s ok", what)
		return read(), nil
	}
	got, err := change("rename", func(t *tokens.Token) { t.Name = b.name + "-b" })
	b.do("rename", err)
	b.is("rename", got.Name == b.name+"-b" && same(first, got) && slices.Equal(got.Allow, allow) && slices.Equal(got.Deny, deny) && got.Expires.Equal(hour))
	got, err = change("disable", func(t *tokens.Token) { t.Status = tokens.Disabled })
	b.do("disable", err)
	b.is("disable", got.Status == tokens.Disabled && same(first, got) && slices.Equal(got.Allow, allow))
	got, err = change("enable", func(t *tokens.Token) { t.Status = tokens.Active })
	b.do("enable", err)
	b.is("enable", got.Status == tokens.Active)
	got, err = change("clear limits", func(t *tokens.Token) { t.Allow, t.Deny, t.Expires = nil, nil, time.Time{} })
	b.do("clear limits", err)
	b.is("clear limits", len(got.Allow) == 0 && len(got.Deny) == 0 && got.Expires.IsZero())
	got, err = change("limits again", func(t *tokens.Token) { t.Allow, t.Expires = allow, hour })
	b.do("limits again", err)
	b.is("limits again", slices.Equal(got.Allow, allow) && got.Expires.Equal(hour))
	got, err = change("a range with host bits", func(t *tokens.Token) { t.Allow = []string{"192.0.2.5/24"} })
	b.tell("a range with host bits", err)
	if err == nil {
		b.Logf("%-22s kept as %v", "", got.Allow)
	}
	next, err := c.Roll(ctx, owner, made.ID)
	b.do("roll", err)
	b.is("roll", next != "" && next != value && same(first, read()))
	if b.demo() {
		return
	}
	_, err = change("expire soon", func(t *tokens.Token) { t.Expires = time.Now().Add(20 * time.Second).UTC().Truncate(time.Second) })
	b.tell("expire soon", err)
	if err != nil {
		return
	}
	time.Sleep(30 * time.Second)
	list, err := c.List(ctx, owner)
	b.do("tokens", err)
	i := slices.IndexFunc(list, func(t tokens.Token) bool { return t.ID == made.ID })
	b.is("an expired token", i >= 0 && list[i].State(time.Now()) == tokens.Expired)
	expired, err := c.Get(ctx, owner, made.ID)
	b.do("read an expired one", err)
	b.is("read an expired one", expired.State(time.Now()) == tokens.Expired)
	_, err = change("rename an expired one", func(t *tokens.Token) { t.Name = b.name + "-c" })
	b.tell("rename an expired one", err)
	_, err = change("a later expiry", func(t *tokens.Token) { t.Expires = hour })
	b.tell("a later expiry", err)
	_, err = c.Roll(ctx, owner, made.ID)
	b.tell("roll an expired one", err)
	b.tell("delete an expired one", b.s.JSON(ctx, http.MethodDelete, "accounts/"+b.account+"/tokens/"+made.ID, nil, nil, nil))
	list, err = c.List(ctx, owner)
	b.do("tokens", err)
	b.is("the expired one is gone", !slices.ContainsFunc(list, func(t tokens.Token) bool { return t.ID == made.ID }))
}

// writeHyperdrive sees how a configuration is refused, as Cloudflare makes none whose database it cannot reach. In cftest it makes one.
func writeHyperdrive(b *bench, ctx context.Context) {
	c := hyperdrive.NewClient(b.s)
	before, err := c.List(ctx, b.account)
	b.begin("configurations", err)
	const password = "made-up-password"
	made, err := c.Create(ctx, b.account, hyperdrive.Config{Name: b.name, Kind: hyperdrive.Postgres, Origin: hyperdrive.Origin{Host: "192.0.2.1", Port: 5432}, Database: "app", User: "app"}, hyperdrive.Secrets{Password: password})
	if k := session.KindOf(err); err != nil && (k == session.KindForbidden || k == session.KindSignedOut) {
		b.begin("create configuration", err)
	}
	b.tell("create configuration", err)
	if err != nil {
		if strings.Contains(err.Error(), password) || strings.Contains(session.Message(err), password) {
			b.Error("the refusal holds the password")
		}
		after, err := c.List(ctx, b.account)
		b.do("configurations", err)
		b.is("configurations", len(after) == len(before))
		_, err = c.Get(ctx, b.account, strings.Repeat("0", 32))
		b.tell("no configuration", err)
		b.is("no configuration", session.KindOf(err) == session.KindNotFound)
		return
	}
	b.later("configuration", func(ctx context.Context) error {
		if err := c.Delete(ctx, b.account, made.ID); err != nil {
			return err
		}
		return c.Delete(ctx, b.account, made.ID)
	})
	_, err = c.Update(ctx, b.account, made.ID, hyperdrive.Secrets{}, func(h *hyperdrive.Config) error {
		h.Name, h.Caching = b.name+"-b", hyperdrive.Caching{MaxAge: 5 * time.Minute, Stale: 30 * time.Second}
		return nil
	})
	b.do("update", err)
	got, err := c.Get(ctx, b.account, made.ID)
	b.do("configuration", err)
	b.is("update", got.Name == b.name+"-b" && got.Caching.MaxAge == 5*time.Minute && got.Origin == made.Origin && got.User == "app")
	_, err = c.Restart(ctx, b.account, made.ID)
	b.do("restart", err)
}

func writeVectorize(b *bench, ctx context.Context) {
	c := vectorize.NewClient(b.s)
	want := vectorize.Index{Name: b.name, Description: "flaredeck", Dimensions: 32, Metric: vectorize.Cosine}
	made, err := c.Create(ctx, b.account, want)
	b.begin("create index", err)
	b.later("index", func(ctx context.Context) error {
		if err := c.Delete(ctx, b.account, b.name); err != nil {
			return err
		}
		return c.Delete(ctx, b.account, b.name)
	})
	b.is("create index", made.Name == b.name && made.Dimensions == 32 && made.Metric == vectorize.Cosine)
	list, err := c.Indexes(ctx, b.account)
	b.do("indexes", err)
	b.is("indexes", slices.ContainsFunc(list, func(i vectorize.Index) bool {
		return i.Name == b.name && i.Dimensions == 32 && i.Metric == vectorize.Cosine
	}))
	_, err = c.Create(ctx, b.account, want)
	b.tell("the same index again", err)
	// taken waits until the index has taken a write in.
	taken := func(what, mutation string, err error) {
		b.Helper()
		b.do(what, err)
		b.within(4*time.Minute, what+", taken in", func() bool {
			info, err := c.Info(ctx, b.account, b.name)
			return err == nil && info.Mutation == mutation
		})
	}
	m, err := c.AddMetadataIndex(ctx, b.account, b.name, vectorize.MetadataIndex{Property: "group", Type: vectorize.String})
	taken("metadata index", m, err)
	b.soon("metadata indexes", func() bool {
		properties, err := c.MetadataIndexes(ctx, b.account, b.name)
		return err == nil && slices.Equal(properties, []vectorize.MetadataIndex{{Property: "group", Type: vectorize.String}})
	})

	vector := func(i int, metadata string) vectorize.Vector {
		v := vectorize.Vector{ID: fmt.Sprintf("t-%d", i), Namespace: string(rune('a' + i%2)), Metadata: json.RawMessage(metadata)}
		for d := range 32 {
			v.Values = append(v.Values, float32(math.Sin(float64((i+1)*(d+1)))))
		}
		return v
	}
	var all []vectorize.Vector
	var ids []string
	for i := range 25 {
		all = append(all, vector(i, fmt.Sprintf(`{"group":"x","n":%d,"url":"https://example.com/?a=1&b=2"}`, i)))
		ids = append(ids, all[i].ID)
	}
	write := func(what string, send func(context.Context, string, string, *bytes.Reader) (vectorize.Written, error), vectors ...vectorize.Vector) {
		b.Helper()
		body, err := vectorize.Encode(vectors...)
		b.do("encode", err)
		w, err := send(ctx, b.account, b.name, bytes.NewReader(body))
		b.is(what, err != nil || w.Vectors == len(vectors))
		taken(what, w.Mutation, err)
	}
	insert := func(ctx context.Context, account, index string, r *bytes.Reader) (vectorize.Written, error) {
		return c.Insert(ctx, account, index, r, nil)
	}
	upsert := func(ctx context.Context, account, index string, r *bytes.Reader) (vectorize.Written, error) {
		return c.Upsert(ctx, account, index, r, nil)
	}
	write("insert", insert, all...)
	info, err := c.Info(ctx, b.account, b.name)
	b.do("info", err)
	b.is("info", info.Vectors == 25)
	// What was taken in shows a little later where vectors are read.
	b.soon("list", func() bool {
		page, err := c.List(ctx, b.account, b.name, "")
		return err == nil && len(page.IDs) == 25 && page.Cursor == "" && page.Total == 25
	})
	var stored []vectorize.Vector
	b.soon("vectors", func() bool {
		stored, err = c.Vectors(ctx, b.account, b.name, append(slices.Clone(ids), "missing")...)
		return err == nil && len(stored) == 25
	})
	b.is("vectors", slices.ContainsFunc(stored, func(v vectorize.Vector) bool {
		var metadata struct{ URL string }
		return v.ID == "t-3" && json.Unmarshal(v.Metadata, &metadata) == nil && metadata.URL == "https://example.com/?a=1&b=2" && v.Namespace == "b" && len(v.Values) == 32 && math.Abs(float64(v.Values[0]-all[3].Values[0])) < 1e-4
	}))
	var raw any
	b.tell("21 IDs at once", b.s.JSON(ctx, http.MethodPost, "accounts/"+b.account+"/vectorize/v2/indexes/"+b.name+"/get_by_ids", nil, map[string]any{"ids": ids[:21]}, &raw))

	query := func(what string, q vectorize.Query) []vectorize.Match {
		b.Helper()
		found, err := c.Query(ctx, b.account, b.name, q)
		b.tell(what, err)
		b.Logf("%-22s %d matches", "", len(found))
		return found
	}
	found := query("query by ID", vectorize.Query{ID: "t-0", TopK: 3, Metadata: vectorize.MetadataAll})
	b.is("query by ID", len(found) == 3 && found[0].ID == "t-0" && found[0].Score > 0.99 && bytes.Contains(found[0].Metadata, []byte(`"n"`)))
	found = query("query in a namespace", vectorize.Query{Vector: all[0].Values, TopK: 5, Namespace: "b"})
	b.is("query in a namespace", len(found) == 5 && !slices.ContainsFunc(found, func(m vectorize.Match) bool { return m.Namespace != "" && m.Namespace != "b" }))
	found = query("filter", vectorize.Query{Vector: all[0].Values, TopK: 5, Filter: json.RawMessage(`{"group":"x"}`)})
	b.is("filter", len(found) == 5)
	query("filter without index", vectorize.Query{Vector: all[0].Values, TopK: 5, Filter: json.RawMessage(`{"n":1}`)})
	query("query by no ID", vectorize.Query{ID: "missing", TopK: 3})
	query("51 with their values", vectorize.Query{Vector: all[0].Values, TopK: 51, Values: true})

	other := vector(0, `{"group":"y"}`)
	group := func() string {
		b.Helper()
		v, err := c.Vectors(ctx, b.account, b.name, "t-0")
		b.do("vector", err)
		if len(v) != 1 {
			b.Fatal("the vector is gone")
		}
		return string(v[0].Metadata)
	}
	write("insert again", insert, other)
	b.is("insert again", strings.Contains(group(), "url"))
	write("upsert", upsert, other)
	b.soon("upsert", func() bool { now := group(); return strings.Contains(now, `"y"`) && !strings.Contains(now, "url") })
	m, err = c.DeleteVectors(ctx, b.account, b.name, "t-0", "t-1")
	taken("delete vectors", m, err)
	info, err = c.Info(ctx, b.account, b.name)
	b.do("info", err)
	b.is("delete vectors", info.Vectors == 23)
	m, err = c.DeleteMetadataIndex(ctx, b.account, b.name, "group")
	taken("delete metadata index", m, err)

	for what, i := range map[string]vectorize.Index{
		"8 dimensions":  {Name: b.name + "-8", Dimensions: 8, Metric: vectorize.Cosine},
		"an underscore": {Name: b.name + "_u", Dimensions: 32, Metric: vectorize.Cosine},
	} {
		_, err := c.Create(ctx, b.account, i)
		b.tell(what, err)
		if err == nil {
			b.later(what, func(ctx context.Context) error { return c.Delete(ctx, b.account, i.Name) })
		}
	}
}

// upload puts up a Worker that nobody can call: it has no route, and workers.dev is off unless the account turns it on for new ones, which this turns off again.
func (b *bench) upload(ctx context.Context, name, source string, metadata map[string]any) {
	b.Helper()
	metadata["main_module"], metadata["compatibility_date"] = "worker.js", "2026-01-01"
	described, err := json.Marshal(metadata)
	b.do("metadata", err)
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	b.do("metadata", form.WriteField("metadata", string(described)))
	part, err := form.CreatePart(textproto.MIMEHeader{"Content-Disposition": {multipart.FileContentDisposition("worker.js", "worker.js")}, "Content-Type": {"application/javascript+module"}})
	b.do("module", err)
	_, err = part.Write([]byte(source))
	b.do("module", err)
	b.do("module", form.Close())
	resp, err := b.s.Do(ctx, http.MethodPut, "accounts/"+b.account+"/workers/scripts/"+name, nil, form.FormDataContentType(), &body)
	b.begin("upload Worker", err)
	resp.Body.Close()
	c := workers.NewClient(b.s)
	b.later("Worker", func(ctx context.Context) error { return c.Delete(ctx, b.account, name, true) })
	off := false
	_, err = c.SetWorkersDev(ctx, b.account, name, &off, &off)
	b.do("workers.dev off", err)
}

func writeDurableObjects(b *bench, ctx context.Context) {
	if b.demo() {
		b.Skip("cftest runs no Worker")
	}
	c, script := durableobjects.NewClient(b.s), b.name+"-do"
	b.upload(ctx, script, `import { DurableObject } from "cloudflare:workers";
export class Box extends DurableObject {}
export default { fetch() { return new Response("ok") } };`, map[string]any{"migrations": map[string]any{"new_tag": "v1", "new_sqlite_classes": []string{"Box"}}})
	var ns durableobjects.Namespace
	b.soon("namespace", func() bool {
		list, err := c.Namespaces(ctx, b.account)
		i := slices.IndexFunc(list, func(n durableobjects.Namespace) bool { return n.Script == script })
		if err != nil || i < 0 {
			return false
		}
		ns = list[i]
		return true
	})
	b.is("namespace", ns.Class == "Box" && ns.SQLite)
	page, err := c.Objects(ctx, b.account, ns.ID, "", durableobjects.MinPage)
	b.do("objects", err)
	b.is("objects", len(page.Objects) == 0 && page.Cursor == "")
	object := durableobjects.Target{Name: b.name}
	query := func(on durableobjects.Target, statements ...string) ([]durableobjects.Result, error) {
		var s []durableobjects.Statement
		for _, sql := range statements {
			s = append(s, durableobjects.Statement{SQL: sql})
		}
		return c.Query(ctx, b.account, ns.ID, on, s...)
	}
	r, err := query(object, `CREATE TABLE t (id INTEGER PRIMARY KEY, v)`, `INSERT INTO t VALUES (1,'x'),(2,NULL),(3,x'DEAD')`)
	b.do("create table", err)
	b.is("create table", len(r) == 2 && r[1].RowsWritten > 0)
	rows := func(what string, on durableobjects.Target) {
		b.Helper()
		r, err := query(on, `SELECT id, v FROM t ORDER BY id`)
		b.do(what, err)
		b.is(what, len(r) == 1 && len(r[0].Rows) == 3 && r[0].Rows[1][1] == nil && durableobjects.Text(r[0].Rows[0][1]) == "x")
		if len(r) == 1 && len(r[0].Rows) == 3 {
			b.Logf("%-22s a blob reads %s", "", durableobjects.Text(r[0].Rows[2][1]))
		}
	}
	rows("select", object)
	r, err = query(object, `SELECT 9007199254740993`)
	b.do("big integer", err)
	if len(r) == 1 && len(r[0].Rows) == 1 {
		b.Logf("%-22s 9007199254740993 reads %s", "", durableobjects.Text(r[0].Rows[0][0]))
	}
	r, err = query(object, `UPDATE t SET v='y' WHERE id=1`, `SELEC 1`)
	var refused *durableobjects.QueryError
	if !errors.As(err, &refused) {
		b.Errorf("a syntax error answers %T with %d results", err, len(r))
	} else {
		b.Logf("%-22s %s", "a syntax error", refused.Message)
	}
	r, err = query(object, `SELECT v FROM t WHERE id=1`)
	b.do("after it", err)
	if len(r) == 1 && len(r[0].Rows) == 1 {
		b.Logf("%-22s an earlier statement stays applied: %v", "", durableobjects.Text(r[0].Rows[0][0]) == "y")
	}
	_, err = query(object, `UPDATE t SET v='x' WHERE id=1`)
	b.do("back", err)
	for _, j := range []string{"us", "eu"} {
		_, err = query(durableobjects.Target{Name: b.name, Jurisdiction: j}, `SELECT 1`)
		b.tell("jurisdiction "+j, err)
	}
	var stored durableobjects.Object
	b.within(5*time.Minute, "object listed", func() bool {
		page, err := c.Objects(ctx, b.account, ns.ID, "", durableobjects.MinPage)
		i := slices.IndexFunc(page.Objects, func(o durableobjects.Object) bool { return o.Stored })
		if err != nil || i < 0 {
			return false
		}
		stored = page.Objects[i]
		return true
	})
	rows("select by ID", durableobjects.Target{ID: stored.ID})
	for try := range 3 {
		var archive bytes.Buffer
		err = c.Export(ctx, b.account, ns.ID, object, time.Time{}, &archive)
		if err != nil {
			b.tell("export", err)
			time.Sleep(time.Duration(try) * 30 * time.Second)
			continue
		}
		whole, err := durableobjects.Complete(bytes.NewReader(archive.Bytes()), int64(archive.Len()))
		b.do("export", err)
		b.is("export", whole && archive.Len() > 0)
		break
	}
	b.tell("export of no object", c.Export(ctx, b.account, ns.ID, durableobjects.Target{Name: b.name + "-nobody"}, time.Time{}, new(bytes.Buffer)))
	b.tell("export of 31 days ago", c.Export(ctx, b.account, ns.ID, object, time.Now().AddDate(0, 0, -31), new(bytes.Buffer)))
}

func writeWorkflows(b *bench, ctx context.Context) {
	if b.demo() {
		b.Skip("cftest runs no Worker")
	}
	c, name := workflows.NewClient(b.s), b.name+"-wf"
	b.upload(ctx, name, `import { WorkflowEntrypoint } from "cloudflare:workers";
export class Flow extends WorkflowEntrypoint {
	async run(event, step) {
		await step.do("hello", async () => "hello");
		await step.do("big", async () => ({ text: "x".repeat(100000) }));
		if (event.payload.fail) await step.do("fails", { retries: { limit: 2, delay: "1 second" } }, async () => { throw new Error("made to fail") });
		await step.do("slow", async () => { await new Promise((done) => setTimeout(done, 15000)); return 1 });
		return await step.waitForEvent("ack", { type: "ack", timeout: "10 minutes" });
	}
}
export default { fetch() { return new Response("ok") } };`, map[string]any{})
	b.do("create workflow", b.s.JSON(ctx, http.MethodPut, "accounts/"+b.account+"/workflows/"+name, nil, map[string]any{"script_name": name, "class_name": "Flow"}, nil))
	b.later("workflow", func(ctx context.Context) error {
		if err := c.Delete(ctx, b.account, name); err != nil {
			return err
		}
		return c.Delete(ctx, b.account, name)
	})
	w, err := c.Get(ctx, b.account, name)
	b.do("workflow", err)
	b.is("workflow", w.Script == name && w.Class == "Flow" && w.Triggered.IsZero())
	versions, err := c.Versions(ctx, b.account, name)
	b.do("versions", err)
	b.is("versions", len(versions) == 1)

	details := func(id string) workflows.Details {
		b.Helper()
		d, err := c.Instance(ctx, b.account, name, id)
		b.do("instance", err)
		return d
	}
	until := func(id string, status workflows.Status) {
		b.Helper()
		var last workflows.Details
		defer func() {
			if last.Status != status {
				b.Logf("%-22s %s, with %+v", "it stays", last.Status, last.Steps)
			}
		}()
		b.within(2*time.Minute, id+" "+string(status), func() bool {
			d, err := c.Instance(ctx, b.account, name, id)
			last = d
			return err == nil && d.Status == status
		})
	}
	// asks waits for the step that waits for an event, during which Cloudflare may call an instance that was resumed running.
	asks := func(id string) {
		b.Helper()
		var last workflows.Details
		b.within(2*time.Minute, id+" asks for ack", func() bool {
			d, err := c.Instance(ctx, b.account, name, id)
			last = d
			return err == nil && slices.ContainsFunc(d.Steps, func(s workflows.Step) bool { return s.Event == "ack" && !s.Done })
		})
		b.Logf("%-22s %s", "", last.Status)
	}
	step := func(d workflows.Details, title string) workflows.Step {
		b.Helper()
		i := slices.IndexFunc(d.Steps, func(s workflows.Step) bool { return strings.HasPrefix(s.Name, title) })
		if i < 0 {
			b.Fatalf("the instance has no step %s", title)
		}
		return d.Steps[i]
	}
	started, err := c.Start(ctx, b.account, name, "one", `{"n":1}`)
	b.do("start", err)
	b.is("start", started.ID == "one")
	_, err = c.Start(ctx, b.account, name, "one", `{}`)
	b.tell("a taken ID", err)
	b.is("a taken ID", workflows.IsTaken(err))
	b.within(time.Minute, "slow begins", func() bool {
		d, err := c.Instance(ctx, b.account, name, "one")
		return err == nil && slices.ContainsFunc(d.Steps, func(s workflows.Step) bool { return strings.HasPrefix(s.Name, "slow") })
	})
	status, err := c.Pause(ctx, b.account, name, "one")
	b.do("pause", err)
	b.Logf("%-22s %s", "", status)
	until("one", workflows.Paused)
	status, err = c.Resume(ctx, b.account, name, "one")
	b.do("resume", err)
	b.Logf("%-22s %s", "", status)
	asks("one")
	d := details("one")
	b.is("params", strings.Contains(d.Params, `"n"`))
	b.Logf("%-22s hello gave %s", "", step(d, "hello").Output)
	big, err := c.StepOutput(ctx, b.account, name, "one", step(d, "big"))
	b.do("step output", err)
	b.is("step output", len(big.Data) > 100000 && !big.Cut)
	b.is("waits", step(d, "ack").Event == "ack")
	b.do("send event", c.SendEvent(ctx, b.account, name, "one", "ack", `{"ok":true}`))
	until("one", workflows.Complete)

	_, err = c.Start(ctx, b.account, name, "two", `{"fail":true}`)
	b.do("start two", err)
	until("two", workflows.Errored)
	b.is("attempts", len(step(details("two"), "fails").Attempts) == 3)
	list, _, err := c.Instances(ctx, b.account, name, workflows.Errored, "")
	b.do("instances", err)
	b.is("instances", len(list) == 1 && list[0].ID == "two")
	list, _, err = c.Instances(ctx, b.account, name, "", "")
	b.do("all instances", err)
	b.is("all instances", len(list) == 2 && list[0].ID == "two")

	hello := step(details("one"), "hello")
	status, err = c.Restart(ctx, b.account, name, "one", &hello)
	b.do("restart", err)
	b.Logf("%-22s %s, and reads %s at once", "", status, details("one").Status)
	asks("one")
	b.tell("an event of a number", c.SendEvent(ctx, b.account, name, "one", "other", `5`))
	_, err = c.Terminate(ctx, b.account, name, "one", false)
	b.do("terminate", err)
	until("one", workflows.Terminated)
	_, err = c.Terminate(ctx, b.account, name, "one", false)
	b.tell("terminate again", err)
}
