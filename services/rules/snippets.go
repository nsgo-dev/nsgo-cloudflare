package rules

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/cloudflare/cloudflare-go/v7/option"
	"github.com/cloudflare/cloudflare-go/v7/snippets"
	segjson "github.com/segmentio/encoding/json"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// snippetPhase is where snippets run. Their rules have an API of their own.
const snippetPhase Phase = "http_request_snippets"

// Snippet is JavaScript of a zone that runs on the requests its rule matches.
type Snippet struct {
	// Name is lower-case letters, digits and "_", and cannot change.
	Name              string
	Created, Modified time.Time
	// Rule says when the snippet runs. One without a rule never does.
	Rule *SnippetRule
}

// SnippetRule says which requests a snippet runs on.
type SnippetRule struct {
	Description string
	// Expression is what the rule matches, in Cloudflare's rules language.
	Expression string
	Enabled    bool
}

// SnippetFile is a JavaScript module of a snippet.
type SnippetFile struct{ Name, Code string }

// SnippetCode is what a snippet runs: Main is the name of the file whose default export answers requests.
type SnippetCode struct {
	Main  string
	Files []SnippetFile
}

func (c SnippetCode) same(o SnippetCode) bool {
	return c.Main == o.Main && slices.Equal(c.Files, o.Files)
}

// snippetRule is a rule as Cloudflare keeps it, with what SnippetRule does not show.
type snippetRule map[string]json.RawMessage

func (r snippetRule) snippet() (name string) {
	_ = segjson.Unmarshal(r["snippet_name"], &name)
	return name
}

func (r snippetRule) read() SnippetRule {
	rule := SnippetRule{Enabled: true}
	_ = segjson.Unmarshal(r["description"], &rule.Description)
	_ = segjson.Unmarshal(r["expression"], &rule.Expression)
	_ = segjson.Unmarshal(r["enabled"], &rule.Enabled)
	return rule
}

func (r snippetRule) write(rule SnippetRule) {
	r["description"], r["expression"], r["enabled"] = encode(rule.Description), encode(rule.Expression), encode(rule.Enabled)
}

func snippetPath(zoneID string, parts ...string) string {
	path := "zones/" + url.PathEscape(zoneID) + "/snippets"
	for _, p := range parts {
		path += "/" + url.PathEscape(p)
	}
	return path
}

// rulesPath is where the rules of a zone's snippets are.
const rulesPath = "snippet_rules"

func (c *Client) snippetRules(ctx context.Context, zoneID string) ([]snippetRule, error) {
	var rules []snippetRule
	err := c.session.JSON(ctx, http.MethodGet, snippetPath(zoneID, rulesPath), nil, nil, &rules)
	if noneYet(err) {
		return nil, nil
	}
	return slices.DeleteFunc(rules, func(r snippetRule) bool { return r == nil }), err
}

// changeSnippetRules reads the rules of a zone's snippets, has change edit the list and writes it back, since Cloudflare takes all of them at once and drops those left out. What someone else changes between the two is lost.
func (c *Client) changeSnippetRules(ctx context.Context, zoneID string, change func([]snippetRule) ([]snippetRule, error)) error {
	rules, err := c.snippetRules(ctx, zoneID)
	if err != nil {
		return err
	}
	before := encode(rules)
	next, err := change(rules)
	if err != nil || bytes.Equal(encode(next), before) {
		return err
	}
	if len(next) == 0 {
		return session.Gone(c.session.JSON(ctx, http.MethodDelete, snippetPath(zoneID, rulesPath), nil, nil, nil))
	}
	for _, r := range next {
		for _, name := range []string{"id", "version", "last_updated"} {
			delete(r, name)
		}
	}
	return c.session.JSON(ctx, http.MethodPut, snippetPath(zoneID, rulesPath), nil, map[string]any{"rules": next}, nil)
}

