package live

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/aigateway"
	"github.com/nsgo-dev/nsgo-cloudflare/services/d1"
	"github.com/nsgo-dev/nsgo-cloudflare/services/firewall"
	"github.com/nsgo-dev/nsgo-cloudflare/services/kv"
	"github.com/nsgo-dev/nsgo-cloudflare/services/lists"
	"github.com/nsgo-dev/nsgo-cloudflare/services/queues"
	"github.com/nsgo-dev/nsgo-cloudflare/services/r2"
	"github.com/nsgo-dev/nsgo-cloudflare/services/tunnels"
	"github.com/nsgo-dev/nsgo-cloudflare/services/turnstile"
	"github.com/nsgo-dev/nsgo-cloudflare/services/webanalytics"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workers"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// prefix starts the name of everything the write check makes, which is also all it may change.
const prefix = "flaredeck-test-"

// errWrite is a request that fence kept from being sent.
var errWrite = errors.New("live: refused to send a request that may change something of the user's")

// fence sends reads, and writes of one account and one zone that make something named with prefix or change what this run made.
type fence struct {
	next          http.RoundTripper
	account, zone string

	mu   sync.Mutex
	made map[string]bool
}

func (f *fence) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		return f.learn(r)
	}
	segments := strings.Split(r.URL.Path, "/")
	at := slices.IndexFunc(segments, func(s string) bool { return s == "accounts" || s == "zones" })
	if at < 0 || at+2 >= len(segments) || segments[at+1] == "" || segments[at+1] != map[string]string{"accounts": f.account, "zones": f.zone}[segments[at]] {
		return nil, errWrite
	}
	f.mu.Lock()
	ours := slices.ContainsFunc(segments[at+2:], func(s string) bool { return strings.HasPrefix(s, prefix) || f.made[s] })
	f.mu.Unlock()
	// Files for a Worker name nothing, and serve nobody until an upload to a script, which does name one, takes them.
	ours = ours || r.Method == http.MethodPost && slices.Equal(segments[at+2:], []string{"workers", "assets", "upload"})
	if !ours {
		if r.Method != http.MethodPost || r.Body == nil {
			return nil, errWrite
		}
		body, err := io.ReadAll(r.Body)
		r.Body.Close()
		if err != nil {
			return nil, err
		}
		if !bytes.Contains(body, []byte(prefix)) {
			return nil, errWrite
		}
		r = r.Clone(r.Context())
		r.Body = io.NopCloser(bytes.NewReader(body))
	}
	return f.learn(r)
}

// learn sends r and remembers the IDs its answer gives to what is this check's. Some of them come from a read: uploading a Worker makes a Durable Object namespace that only the list names.
func (f *fence) learn(r *http.Request) (*http.Response, error) {
	resp, err := f.next.RoundTrip(r)
	if err != nil || resp.StatusCode >= http.StatusMultipleChoices || !strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json") {
		return resp, err
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		return nil, err
	}
	resp.Body = io.NopCloser(bytes.NewReader(body))
	var answer struct{ Result any }
	if json.Unmarshal(body, &answer) != nil {
		return resp, nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.note(answer.Result)
	// These two answer without a name of ours beside the ID. Both refuse to make what is there already, so what they answer is new.
	if made, ok := answer.Result.(map[string]any); ok && r.Method == http.MethodPost && (strings.HasSuffix(r.URL.Path, "/rulesets") || strings.HasSuffix(r.URL.Path, "/pagerules")) {
		if id, ok := made["id"].(string); ok && id != "" {
			f.made[id] = true
		}
	}
	// So does this one, with the ID under another name.
	if made, ok := answer.Result.(map[string]any); ok && r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/rum/site_info") {
		if id, ok := made["site_tag"].(string); ok && id != "" {
			f.made[id] = true
		}
	}
	return resp, nil
}

