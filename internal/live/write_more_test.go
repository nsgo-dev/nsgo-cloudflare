package live

import (
	"bytes"
	"context"
	"io"
	"mime/multipart"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo-cloudflare/services/dns"
	"github.com/nsgo-dev/nsgo-cloudflare/services/pages"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workersai"
	"github.com/nsgo-dev/nsgo-cloudflare/services/zones"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// writeDNS keeps to TXT records of a name nobody asks for.
func writeDNS(b *bench, ctx context.Context) {
	c, host := dns.NewClient(b.s), b.host(ctx)
	before, err := c.List(ctx, b.zone)
	b.begin("records", err)
	ours := func(list []dns.Record) []dns.Record {
		return slices.DeleteFunc(slices.Clone(list), func(r dns.Record) bool { return !strings.HasPrefix(r.Name, b.name) })
	}
	b.later("records", func(ctx context.Context) error {
		list, err := c.List(ctx, b.zone)
		if err != nil {
			return err
		}
		for _, r := range ours(list) {
			// The second time finds nothing, which is no error.
			for range 2 {
				if err := c.Delete(ctx, b.zone, r.ID); err != nil {
					return err
				}
			}
		}
		after, err := c.List(ctx, b.zone)
		if err != nil {
			return err
		}
		for _, r := range before {
			if !slices.ContainsFunc(after, func(now dns.Record) bool { return reflect.DeepEqual(now, r) }) {
				b.Errorf("a %s record that was there before is changed", r.Type)
			}
		}
		if len(after) != len(before) {
			b.Errorf("%d records after, %d before", len(after), len(before))
		}
		return nil
	})
	text := `v=test; say "hi" & 100% <ok>`
	made, err := c.Create(ctx, b.zone, dns.Record{Type: "TXT", Name: host, Content: text, Comment: b.name})
	b.begin("create record", err)
	b.Logf("%-22s kept as %s", "", made.Content)
	b.is("create record", made.ID != "" && made.Name == host && made.TTL == dns.Automatic && made.Comment == b.name && !made.Proxied && !made.Proxiable)
	_, err = c.Create(ctx, b.zone, dns.Record{Type: "TXT", Name: host, Content: text, Comment: b.name})
	b.tell("the same again", err)
	changed, err := c.Update(ctx, b.zone, made.ID, func(r *dns.Record) error { r.TTL, r.Comment = 300, ""; return nil })
	b.do("update", err)
	b.is("update", changed.TTL == 300 && changed.Comment == "" && changed.Content == made.Content && changed.ID == made.ID)
	changed, err = c.Update(ctx, b.zone, made.ID, func(r *dns.Record) error { r.Content = "second"; return nil })
	b.do("update content", err)
	b.is("update content", strings.Trim(changed.Content, `"`) == "second" && changed.TTL == 300)

	imported := b.name + "-i" + strings.TrimPrefix(host, b.name)
	added, err := c.Import(ctx, b.zone, imported+". 300 IN TXT \"imported\"\n", false)
	b.do("import", err)
	b.is("import", added == 1)
	var list []dns.Record
	b.soon("records", func() bool {
		list, err = c.List(ctx, b.zone)
		return err == nil && slices.ContainsFunc(list, func(r dns.Record) bool { return r.Name == imported })
	})
	bind, err := c.Export(ctx, b.zone)
	b.do("export", err)
	b.is("export", strings.Contains(bind, host+".") && strings.Contains(bind, "second"))
	_, err = c.Create(ctx, b.zone, dns.Record{Type: "A", Name: host, Content: b.name})
	b.tell("no address", err)
}

// writeZone drops from the cache what was never in it. Everything else that can be changed here is a setting of a website in use.
func writeZone(b *bench, ctx context.Context) {
	c, host := zones.NewClient(b.s), b.host(ctx)
	name := strings.TrimPrefix(host, b.name+".")
	b.begin("purge a URL", c.Purge(ctx, b.zone, zones.Purge{URLs: []string{"https://" + name + "/" + b.name + "?a=1&b=2"}}))
	b.do("purge a prefix", c.Purge(ctx, b.zone, zones.Purge{Prefixes: []string{name + "/" + b.name}}))
	b.do("purge a host", c.Purge(ctx, b.zone, zones.Purge{Hosts: []string{host}}))
	b.do("purge a tag", c.Purge(ctx, b.zone, zones.Purge{Tags: []string{b.name}}))
	b.tell("another's URL", c.Purge(ctx, b.zone, zones.Purge{URLs: []string{"https://example.org/" + b.name}}))
}

// writePages makes a project that takes uploads, and uploads a Worker of one line to it: a project of a repository would need the owner's GitHub.
func writePages(b *bench, ctx context.Context) {
	c := pages.NewClient(b.s)
	_, err := c.Projects(ctx, b.account)
	b.begin("projects", err)
	root := "accounts/" + b.account + "/pages/projects"
	b.begin("create project", b.s.JSON(ctx, http.MethodPost, root, nil, map[string]any{"name": b.name, "production_branch": "main"}, nil))
	b.later("project", func(ctx context.Context) error {
		for range 2 {
			if err := c.DeleteProject(ctx, b.account, b.name); err != nil {
				return err
			}
		}
		_, err := c.Project(ctx, b.account, b.name)
		if session.KindOf(err) != session.KindNotFound {
			b.Errorf("a deleted project answers %v", err)
		}
		return nil
	})
	read := func() pages.Project {
		b.Helper()
		p, err := c.Project(ctx, b.account, b.name)
		b.do("project", err)
		return p
	}
	p := read()
	b.is("project", p.Name == b.name && p.ProductionBranch == "main" && p.Source == nil && p.Live == nil && p.Latest == nil)

	b.do("build settings", c.SetBuild(ctx, b.account, b.name, pages.BuildSettings{Command: "npm run build", Output: "dist", Root: "site"}))
	b.is("build settings", read().Build == pages.BuildSettings{Command: "npm run build", Output: "dist", Root: "site"})
	b.do("no build settings", c.SetBuild(ctx, b.account, b.name, pages.BuildSettings{}))
	b.is("no build settings", read().Build == pages.BuildSettings{})
	b.tell("purge build cache", c.PurgeBuildCache(ctx, b.account, b.name))

	variables := func() []pages.Variable { return read().Configs[pages.Production].Variables }
	b.do("add variable", c.AddVariable(ctx, b.account, b.name, pages.Production, pages.Variable{Name: "PLAIN", Value: "a & b"}))
	b.do("add secret", c.AddVariable(ctx, b.account, b.name, pages.Production, pages.Variable{Name: "SECRET", Value: "made-up", Secret: true}))
	b.is("variables", slices.Equal(variables(), []pages.Variable{{Name: "PLAIN", Value: "a & b"}, {Name: "SECRET", Secret: true}}))
	b.do("set variable", c.SetVariable(ctx, b.account, b.name, pages.Production, pages.Variable{Name: "PLAIN", Value: "c"}))
	b.is("set variable", slices.Equal(variables(), []pages.Variable{{Name: "PLAIN", Value: "c"}, {Name: "SECRET", Secret: true}}))
	b.do("delete variable", c.DeleteVariable(ctx, b.account, b.name, pages.Production, "PLAIN"))
	b.is("delete variable", slices.Equal(variables(), []pages.Variable{{Name: "SECRET", Secret: true}}) && len(read().Configs[pages.Preview].Variables) == 0)

	upload := func(what, branch string) string {
		b.Helper()
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		_ = form.WriteField("manifest", "{}")
		_ = form.WriteField("branch", branch)
		part, _ := form.CreateFormFile("_worker.js", "_worker.js")
		_, _ = io.WriteString(part, `export default { fetch() { return new Response("ok") } };`)
		form.Close()
		resp, err := b.s.Do(ctx, http.MethodPost, root+"/"+b.name+"/deployments", nil, form.FormDataContentType(), &body)
		b.do(what, err)
		resp.Body.Close()
		page, err := c.Deployments(ctx, b.account, b.name, "", 1)
		b.do("deployments", err)
		id := page.Deployments[0].ID
		b.within(2*time.Minute, what+", deployed", func() bool {
			d, err := c.Deployment(ctx, b.account, b.name, id)
			return err == nil && d.State == pages.Deployed
		})
		return id
	}
	first, second, preview := upload("upload", "main"), upload("upload again", "main"), upload("upload a preview", "try/this")
	log, err := c.Log(ctx, b.account, b.name, first)
	b.tell("log", err)
	b.Logf("%-22s %d lines", "", len(log.Lines))
	d, err := c.Deployment(ctx, b.account, b.name, preview)
	b.do("preview", err)
	b.is("preview", d.Environment == pages.Preview && d.Branch == "try/this" && len(d.Aliases) == 1 && d.Trigger == "ad_hoc")
	page, err := c.Deployments(ctx, b.account, b.name, pages.Production, 1)
	b.do("production deployments", err)
	b.is("production deployments", len(page.Deployments) == 2 && page.Deployments[0].ID == second && !page.More)
	live := func() string {
		if l := read().Live; l != nil {
			return l.ID
		}
		return ""
	}
	b.soon("second is live", func() bool { return live() == second })
	b.do("roll back", c.Rollback(ctx, b.account, b.name, first))
	b.soon("first is live", func() bool { return live() == first })
	err = c.DeleteDeployment(ctx, b.account, b.name, first, false)
	b.tell("delete the live one", err)
	b.is("delete the live one", err != nil)
	b.do("delete deployment", c.DeleteDeployment(ctx, b.account, b.name, second, false))
	b.do("delete it again", c.DeleteDeployment(ctx, b.account, b.name, second, false))
	b.tell("delete the preview", c.DeleteDeployment(ctx, b.account, b.name, preview, false))
	b.do("force it", c.DeleteDeployment(ctx, b.account, b.name, preview, true))
	_, err = c.Retry(ctx, b.account, b.name, first)
	b.tell("retry an upload", err)
	_, err = c.Deploy(ctx, b.account, b.name, "")
	b.tell("deploy no repository", err)

	// A name that is never anyone's, so that no website is touched.
	domain := b.name + ".example.com"
	_, err = c.AddDomain(ctx, b.account, b.name, domain)
	b.tell("add domain", err)
	if err != nil {
		return
	}
	domains, err := c.Domains(ctx, b.account, b.name)
	b.do("domains", err)
	b.is("domains", len(domains) == 1 && domains[0].Name == domain)
	_, err = c.RetryDomain(ctx, b.account, b.name, domain)
	b.tell("retry domain", err)
	b.do("delete domain", c.DeleteDomain(ctx, b.account, b.name, domain))
}

// writeAI asks a model of each kind of answer for very little, which costs next to nothing.
func writeAI(b *bench, ctx context.Context) {
	c := workersai.NewClient(b.s, b.account)
	const chat, embed = "@cf/meta/llama-3.3-70b-instruct-fp8-fast", "@cf/baai/bge-m3"
	out, err := c.Run(ctx, embed, map[string]any{"text": []string{b.name, "a & b"}})
	b.begin("embedding", err)
	var vectors struct{ Data [][]float64 }
	b.do("read embedding", out.Decode(&vectors))
	b.is("embedding", len(vectors.Data) == 2 && len(vectors.Data[0]) > 0 && len(vectors.Data[0]) == len(vectors.Data[1]))

	out, err = c.Run(ctx, "@cf/huggingface/distilbert-sst-2-int8", map[string]any{"text": "What a wonderful day. " + b.name})
	b.do("sentiment", err)
	var labels []struct {
		Label string
		Score float64
	}
	b.do("read sentiment", out.Decode(&labels))
	b.is("sentiment", len(labels) == 2)

	out, err = c.Run(ctx, "@cf/deepgram/aura-2-en", map[string]any{"text": b.name})
	b.do("speech", err)
	b.is("speech", out.Result == nil && len(out.Data) > 0 && strings.HasPrefix(out.ContentType, "audio/"))
	b.Logf("%-22s %d bytes of %s", "", len(out.Data), out.ContentType)

	var text strings.Builder
	var usage *workersai.Usage
	chunks, finish := 0, ""
	for chunk, err := range c.Chat(ctx, chat, workersai.ChatRequest{MaxTokens: 24, Messages: []workersai.Message{{Role: "user", Content: "Count from one to twenty in words. (" + b.name + ")"}}}) {
		if err != nil {
			b.do("chat", err)
		}
		text.WriteString(chunk.Text)
		chunks++
		if chunk.Usage != nil {
			usage = chunk.Usage
		}
		if chunk.Finish != "" {
			finish = chunk.Finish
		}
	}
	b.Logf("%-22s %d chunks, %d characters, usage %+v, finish %q", "chat", chunks, text.Len(), usage, finish)
	b.is("chat", text.Len() > 0 && chunks > 1)

	for _, err := range c.Chat(ctx, "@cf/meta/"+b.name, workersai.ChatRequest{Messages: []workersai.Message{{Role: "user", Content: "hi"}}}) {
		b.tell("no such model", err)
	}
	_, err = c.Run(ctx, embed, map[string]any{"wrong": b.name})
	b.tell("a wrong input", err)
}
