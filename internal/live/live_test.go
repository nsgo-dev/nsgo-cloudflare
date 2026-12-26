// Package live reads a real account through every client, to find where Cloudflare answers otherwise than cftest and the SDK say.
//
//	CLOUDFLARE_LIVE_TOKEN=… go test -count=1 -v ./internal/live
//
// It changes nothing: guard refuses every request that could. It prints counts and Cloudflare's refusals, never names, IDs or contents. Without the variable it reads cftest's account, so that the check itself stays right.
package live

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/aigateway"
	"github.com/nsgo-dev/nsgo-cloudflare/services/billing"
	"github.com/nsgo-dev/nsgo-cloudflare/services/d1"
	"github.com/nsgo-dev/nsgo-cloudflare/services/dns"
	"github.com/nsgo-dev/nsgo-cloudflare/services/firewall"
	"github.com/nsgo-dev/nsgo-cloudflare/services/kv"
	"github.com/nsgo-dev/nsgo-cloudflare/services/lists"
	"github.com/nsgo-dev/nsgo-cloudflare/services/pages"
	"github.com/nsgo-dev/nsgo-cloudflare/services/queues"
	"github.com/nsgo-dev/nsgo-cloudflare/services/r2"
	"github.com/nsgo-dev/nsgo-cloudflare/services/securitycenter"
	"github.com/nsgo-dev/nsgo-cloudflare/services/tunnels"
	"github.com/nsgo-dev/nsgo-cloudflare/services/turnstile"
	"github.com/nsgo-dev/nsgo-cloudflare/services/webanalytics"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workers"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workersai"
	"github.com/nsgo-dev/nsgo-cloudflare/services/zones"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// few is how many things of a list are opened.
const few = 2

// errWrite is a request that guard kept from being sent.
var errWrite = errors.New("live: refused to send a request that may change something")

// sqlPath is D1's query endpoint, which takes reads as POST.
var sqlPath = regexp.MustCompile(`/d1/database/[^/]+/(query|raw)$`)

// searchPath is Vectorize's search, which takes its vector as POST.
var searchPath = regexp.MustCompile(`/vectorize/v2/indexes/[^/]+/(query|get_by_ids)$`)

// quoted is a name or a text in SQL, whose semicolons end no statement.
var quoted = regexp.MustCompile(`"[^"]*"|'[^']*'`)

// onlyReads reports whether each statement of a query to D1 is one that cannot write: a SELECT, or a PRAGMA that sets nothing.
func onlyReads(body []byte) bool {
	var query struct{ SQL string }
	if json.Unmarshal(body, &query) != nil {
		return false
	}
	found := false
	for statement := range strings.SplitSeq(quoted.ReplaceAllString(query.SQL, "x"), ";") {
		if statement = strings.ToUpper(strings.TrimSpace(statement)); statement == "" {
			continue
		}
		if !strings.HasPrefix(statement, "SELECT ") && (!strings.HasPrefix(statement, "PRAGMA TABLE_") || strings.Contains(statement, "=")) {
			return false
		}
		found = true
	}
	return found
}

// guard sends reads alone: GET, GraphQL queries, D1 statements that write nothing, and searches of vectors.
type guard struct{ next http.RoundTripper }

func (g guard) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		return g.next.RoundTrip(r)
	}
	if r.Method != http.MethodPost || r.Body == nil {
		return nil, errWrite
	}
	body, err := io.ReadAll(r.Body)
	r.Body.Close()
	if err != nil {
		return nil, err
	}
	switch {
	case strings.HasSuffix(r.URL.Path, "/graphql") && !bytes.Contains(body, []byte("mutation")):
	case sqlPath.MatchString(r.URL.Path) && onlyReads(body):
	case searchPath.MatchString(r.URL.Path):
	default:
		return nil, errWrite
	}
	r = r.Clone(r.Context())
	r.Body = io.NopCloser(bytes.NewReader(body))
	return g.next.RoundTrip(r)
}