func (c *Client) snippetsByName(ctx context.Context, zoneID string) (map[string]*Snippet, error) {
	byName := map[string]*Snippet{}
	for pageNum := int64(1); ; pageNum++ {
		params := snippets.SnippetListParams{ZoneID: sdk.String(zoneID)}
		if pageNum > 1 {
			params.Page = sdk.Int(pageNum)
		}
		var page struct {
			sdk.Status
			Result []struct {
				SnippetName string    `json:"snippet_name"`
				CreatedOn   time.Time `json:"created_on"`
				ModifiedOn  time.Time `json:"modified_on"`
			} `json:"result"`
			Info struct {
				TotalPages int64 `json:"total_pages"`
			} `json:"result_info"`
		}
		var resp *http.Response
		if _, err := c.snippets.List(ctx, params, option.WithResponseBodyInto(&resp), sdk.DeferRefusal); err != nil {
			return nil, err
		}
		if err := session.Read(resp, &page); err != nil {
			return nil, err
		}
		if len(page.Result) == 0 {
			break
		}
		repeated := false
		for i := range page.Result {
			s := &page.Result[i]
			if byName[s.SnippetName] != nil {
				// The pager stops at an empty page only, and the documentation has this list without pages.
				repeated = true
				break
			}
			byName[s.SnippetName] = &Snippet{Name: s.SnippetName, Created: s.CreatedOn, Modified: cmp.Or(s.ModifiedOn, s.CreatedOn)}
		}
		if repeated || (page.Info.TotalPages > 0 && pageNum >= page.Info.TotalPages) {
			break
		}
	}
	return byName, nil
}

// Snippets returns a zone's snippets in the order they run, then those without a rule by name.
func (c *Client) Snippets(ctx context.Context, zoneID string) ([]Snippet, error) {
	byName, err := c.snippetsByName(ctx, zoneID)
	if err != nil {
		return nil, err
	}
	rules, err := c.snippetRules(ctx, zoneID)
	if err != nil {
		return nil, err
	}
	list := make([]Snippet, 0, len(byName))
	for _, r := range rules {
		if s := byName[r.snippet()]; s != nil && s.Rule == nil {
			rule := r.read()
			s.Rule = &rule
			list = append(list, *s)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(byName)) {
		if byName[name].Rule == nil {
			list = append(list, *byName[name])
		}
	}
	return list, nil
}

// firstFile is what the file of a snippet is called that has no name for it.
const firstFile = "snippet.js"

// maxSnippet bounds the code read. Cloudflare takes 32 KB.
const maxSnippet = 1 << 20

// SnippetCode returns the code of the snippet called name.
func (c *Client) SnippetCode(ctx context.Context, zoneID, name string) (SnippetCode, error) {
	resp, err := c.session.Do(ctx, http.MethodGet, snippetPath(zoneID, name, "content"), nil, "", nil)
	if err != nil {
		return SnippetCode{}, err
	}
	defer resp.Body.Close()
	code, err := parseSnippet(resp.Header.Get("Content-Type"), resp.Header.Get("cf-entrypoint"), io.LimitReader(resp.Body, maxSnippet))
	if err != nil {
		return SnippetCode{}, fmt.Errorf("reading the snippet's code: %w", err)
	}
	return code, nil
}

// parseSnippet reads the files out of a form with a part each, or the only file of an answer that is no form. main is the main one's name where the answer tells it; otherwise it is the first that exports a default, which only that one has to.
func parseSnippet(contentType, main string, body io.Reader) (SnippetCode, error) {
	kind, params, err := mime.ParseMediaType(contentType)
	if err != nil || !strings.HasPrefix(kind, "multipart/") {
		text, err := io.ReadAll(body)
		main = cmp.Or(main, firstFile)
		return SnippetCode{Main: main, Files: []SnippetFile{{main, string(text)}}}, err
	}
	var code SnippetCode
	form := multipart.NewReader(body, params["boundary"])
	for {
		part, err := form.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return SnippetCode{}, err
		}
		text, err := io.ReadAll(part)
		if err != nil {
			return SnippetCode{}, err
		}
		// Cloudflare's documentation sends every file as a part called files, so the file's own name comes first, with its directories, which FileName leaves out.
		_, named, _ := mime.ParseMediaType(part.Header.Get("Content-Disposition"))
		if name := cmp.Or(named["filename"], part.FormName()); name != "metadata" {
			code.Files = append(code.Files, SnippetFile{name, string(text)})
		}
	}
	if len(code.Files) == 0 {
		return SnippetCode{}, errors.New("the answer has no files")
	}
	named := slices.IndexFunc(code.Files, func(f SnippetFile) bool { return f.Name == main })
	if named < 0 {
		named = max(slices.IndexFunc(code.Files, func(f SnippetFile) bool { return strings.Contains(f.Code, "export default") }), 0)
	}
	code.Main = code.Files[named].Name
	return code, nil
}

