package workers

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"slices"
	"strings"
	"unicode/utf8"

	cloudflare "github.com/cloudflare/cloudflare-go/v7"
	cfworkers "github.com/cloudflare/cloudflare-go/v7/workers"
)

// Module is a file of a script's code.
type Module struct {
	// Name is its path as uploaded, such as "lib/auth.js".
	Name        string
	ContentType string
	// Main marks the one the script starts in.
	Main    bool
	Content []byte
}

// IsText reports whether the module can be read, unlike WebAssembly or data.
func (m Module) IsText() bool {
	return !strings.HasPrefix(m.ContentType, "application/wasm") && utf8.Valid(m.Content) && !slices.Contains(m.Content, 0)
}

// maxSource bounds the code Source reads, well past the largest script Cloudflare takes.
const maxSource = 128 << 20

// Source returns the code of the script as uploaded, so bundled when a tool did that: its modules, the main one first. A script of static assets alone has none.
func (c *Client) Source(ctx context.Context, accountID, script string) ([]Module, error) {
	resp, err := c.scripts.Content.Get(ctx, script, cfworkers.ScriptContentGetParams{AccountID: cloudflare.F(accountID)})
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body := &io.LimitedReader{R: resp.Body, N: maxSource}
	modules, err := parseSource(resp.Header.Get("Content-Type"), resp.Header.Get("cf-entrypoint"), body)
	if body.N <= 0 {
		return nil, errors.New("the script's code is too large")
	}
	if err != nil {
		return nil, fmt.Errorf("reading the script's code: %w", err)
	}
	return modules, nil
}

// parseSource reads modules out of a form with a part each, whose main one is named entry, or the single file of a script in the older service worker syntax.
func parseSource(contentType, entry string, body io.Reader) ([]Module, error) {
	mediaType, params, err := mime.ParseMediaType(contentType)
	if err != nil || !strings.HasPrefix(mediaType, "multipart/") {
		content, err := io.ReadAll(body)
		if err != nil || len(content) == 0 {
			return nil, err
		}
		return []Module{{Name: cmp.Or(entry, "index.js"), ContentType: contentType, Main: true, Content: content}}, nil
	}
	var modules []Module
	form := multipart.NewReader(body, params["boundary"])
	for {
		part, err := form.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		content, err := io.ReadAll(part)
		if err != nil {
			return nil, err
		}
		// FormName is the whole path, where FileName would leave its last element.
		modules = append(modules, Module{Name: cmp.Or(part.FormName(), part.FileName()), ContentType: part.Header.Get("Content-Type"), Content: content})
	}
	if len(modules) == 0 {
		return nil, nil
	}
	main := max(slices.IndexFunc(modules, func(m Module) bool { return m.Name == entry }), 0)
	first := modules[main]
	first.Main = true
	modules = slices.Insert(slices.Delete(modules, main, main+1), 0, first)
	slices.SortFunc(modules[1:], func(a, b Module) int { return strings.Compare(a.Name, b.Name) })
	return modules, nil
}