func TestGuard(t *testing.T) {
	sent := 0
	client := http.Client{Transport: guard{next: roundTrip(func(*http.Request) (*http.Response, error) {
		sent++
		return &http.Response{StatusCode: 200, Body: http.NoBody}, nil
	})}}
	for _, c := range []struct {
		method, path, body string
		ok                 bool
	}{
		{"GET", "/zones", "", true},
		{"POST", "/graphql", `{"query":"query { viewer { zones { id } } }"}`, true},
		{"POST", "/graphql", `{"query":"mutation { x }"}`, false},
		{"POST", "/accounts/a/d1/database/b/query", `{"sql":"SELECT * FROM users"}`, true},
		{"POST", "/accounts/a/d1/database/b/query", `{"sql":"DELETE FROM users"}`, false},
		{"POST", "/accounts/a/d1/database/b/query", `{"sql":"SELECT 1; DROP TABLE users"}`, false},
		{"POST", "/accounts/a/d1/database/b/query", `{"sql":"SELECT '; DROP' FROM \"a;=\"\"b\""}`, true},
		{"POST", "/accounts/a/d1/database/b/query", `{"sql":"SELECT 'it''s'; DROP TABLE users"}`, false},
		{"POST", "/accounts/a/d1/database/b/query", `{"sql":"PRAGMA user_version = 2"}`, false},
		{"POST", "/accounts/a/d1/database/b/query", `{"batch":[{"sql":"DELETE FROM users"}]}`, false},
		{"POST", "/accounts/a/d1/database", `{"name":"x"}`, false},
		{"POST", "/accounts/a/d1/database/b/export", `{}`, false},
		{"PUT", "/graphql", `{}`, false}, {"PATCH", "/zones/z", `{}`, false}, {"DELETE", "/zones/z", "", false},
	} {
		before := sent
		r, err := http.NewRequest(c.method, "https://api.example.com"+c.path, strings.NewReader(c.body))
		if err != nil {
			t.Fatal(err)
		}
		_, err = client.Do(r)
		if ok := err == nil && sent == before+1; ok != c.ok {
			t.Errorf("%s %s %s sent: %v, want %v", c.method, c.path, c.body, ok, c.ok)
		}
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// identifier is what a message may hold that says whose account it is.
var identifier = regexp.MustCompile(`(?i)[0-9a-f]{32}|[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}|\S+@\S+`)

// report logs what a read brought. A missing permission is the token's matter, and anything else a finding.
func report[T any](t *testing.T, what string, count func(T) int) func(T, error) T {
	return func(got T, err error) T {
		t.Helper()
		switch {
		case err == nil && count != nil:
			t.Logf("%-26s %d", what, count(got))
		case err == nil:
			t.Logf("%-26s ok", what)
		case session.KindOf(err) == session.KindForbidden || session.KindOf(err) == session.KindSignedOut:
			t.Logf("%-26s NOT PERMITTED", what)
		default:
			t.Errorf("%-26s %s", what, identifier.ReplaceAllString(session.Message(err), "…"))
		}
		return got
	}
}

func many[E any](list []E) int { return len(list) }

func first[E any](list []E) []E { return list[:min(len(list), few)] }

// reads are the checks by service, for the account they are given.
var reads = map[string]func(*testing.T, context.Context, *session.Session, string){
	"zones": readZones, "workers": readWorkers, "pages": readPages, "storage": readStorage, "queues": readQueues, "tunnels": readTunnels, "turnstile": readTurnstile, "lists": readLists, "securitycenter": readSecurityCenter, "webanalytics": readWebAnalytics, "ai": readAI, "billing": readBilling,
}

func TestRead(t *testing.T) {
	s := cftest.Demo().Session()
	if token := os.Getenv("CLOUDFLARE_LIVE_TOKEN"); token != "" {
		s = session.New(session.Credentials{Token: token}, session.Config{HTTPClient: &http.Client{Transport: guard{next: http.DefaultTransport}}})
	} else {
		s = session.New(session.Credentials{Token: cftest.Token}, session.Config{HTTPClient: &http.Client{Transport: guard{next: s.HTTPClient().Transport}}})
	}
	ctx := t.Context()
	accounts := report(t, "accounts", many[session.Account])(s.Accounts(ctx))
	if len(accounts) == 0 {
		t.Fatal("the token reaches no account")
	}
	for _, a := range accounts {
		// Each service has a test of its own, so that one that fails leaves the others to be read.
		for name, read := range reads {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				read(t, ctx, s, a.ID)
			})
		}
	}
}