// SaveSnippet writes the code of the snippet called name, making it when there is none, which then waits for a rule.
func (c *Client) SaveSnippet(ctx context.Context, zoneID, name string, code SnippetCode) error {
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	// A buffer takes every write.
	_ = form.WriteField("metadata", string(encode(map[string]string{"main_module": code.Main})))
	for _, f := range code.Files {
		part, _ := form.CreatePart(textproto.MIMEHeader{"Content-Disposition": {multipart.FileContentDisposition("files", f.Name)}, "Content-Type": {"application/javascript+module"}})
		_, _ = io.WriteString(part, f.Code)
	}
	_ = form.Close()
	resp, err := c.session.Do(ctx, http.MethodPut, snippetPath(zoneID, name), nil, form.FormDataContentType(), &body)
	if err != nil {
		return err
	}
	return session.Read(resp, nil)
}

// ErrNameTaken is a new snippet with the name of one the zone has.
var ErrNameTaken = errors.New("the zone has a snippet of this name")

// AddSnippet makes a snippet, and unlike SaveSnippet leaves one that is there alone.
func (c *Client) AddSnippet(ctx context.Context, zoneID, name string, code SnippetCode) error {
	there, err := c.snippetsByName(ctx, zoneID)
	if err != nil {
		return err
	}
	if there[name] != nil {
		return ErrNameTaken
	}
	return c.SaveSnippet(ctx, zoneID, name, code)
}

// EditSnippetRule reads the rule of the snippet called name again, has change edit it and saves the result after the other snippets' rules, or in its place among them when it had one. An error of change saves nothing.
func (c *Client) EditSnippetRule(ctx context.Context, zoneID, name string, change func(*SnippetRule) error) error {
	return c.changeSnippetRules(ctx, zoneID, func(rules []snippetRule) ([]snippetRule, error) {
		i := slices.IndexFunc(rules, func(r snippetRule) bool { return r.snippet() == name })
		if i < 0 {
			i = len(rules)
			rules = append(rules, snippetRule{"snippet_name": encode(name)})
		}
		rule := rules[i].read()
		if err := change(&rule); err != nil {
			return nil, err
		}
		rules[i].write(rule)
		return rules, nil
	})
}

// MoveSnippet has the snippet called name run before the one called before, or last when that is empty.
func (c *Client) MoveSnippet(ctx context.Context, zoneID, name, before string) error {
	return c.changeSnippetRules(ctx, zoneID, func(rules []snippetRule) ([]snippetRule, error) {
		at := func(name string) int {
			return slices.IndexFunc(rules, func(r snippetRule) bool { return r.snippet() == name })
		}
		i := at(name)
		if i < 0 {
			return nil, ErrGone
		}
		moved := rules[i]
		rules = slices.Delete(rules, i, i+1)
		to := len(rules)
		if before != "" {
			if to = at(before); to < 0 {
				return nil, ErrGone
			}
		}
		return slices.Insert(rules, to, moved), nil
	})
}

// DeleteSnippet takes away the rule of the snippet called name, and then the snippet. One that is gone already is no failure.
func (c *Client) DeleteSnippet(ctx context.Context, zoneID, name string) error {
	err := c.changeSnippetRules(ctx, zoneID, func(rules []snippetRule) ([]snippetRule, error) {
		return slices.DeleteFunc(rules, func(r snippetRule) bool { return r.snippet() == name }), nil
	})
	if err != nil {
		return err
	}
	return session.Gone(c.session.JSON(ctx, http.MethodDelete, snippetPath(zoneID, name), nil, nil, nil))
}