// note remembers the IDs of the objects in v that carry a name of this check.
func (f *fence) note(v any) {
	switch v := v.(type) {
	case []any:
		for _, e := range v {
			f.note(e)
		}
	case map[string]any:
		ours := false
		for _, e := range v {
			s, ok := e.(string)
			ours = ours || ok && strings.HasPrefix(s, prefix)
			f.note(e)
		}
		if ours {
			for _, key := range []string{"id", "uuid", "queue_id", "sitekey"} {
				if id, ok := v[key].(string); ok && id != "" {
					f.made[id] = true
				}
			}
		}
	}
}

func TestFence(t *testing.T) {
	f := &fence{account: "a", zone: "z", made: map[string]bool{}, next: roundTrip(func(r *http.Request) (*http.Response, error) {
		// As a ruleset is answered whole after a rule was added: only the rule is ours.
		body := `{"result":{"id":"set","name":"default","rules":[{"id":"theirs","description":"Uptime"},{"id":"mine","description":"flaredeck-test-x"}]}}`
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/rulesets") {
			body = `{"result":{"id":"new","name":"default","rules":[{"id":"mine-too","description":"flaredeck-test-x"}]}}`
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	for _, c := range []struct {
		method, path, body string
		ok                 bool
	}{
		{"DELETE", "/client/v4/zones/z/rulesets/set/rules/mine", "", false},
		{"POST", "/client/v4/zones/z/rulesets/set/rules", `{"description":"flaredeck-test-x"}`, true},
		{"DELETE", "/client/v4/zones/z/rulesets/set/rules/mine", "", true},
		{"DELETE", "/client/v4/zones/z/rulesets/set/rules/theirs", "", false},
		{"DELETE", "/client/v4/zones/z/rulesets/set", "", false},
		{"DELETE", "/client/v4/zones/z/rulesets/new", "", false},
		{"POST", "/client/v4/zones/z/rulesets", `{"rules":[{"description":"flaredeck-test-x"}]}`, true},
		{"DELETE", "/client/v4/zones/z/rulesets/new", "", true},
		{"DELETE", "/client/v4/zones/z/rulesets/set", "", false},
		{"GET", "/client/v4/accounts/b/queues", "", true},
		{"PUT", "/client/v4/zones/z/rulesets/phases/p/entrypoint", `{"rules":[{"description":"flaredeck-test-x"}]}`, false},
		{"POST", "/client/v4/zones/other/rulesets/set/rules", `{"description":"flaredeck-test-x"}`, false},
		{"DELETE", "/client/v4/zones/z", "", false},
		{"DELETE", "/client/v4/accounts/a/workers/scripts/flaredeck-test-x", "", true},
		{"DELETE", "/client/v4/accounts/b/workers/scripts/flaredeck-test-x", "", false},
		{"DELETE", "/client/v4/accounts/a/workers/scripts/shop", "", false},
		{"POST", "/client/v4/accounts/a/queues", `{"queue_name":"shop"}`, false},
		{"POST", "/client/v4/accounts/a/queues", `{"queue_name":"flaredeck-test-x"}`, true},
		{"POST", "/client/v4/user/tokens", `{"name":"flaredeck-test-x"}`, false},
	} {
		r, err := http.NewRequest(c.method, "https://api.example.com"+c.path, strings.NewReader(c.body))
		if err != nil {
			t.Fatal(err)
		}
		if _, err = f.RoundTrip(r); (err == nil) != c.ok {
			t.Errorf("%s %s %s: %v, want it sent: %v", c.method, c.path, c.body, err, c.ok)
		}
	}
}

// bench is what each service's check gets.
type bench struct {
	*testing.T
	s             *session.Session
	account, zone string
	// name is new in every run.
	name string
}

// do runs a step and ends the check when Cloudflare refuses it.
func (b *bench) do(what string, err error) {
	b.Helper()
	if err != nil {
		b.Fatalf("%-22s %s", what, identifier.ReplaceAllString(session.Message(err), "…"))
	}
	b.Logf("%-22s ok", what)
}

// begin is do for what the check starts with: without the permission, or the service, there is nothing to check.
func (b *bench) begin(what string, err error) {
	b.Helper()
	if k := session.KindOf(err); err != nil && (k == session.KindForbidden || k == session.KindSignedOut) {
		b.Skipf("%-22s NOT PERMITTED", what)
	}
	b.do(what, err)
}

// is fails when something read back is not what was written.
func (b *bench) is(what string, ok bool) {
	b.Helper()
	if !ok {
		b.Errorf("%-22s reads back differently", what)
	}
}

// later removes what the check made, whatever happens in between.
func (b *bench) later(what string, remove func(ctx context.Context) error) {
	b.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if err := remove(ctx); err != nil {
			b.Errorf("LEFT BEHIND: %s of %s: %s", what, b.name, identifier.ReplaceAllString(session.Message(err), "…"))
		}
	})
}

// soon asks again for a while: some of Cloudflare's reads trail its writes.
func (b *bench) soon(what string, ok func() bool) {
	b.Helper()
	b.within(30*time.Second, what, ok)
}

func (b *bench) within(d time.Duration, what string, ok func() bool) {
	b.Helper()
	start := time.Now()
	for !ok() {
		if time.Since(start) > d {
			b.Fatalf("%-22s did not show within %v", what, d)
		}
		time.Sleep(time.Second)
	}
	b.Logf("%-22s ok, after %v", what, time.Since(start).Round(time.Second))
}

// tell logs how Cloudflare answers what its documentation leaves open.
func (b *bench) tell(what string, err error) {
	b.Helper()
	if err == nil {
		b.Logf("%-22s ACCEPTED", what)
		return
	}
	e, _ := session.AsAPIError(err)
	if e == nil {
		b.Errorf("%-22s %v", what, err)
		return
	}
	b.Logf("%-22s REFUSED %d %s", what, e.Status, identifier.ReplaceAllString(session.Message(err), "…"))
}

// demo is whether the check runs in cftest's account.
func (b *bench) demo() bool { return b.account == cftest.AccountID }

// TestWrite makes, changes and removes one of each thing, with CLOUDFLARE_LIVE_WRITE_TOKEN in the account CLOUDFLARE_LIVE_ACCOUNT and, for rules, the zone CLOUDFLARE_LIVE_ZONE. Without them it does so in cftest's account.
func TestWrite(t *testing.T) {
	token, account, zone := os.Getenv("CLOUDFLARE_LIVE_WRITE_TOKEN"), os.Getenv("CLOUDFLARE_LIVE_ACCOUNT"), os.Getenv("CLOUDFLARE_LIVE_ZONE")
	next := http.DefaultTransport
	if token == "" {
		token, account, zone, next = cftest.Token, cftest.AccountID, cftest.ZoneID, cftest.Demo().Session().HTTPClient().Transport
	} else if account == "" {
		t.Fatal("name the account to write to in CLOUDFLARE_LIVE_ACCOUNT")
	}
	s := session.New(session.Credentials{Token: token}, session.Config{HTTPClient: &http.Client{Transport: &fence{next: next, account: account, zone: zone, made: map[string]bool{}}}})
	name := prefix + strings.ToLower(rand.Text()[:8])
	for service, write := range map[string]func(*bench, context.Context){
		"rules": writeRules, "pagerules": writePageRules, "email": writeEmail, "access": writeAccess, "tokens": writeTokens, "hyperdrive": writeHyperdrive, "vectorize": writeVectorize, "durableobjects": writeDurableObjects, "workflows": writeWorkflows,
		"kv": writeKV, "d1": writeD1, "r2": writeR2, "queues": writeQueues, "workers": writeWorkers, "tunnels": writeTunnels, "turnstile": writeTurnstile, "lists": writeLists, "webanalytics": writeWebAnalytics, "aigateway": writeGateway, "firewall": writeFirewall,
		"dns": writeDNS, "zone": writeZone, "pages": writePages, "workersai": writeAI, "secretsstore": writeSecrets, "aisearch": writeSearch,
	} {
		t.Run(service, func(t *testing.T) {
			t.Parallel()
			write(&bench{T: t, s: s, account: account, zone: zone, name: name}, t.Context())
		})
	}
}

func writeKV(b *bench, ctx context.Context) {
	c := kv.NewClient(b.s)
	n, err := c.CreateNamespace(ctx, b.account, b.name)
	b.begin("create namespace", err)
	b.later("namespace", func(ctx context.Context) error { return c.DeleteNamespace(ctx, b.account, n.ID) })
	b.do("rename", c.RenameNamespace(ctx, b.account, n.ID, b.name+"-b"))
	// A key that a path has to escape.
	key := "a/b?c=%20 ü"
	entry := kv.Entry{Key: kv.Key{Name: key, Metadata: json.RawMessage(`{"v":1}`)}, Value: []byte("one\x00two")}
	b.do("put", c.Put(ctx, b.account, n.ID, entry))
	b.soon("get", func() bool {
		got, err := c.Get(ctx, b.account, n.ID, key)
		return err == nil && bytes.Equal(got.Value, entry.Value) && bytes.Contains(got.Metadata, []byte(`"v"`))
	})
	b.do("set value", c.SetValue(ctx, b.account, n.ID, key, []byte("three")))
	b.do("delete", c.Delete(ctx, b.account, n.ID, key))
	for _, k := range []string{"x", "y"} {
		b.do("put "+k, c.Put(ctx, b.account, n.ID, kv.Entry{Key: kv.Key{Name: k}, Value: []byte(k)}))
	}
	failed, err := c.DeleteAll(ctx, b.account, n.ID, []string{"x", "y"})
	b.do("delete all", err)
	b.is("delete all", len(failed) == 0)
	// What a request for many values makes of a byte order mark, and of bytes that are no text, is not documented.
	const file = `[{"key":"m/bytes","value":"AP+A","base64":true,"metadata":{"v":1}},{"key":"m/mark","value":"\ufeffx"},{"key":"m/text","value":"x","expiration_ttl":3600}]`
	w, err := c.PutAll(ctx, b.account, n.ID, kv.ReadJSON(strings.NewReader(file)), nil)
	b.do("put all", err)
	b.is("put all", len(w.Keys) == 3)
	b.within(2*time.Minute, "export", func() bool {
		var out bytes.Buffer
		count, err := c.Export(ctx, b.account, n.ID, c.All(ctx, b.account, n.ID, "m/"), &out, nil)
		if err != nil || count < 3 {
			return false
		}
		got := map[string]kv.Entry{}
		for e, err := range kv.ReadJSON(&out) {
			b.do("read export", err)
			got[e.Name] = e
		}
		b.is("bytes", bytes.Equal(got["m/bytes"].Value, []byte{0, 0xff, 0x80}) && got["m/bytes"].Metadata != nil)
		b.is("byte order mark", string(got["m/mark"].Value) == "\ufeffx")
		b.is("expiry", !got["m/text"].Expires.IsZero())
		return true
	})
}

func writeD1(b *bench, ctx context.Context) {
	if b.demo() {
		b.Skip("cftest has no SQLite")
	}
	c := d1.NewClient(b.s)
	db, err := c.Create(ctx, b.account, b.name, d1.Location{})
	b.begin("create database", err)
	b.later("database", func(ctx context.Context) error { return c.Delete(ctx, b.account, db.ID) })
	_, err = c.Script(ctx, b.account, db.ID, `CREATE TABLE "a;b" (id INTEGER PRIMARY KEY, big INTEGER, real REAL, text TEXT, data BLOB); INSERT INTO "a;b" VALUES (1, 9007199254740993, 0.1, 'it''s; ü', x'00ff'), (2, NULL, 2.0, NULL, NULL);`)
	b.do("script", err)
	tables, err := c.Tables(ctx, b.account, db.ID)
	b.do("tables", err)
	i := slices.IndexFunc(tables, func(t d1.Table) bool { return t.Name == "a;b" })
	if i < 0 {
		b.Fatal("the new table is not listed")
	}
	table, err := c.Describe(ctx, b.account, db.ID, tables[i])
	b.do("describe", err)
	b.is("describe", len(table.Columns) == 5 && table.Columns[0].Key == 1)
	rows, err := c.Rows(ctx, b.account, db.ID, table, d1.RowsOptions{Sort: "id"})
	b.do("rows", err)
	if len(rows) != 2 || len(rows[0].Values) != 5 {
		b.Fatalf("%d rows", len(rows))
	}
	v := rows[0].Values
	b.is("big integer", v[1].Text == "9007199254740993")
	b.is("real", v[2].Text == "0.1")
	b.is("text", v[3].Text == "it's; ü")
	b.is("blob", bytes.Equal(v[4].Bytes, []byte{0, 0xff}))
	b.is("null", rows[1].Values[3].IsNull())
	b.do("update row", c.UpdateRow(ctx, b.account, db.ID, table, rows[0], map[string]d1.Value{"text": {Kind: d1.Text, Text: "new"}}))
	row, err := c.Row(ctx, b.account, db.ID, table, rows[0].Key)
	b.do("read row", err)
	b.is("update row", row.Values[3].Text == "new" && row.Values[1].Text == "9007199254740993")
	b.do("delete row", c.DeleteRow(ctx, b.account, db.ID, table, rows[1].Key))
	var dump bytes.Buffer
	b.do("export", c.Export(ctx, b.account, db.ID, &dump, d1.ExportOptions{}))
	b.is("export", strings.Contains(dump.String(), "a;b"))
	_, err = c.Query(ctx, b.account, db.ID, "SELEC 1")
	b.is("syntax error", err != nil)
}

func writeR2(b *bench, ctx context.Context) {
	c := r2.NewClient(b.s)
	bucket, err := c.CreateBucket(ctx, b.account, r2.NewBucket{Ref: r2.Ref{Name: b.name}})
	b.begin("create bucket", err)
	const key = "a b/ü?#%.txt"
	b.later("bucket", func(ctx context.Context) error {
		for _, k := range []string{key, "top.txt"} {
			if err := session.Gone(c.DeleteObject(ctx, b.account, bucket.Ref, k)); err != nil {
				return err
			}
		}
		return c.DeleteBucket(ctx, b.account, bucket.Ref)
	})
	for _, k := range []string{key, "top.txt"} {
		_, err := c.Upload(ctx, b.account, bucket.Ref, r2.Upload{Key: k, Body: strings.NewReader("hello"), Size: 5, ContentType: "text/plain"})
		b.do("upload", err)
	}
	list, err := c.Objects(ctx, b.account, bucket.Ref, r2.Query{Delimiter: r2.Delimiter})
	b.do("list", err)
	b.is("list", len(list.Folders) == 1 && list.Folders[0] == "a b/" && len(list.Objects) == 1 && list.Objects[0].Size == 5)
	d, err := c.Download(ctx, b.account, bucket.Ref, key)
	b.do("download", err)
	got, err := io.ReadAll(d.Body)
	d.Body.Close()
	b.do("read", err)
	b.is("download", string(got) == "hello" && strings.HasPrefix(d.ContentType, "text/plain"))
	b.do("set CORS", c.SetCORS(ctx, b.account, bucket.Ref, `[{"allowed":{"origins":["https://example.com"],"methods":["GET"]},"maxAgeSeconds":60}]`))
	cors, err := c.CORS(ctx, b.account, bucket.Ref)
	b.do("CORS", err)
	b.is("CORS", len(cors.Rules) == 1 && cors.Rules[0].MaxAgeSeconds == 60)
	b.do("clear CORS", c.SetCORS(ctx, b.account, bucket.Ref, `[]`))
	b.do("set lifecycle", c.SetLifecycle(ctx, b.account, bucket.Ref, `[{"id":"old","enabled":true,"conditions":{"prefix":"tmp/"},"deleteObjectsTransition":{"condition":{"type":"Age","maxAge":86400}}}]`))
	life, err := c.Lifecycle(ctx, b.account, bucket.Ref)
	b.do("lifecycle", err)
	b.is("lifecycle", slices.ContainsFunc(life.Rules, func(r r2.LifecycleRule) bool { return r.ID == "old" && r.Enabled }))
	b.do("delete object", c.DeleteObject(ctx, b.account, bucket.Ref, "top.txt"))
}

func writeQueues(b *bench, ctx context.Context) {
	c := queues.NewClient(b.s)
	q, err := c.Create(ctx, b.account, b.name, queues.Settings{})
	b.begin("create queue", err)
	b.later("queue", func(ctx context.Context) error { return c.Delete(ctx, b.account, q.ID) })
	delay := 5 * time.Second
	_, err = c.Update(ctx, b.account, q.ID, queues.Settings{DeliveryDelay: &delay})
	b.do("update", err)
	got, err := c.Get(ctx, b.account, q.ID)
	b.do("get", err)
	b.is("update", got.DeliveryDelay == delay && got.Name == b.name)
	consumer, err := c.SaveConsumer(ctx, b.account, q.ID, queues.Consumer{Type: queues.TypePull, BatchSize: 5, MaxRetries: 2})
	b.do("add consumer", err)
	none := time.Duration(0)
	b.do("send", c.Send(ctx, b.account, q.ID, queues.Message{Body: []byte(`{"n":1}`), ContentType: queues.ContentJSON}, &none))
	b.soon("peek", func() bool {
		list, err := c.Peek(ctx, b.account, q.ID, 5)
		return err == nil && len(list) == 1 && bytes.Contains(list[0].Body, []byte(`"n"`))
	})
	b.do("purge", c.Purge(ctx, b.account, q.ID))
	b.do("delete consumer", c.DeleteConsumer(ctx, b.account, q.ID, consumer.ID))
}

func writeWorkers(b *bench, ctx context.Context) {
	c := workers.NewClient(b.s)
	b.begin("create Worker", c.Create(ctx, b.account, workers.Upload{Name: b.name, File: "worker.js", CompatibilityDate: "2026-01-01",
		Source: []byte("export default { fetch() { return new Response('ok') }, scheduled() {} }")}))
	b.later("Worker", func(ctx context.Context) error { return c.Delete(ctx, b.account, b.name, false) })
	settings, err := c.Settings(ctx, b.account, b.name)
	b.do("settings", err)
	b.is("settings", settings.CompatibilityDate == "2026-01-01")
	modules, err := c.Source(ctx, b.account, b.name)
	b.do("source", err)
	b.is("source", len(modules) == 1 && bytes.Contains(modules[0].Content, []byte("'ok'")))
	b.do("add secret", c.AddSecret(ctx, b.account, b.name, "KEY", "made-up"))
	secrets, err := c.Secrets(ctx, b.account, b.name)
	b.do("secrets", err)
	b.is("secrets", len(secrets) == 1 && secrets[0].Name == "KEY")
	b.do("delete secret", c.DeleteSecret(ctx, b.account, b.name, "KEY"))
	b.do("set crons", c.SetCrons(ctx, b.account, b.name, []string{"0 0 1 1 *"}))
	crons, err := c.Crons(ctx, b.account, b.name)
	b.do("crons", err)
	b.is("crons", len(crons) == 1)
	b.do("clear crons", c.SetCrons(ctx, b.account, b.name, []string{}))
	off := false
	_, err = c.SetWorkersDev(ctx, b.account, b.name, &off, &off)
	b.do("workers.dev off", err)
	versions, _, err := c.Versions(ctx, b.account, b.name, 1)
	b.do("versions", err)
	if len(versions) == 0 {
		b.Fatal("a new Worker has no version")
	}
	b.do("deploy", c.Deploy(ctx, b.account, b.name, []workers.Share{{VersionID: versions[len(versions)-1].ID, Percentage: 100}}, "back", true))
	deployments, _, err := c.Deployments(ctx, b.account, b.name, 1)
	b.do("deployments", err)
	b.is("deploy", len(deployments) > 0 && deployments[0].Message == "back")

	// Cloudflare changes no secret while an older version than the newest is deployed.
	b.do("deploy the newest", c.Deploy(ctx, b.account, b.name, []workers.Share{{VersionID: versions[0].ID, Percentage: 100}}, "", true))

	// A new version of code and files, whose secret and settings stay.
	b.do("add secret", c.AddSecret(ctx, b.account, b.name, "KEY", "made-up"))
	site := workers.Upload{Name: b.name, File: "worker.js", Source: []byte("import { ok } from './lib/ok.js'; export default { fetch: () => new Response(ok) }"),
		Modules: []workers.Module{{Name: "lib/ok.js", Content: []byte("export const ok = 'ok'")}},
		Assets:  &workers.Assets{Files: fstest.MapFS{"index.html": {Data: []byte("<h1>" + b.name + "</h1>")}, "main.css": {Data: []byte("h1 { color: green }")}, "_headers": {Data: []byte("/*\n  X-Test: yes")}}, Binding: "ASSETS"}}
	b.do("publish", c.Publish(ctx, b.account, site))
	b.do("publish again", c.Publish(ctx, b.account, site))
	settings, err = c.Settings(ctx, b.account, b.name)
	b.do("settings after publish", err)
	bound := func(name, kind string) bool {
		return slices.ContainsFunc(settings.Bindings, func(o workers.Binding) bool { return o.Name == name && o.Type == kind })
	}
	b.is("settings after publish", settings.CompatibilityDate == "2026-01-01" && len(settings.Bindings) == 2 && bound("KEY", "secret_text") && bound("ASSETS", "assets"))
	modules, err = c.Source(ctx, b.account, b.name)
	b.do("source after publish", err)
	b.is("source after publish", len(modules) == 2 && modules[0].Name == "worker.js")
}

func writeTunnels(b *bench, ctx context.Context) {
	c := tunnels.NewClient(b.s)
	u, err := c.Create(ctx, b.account, b.name)
	b.begin("create tunnel", err)
	b.later("tunnel", func(ctx context.Context) error { return c.Delete(ctx, b.account, u.ID) })
	b.do("rename", c.Rename(ctx, b.account, u.ID, b.name+"-b"))
	token, err := c.Token(ctx, b.account, u.ID)
	b.do("token", err)
	b.is("token", token != "")
	// The hostname has no DNS record, so nothing leads here.
	_, err = c.Configure(ctx, b.account, u.ID, func(cfg *tunnels.Config) error {
		cfg.Hosts = append(cfg.Hosts, tunnels.Host{Hostname: b.name + ".example.com", Service: "http://localhost:8080"})
		return nil
	})
	b.do("configure", err)
	cfg, err := c.Config(ctx, b.account, u.ID)
	b.do("config", err)
	b.is("configure", len(cfg.Hosts) == 1 && cfg.Hosts[0].Service == "http://localhost:8080")
	b.do("rotate token", c.RotateToken(ctx, b.account, u.ID))
}

func writeTurnstile(b *bench, ctx context.Context) {
	c := turnstile.NewClient(b.s)
	w, err := c.Create(ctx, b.account, turnstile.Widget{Name: b.name, Domains: []string{"example.com"}, Mode: turnstile.Managed})
	b.begin("create widget", err)
	b.later("widget", func(ctx context.Context) error { return c.Delete(ctx, b.account, w.Sitekey) })
	b.is("secret", w.Secret != "")
	_, err = c.Update(ctx, b.account, w.Sitekey, func(w *turnstile.Widget) error { w.Domains = append(w.Domains, "example.net"); return nil })
	b.do("update", err)
	got, err := c.Get(ctx, b.account, w.Sitekey)
	b.do("get", err)
	b.is("update", len(got.Domains) == 2 && got.Name == b.name)
	rotated, err := c.RotateSecret(ctx, b.account, w.Sitekey, true)
	b.do("rotate secret", err)
	b.is("rotate secret", rotated.Secret != "" && rotated.Secret != w.Secret)
}

func writeLists(b *bench, ctx context.Context) {
	c := lists.NewClient(b.s)
	// A name takes no hyphens, so the description is what tells the fence whose the list is.
	l, err := c.Create(ctx, b.account, lists.List{Name: strings.ReplaceAll(b.name, "-", "_"), Kind: lists.IPs, Description: b.name})
	b.begin("create list", err)
	b.later("list", func(ctx context.Context) error { return c.Delete(ctx, b.account, l.ID) })
	b.do("add items", c.Add(ctx, b.account, l.ID, l.Kind, []lists.Item{{Value: "192.0.2.1", Comment: "one"}, {Value: "2001:db8::/32"}}))
	page, err := c.Items(ctx, b.account, l.ID, lists.Query{Search: "192.0.2."})
	b.do("items", err)
	b.is("search", len(page.Items) == 1 && page.Items[0].Comment == "one")
	b.do("update item", c.Update(ctx, b.account, l.ID, l.Kind, page.Items[0].ID, func(i *lists.Item) error { i.Comment = "two"; return nil }))
	page, err = c.Items(ctx, b.account, l.ID, lists.Query{})
	b.do("items", err)
	b.is("update item", len(page.Items) == 2 && slices.ContainsFunc(page.Items, func(i lists.Item) bool { return i.Comment == "two" }))
	b.do("delete items", c.Remove(ctx, b.account, l.ID, []string{page.Items[0].ID}))
	b.do("describe", c.Describe(ctx, b.account, l.ID, b.name+" once more"))
}

// writeWebAnalytics makes a site outside Cloudflare: one for a website would count its visitors.
func writeWebAnalytics(b *bench, ctx context.Context) {
	c := webanalytics.NewClient(b.s)
	made, err := c.Create(ctx, b.account, webanalytics.NewSite{Host: b.name + ".example.com"})
	b.begin("create site", err)
	b.later("site", func(ctx context.Context) error { return c.Delete(ctx, b.account, made.ID) })
	b.is("snippet", made.Token != "" && strings.Contains(made.Snippet(), made.Token))
	got, err := c.Get(ctx, b.account, made.ID)
	b.do("get", err)
	b.is("site", got.Name == b.name+".example.com" && got.Setup == webanalytics.Manual)
}

func writeGateway(b *bench, ctx context.Context) {
	c := aigateway.NewClient(b.s, b.account)
	_, err := c.Create(ctx, b.name, aigateway.Settings{CacheTTL: 60, CollectLogs: true, Authentication: true})
	b.begin("create gateway", err)
	b.later("gateway", func(ctx context.Context) error { return c.Delete(ctx, b.name) })
	_, err = c.Update(ctx, b.name, aigateway.Settings{CacheTTL: 300, RateLimit: 10, RateInterval: 60, CollectLogs: true, Authentication: true})
	b.do("update", err)
	got, err := c.Gateway(ctx, b.name)
	b.do("get", err)
	b.is("update", got.CacheTTL == 300 && got.RateLimit == 10 && got.RateInterval == 60 && got.Authentication)
}

// writeFirewall adds a rule that is off and matches no visitor.
func writeFirewall(b *bench, ctx context.Context) {
	if b.zone == "" {
		b.Skip("no zone to write to")
	}
	c := firewall.NewClient(b.s)
	before, err := c.CustomRules(ctx, b.zone)
	b.begin("rules", err)
	set, err := c.AddRule(ctx, b.zone, firewall.Rule{Description: b.name, Expression: `(http.request.uri.path eq "/` + b.name + `")`, Action: firewall.ManagedChallenge})
	b.begin("add rule", err)
	i := slices.IndexFunc(set.Rules, func(r firewall.Rule) bool { return r.Description == b.name })
	if i < 0 {
		b.Fatal("the new rule is not in the answer")
	}
	id := set.Rules[i].ID
	b.later("rule", func(ctx context.Context) error {
		after, err := c.DeleteRule(ctx, b.zone, set.ID, id)
		if err == nil && len(after.Rules) != len(before.Rules) {
			b.Errorf("%d rules after, %d before", len(after.Rules), len(before.Rules))
		}
		return err
	})
	b.is("add rule", !set.Rules[i].Enabled && len(set.Rules) == len(before.Rules)+1)
	set, err = c.EditRule(ctx, b.zone, id, func(r *firewall.Rule) error {
		r.Expression = `(http.request.uri.path eq "/` + b.name + `/b")`
		return nil
	})
	b.do("edit rule", err)
	i = slices.IndexFunc(set.Rules, func(r firewall.Rule) bool { return r.ID == id })
	b.is("edit rule", i >= 0 && strings.HasSuffix(set.Rules[i].Expression, `/b")`) && !set.Rules[i].Enabled)
}