func readZones(t *testing.T, ctx context.Context, s *session.Session, account string) {
	c, f := zones.NewClient(s), firewall.NewClient(s)
	now := time.Now()
	for _, z := range first(report(t, "zones", many[zones.Zone])(c.List(ctx, account))) {
		report[zones.Zone](t, "zone", nil)(c.Get(ctx, z.ID))
		report(t, "certificates", many[zones.Certificate])(c.Certificates(ctx, z.ID))
		report(t, "settings", func(m map[string]zones.Setting) int { return len(m) })(c.Settings(ctx, z.ID, "ssl", "always_use_https", "min_tls_version", "http3", "development_mode", "cache_level", "browser_cache_ttl"))
		for _, p := range []zones.Period{zones.Last24Hours, zones.Last7Days, zones.Last30Days} {
			report[zones.Traffic](t, "traffic", nil)(c.Traffic(ctx, z.ID, p))
		}
		report(t, "records", many[dns.Record])(dns.NewClient(s).List(ctx, z.ID))
		report[firewall.Ruleset](t, "custom rules", nil)(f.CustomRules(ctx, z.ID))
		report[firewall.Ruleset](t, "rate limits", nil)(f.RateLimits(ctx, z.ID))
		report(t, "access rules", many[firewall.AccessRule])(f.AccessRules(ctx, z.ID))
		q := firewall.EventQuery{Since: now.Add(-23 * time.Hour), Until: now}
		report(t, "events", many[firewall.Event])(f.Events(ctx, z.ID, q))
		counts, err := f.EventCounts(ctx, z.ID, q)
		if err != nil && strings.Contains(err.Error(), "does not have access to the path") {
			// The Free plan has no counts, and the view tallies the events instead.
			err = nil
		}
		report(t, "event counts", many[firewall.ActionCount])(counts, err)
	}
}

func readWorkers(t *testing.T, ctx context.Context, s *session.Session, account string) {
	c := workers.NewClient(s)
	for _, w := range first(report(t, "scripts", many[workers.Script])(c.List(ctx, account))) {
		report[workers.Settings](t, "settings", nil)(c.Settings(ctx, account, w.Name))
		report[workers.WorkersDev](t, "workers.dev", nil)(c.WorkersDev(ctx, account, w.Name))
		report[workers.Metrics](t, "metrics", nil)(c.Metrics(ctx, account, w.Name, 24))
		report(t, "secrets", many[workers.Secret])(c.Secrets(ctx, account, w.Name))
		report(t, "domains", many[workers.Domain])(c.Domains(ctx, account, w.Name))
		report(t, "routes", many[workers.Route])(c.Routes(ctx, account, w.Name))
		report(t, "crons", many[string])(c.Crons(ctx, account, w.Name))
		report(t, "source", many[workers.Module])(c.Source(ctx, account, w.Name))
		versions, _, err := c.Versions(ctx, account, w.Name, 1)
		for _, v := range first(report(t, "versions", many[workers.Version])(versions, err)) {
			report[workers.VersionDetails](t, "version", nil)(c.Version(ctx, account, w.Name, v.ID))
		}
		deployments, _, err := c.Deployments(ctx, account, w.Name, 1)
		report(t, "deployments", many[workers.Deployment])(deployments, err)
	}
}

func readPages(t *testing.T, ctx context.Context, s *session.Session, account string) {
	c := pages.NewClient(s)
	for _, p := range first(report(t, "projects", many[pages.Project])(c.Projects(ctx, account))) {
		report[pages.Project](t, "project", nil)(c.Project(ctx, account, p.Name))
		report(t, "domains", many[pages.Domain])(c.Domains(ctx, account, p.Name))
		for _, env := range []pages.Environment{pages.Production, pages.Preview} {
			page := report(t, "deployments", func(p pages.DeploymentPage) int { return len(p.Deployments) })(c.Deployments(ctx, account, p.Name, env, 1))
			for _, d := range page.Deployments[:min(1, len(page.Deployments))] {
				report[pages.Deployment](t, "deployment", nil)(c.Deployment(ctx, account, p.Name, d.ID))
				report(t, "log lines", func(l pages.Log) int { return len(l.Lines) })(c.Log(ctx, account, p.Name, d.ID))
			}
		}
	}
}

func readStorage(t *testing.T, ctx context.Context, s *session.Session, account string) {
	keys := kv.NewClient(s)
	for _, n := range first(report(t, "namespaces", many[kv.Namespace])(keys.Namespaces(ctx, account))) {
		page := report(t, "keys", func(p kv.Page) int { return len(p.Keys) })(keys.List(ctx, account, n.ID, kv.Query{Limit: 10}))
		for _, k := range page.Keys[:min(1, len(page.Keys))] {
			report[kv.Key](t, "key", nil)(keys.Stat(ctx, account, n.ID, k.Name))
		}
	}
	buckets := r2.NewClient(s)
	for _, b := range first(report(t, "buckets", many[r2.Bucket])(buckets.Buckets(ctx, account))) {
		if b := report[r2.Bucket](t, "bucket", nil)(buckets.Bucket(ctx, account, b.Ref)); b.Name != "" && (b.Location == "" || b.StorageClass == "") {
			t.Error("a bucket has no location or storage class")
		}
		report[r2.DevDomain](t, "r2.dev", nil)(buckets.DevDomain(ctx, account, b.Ref))
		report(t, "bucket domains", many[r2.Domain])(buckets.Domains(ctx, account, b.Ref))
		report[r2.Rules[r2.CORSRule]](t, "CORS", nil)(buckets.CORS(ctx, account, b.Ref))
		report[r2.Rules[r2.LifecycleRule]](t, "lifecycle", nil)(buckets.Lifecycle(ctx, account, b.Ref))
		report[r2.Usage](t, "usage", nil)(buckets.Usage(ctx, account, b.Ref))
		report(t, "objects", func(l r2.Listing) int { return len(l.Objects) + len(l.Folders) })(buckets.Objects(ctx, account, b.Ref, r2.Query{Delimiter: r2.Delimiter, Limit: 10}))
	}
	databases := d1.NewClient(s)
	for _, d := range first(report(t, "databases", many[d1.Database])(databases.List(ctx, account))) {
		report[d1.Database](t, "database", nil)(databases.Get(ctx, account, d.ID))
		report[string](t, "bookmark", nil)(databases.Bookmark(ctx, account, d.ID, time.Time{}))
		for _, table := range first(report(t, "tables", many[d1.Table])(databases.Tables(ctx, account, d.ID))) {
			described, err := databases.Describe(ctx, account, d.ID, table)
			report[d1.Table](t, "table", nil)(described, err)
			if err == nil {
				report(t, "rows", many[d1.Row])(databases.Rows(ctx, account, d.ID, described, d1.RowsOptions{Limit: 5}))
			}
		}
	}
}

// readQueues leaves the messages alone: looking at one counts as an attempt to deliver it.
func readQueues(t *testing.T, ctx context.Context, s *session.Session, account string) {
	c := queues.NewClient(s)
	for _, q := range first(report(t, "queues", many[queues.Queue])(c.List(ctx, account))) {
		report[queues.Queue](t, "queue", nil)(c.Get(ctx, account, q.ID))
		report[queues.Metrics](t, "metrics", nil)(c.Metrics(ctx, account, q.ID))
	}
}

func readTunnels(t *testing.T, ctx context.Context, s *session.Session, account string) {
	c := tunnels.NewClient(s)
	for _, u := range first(report(t, "tunnels", many[tunnels.Tunnel])(c.List(ctx, account))) {
		report[tunnels.Tunnel](t, "tunnel", nil)(c.Get(ctx, account, u.ID))
		report(t, "connectors", many[tunnels.Connector])(c.Connectors(ctx, account, u.ID))
		if u.Remote {
			report[tunnels.Config](t, "config", nil)(c.Config(ctx, account, u.ID))
		}
	}
}

func readTurnstile(t *testing.T, ctx context.Context, s *session.Session, account string) {
	c := turnstile.NewClient(s)
	for _, w := range first(report(t, "widgets", many[turnstile.Widget])(c.List(ctx, account))) {
		report[turnstile.Widget](t, "widget", nil)(c.Get(ctx, account, w.Sitekey))
	}
}

func readBilling(t *testing.T, ctx context.Context, s *session.Session, account string) {
	c := billing.NewClient(s)
	for _, p := range first(report(t, "billing periods", many[billing.Period])(c.Periods(ctx, account))) {
		report(t, "usage", func(u billing.Usage) int { return len(u.Products) })(c.Usage(ctx, account, p))
	}
	if list, err := c.Limits(ctx, account); session.KindOf(err) == session.KindNotFound {
		t.Log("spend limits               NOT OFFERED")
	} else {
		report(t, "spend limits", many[billing.Limit])(list, err)
	}
	report(t, "budget alerts", many[billing.Budget])(c.Budgets(ctx, account))
	report(t, "subscriptions", many[billing.Subscription])(c.Subscriptions(ctx, account))
	report(t, "billing history", many[billing.Entry])(c.History(ctx, account))
}

func readLists(t *testing.T, ctx context.Context, s *session.Session, account string) {
	c := lists.NewClient(s)
	for _, l := range first(report(t, "lists", many[lists.List])(c.Lists(ctx, account))) {
		report(t, "items", func(p lists.Page) int { return len(p.Items) })(c.Items(ctx, account, l.ID, lists.Query{}))
	}
	report(t, "bulk redirects", func(s lists.Ruleset) int { return len(s.Rules) })(c.Rules(ctx, account))
}

func readSecurityCenter(t *testing.T, ctx context.Context, s *session.Session, account string) {
	c := securitycenter.NewClient(s)
	report(t, "archived insights", many[securitycenter.Insight])(c.List(ctx, account, true))
	for _, i := range report(t, "insights", many[securitycenter.Insight])(c.List(ctx, account, false)) {
		if i.More {
			report(t, "context", func(s string) int { return len(s) })(c.Context(ctx, account, i.ID))
			break
		}
	}
}

func readWebAnalytics(t *testing.T, ctx context.Context, s *session.Session, account string) {
	c := webanalytics.NewClient(s)
	for _, w := range first(report(t, "sites", many[webanalytics.Site])(c.List(ctx, account))) {
		report[webanalytics.Site](t, "site", nil)(c.Get(ctx, account, w.ID))
		report(t, "rules", many[webanalytics.Rule])(c.Rules(ctx, account, w.RulesetID))
		for _, p := range []webanalytics.Period{webanalytics.Last24Hours, webanalytics.Last30Days} {
			report[webanalytics.Traffic](t, "traffic", nil)(c.Traffic(ctx, account, w.ID, p))
			report[webanalytics.Vitals](t, "vitals", nil)(c.Vitals(ctx, account, w.ID, p))
		}
		for _, d := range []webanalytics.Dimension{webanalytics.ByPath, webanalytics.ByCountry, webanalytics.ByReferrer, webanalytics.ByBrowser} {
			report(t, "top", func(top webanalytics.Top) int { return len(top.Shares) })(c.Top(ctx, account, w.ID, d, webanalytics.Last7Days))
		}
	}
}

func readAI(t *testing.T, ctx context.Context, s *session.Session, account string) {
	models := workersai.NewClient(s, account)
	tasks := map[string]bool{}
	for _, m := range report(t, "models", many[workersai.Model])(models.Models(ctx)) {
		// One of each task: the catalogue has a hundred.
		if !tasks[m.Task] {
			tasks[m.Task] = true
			report[workersai.Schema](t, "schema of "+m.Task, nil)(models.Schema(ctx, m.Name))
		}
	}
	gateways := aigateway.NewClient(s, account)
	for _, g := range first(report(t, "gateways", many[aigateway.Gateway])(gateways.Gateways(ctx))) {
		report(t, "logs", func(p aigateway.LogPage) int { return len(p.Logs) })(gateways.Logs(ctx, g.ID, aigateway.LogQuery{}))
	}
}
