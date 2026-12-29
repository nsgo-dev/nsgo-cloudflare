// Package workersai lists Cloudflare's Workers AI models and runs them: Client for a program's own use, View for an app's screen with a catalogue and a playground.
package workersai

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	segjson "github.com/segmentio/encoding/json"
	"github.com/tidwall/gjson"

	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Model is a model of the catalogue.
type Model struct {
	ID string
	// Name is what Run takes, such as "@cf/meta/llama-3.3-70b-instruct-fp8-fast".
	Name        string
	Description string
	// Task is what the model does in the catalogue's words, such as "Text Generation". Use says which of this package's methods fits.
	Task    string
	Created time.Time
	// ContextWindow is how many tokens it reads at once, and Dimensions the length of an embedding model's vectors; 0 where the catalogue does not say.
	ContextWindow, Dimensions int
	// Prices are what it costs after the free daily allocation; none where the catalogue does not say.
	Prices []Price
	// FunctionCalling, Reasoning and Vision are what a text model can do. Batch models take queued requests, LoRA ones fine-tunes of the account's, and Realtime ones answer over a WebSocket, some of them over nothing else.
	FunctionCalling, Reasoning, Vision, Batch, LoRA, Realtime bool
	// PaidOnly models need the Workers Paid plan.
	PaidOnly bool
	// Languages is a list for people to read, such as "english, chinese". Info and Terms are web pages.
	Languages, Info, Terms string
}

// Vendor is who made the model as its name says, such as "meta".
func (m Model) Vendor() string {
	parts := strings.Split(m.Name, "/")
	if len(parts) < 3 {
		return ""
	}
	return parts[1]
}

// Short is the model's name without its vendor.
func (m Model) Short() string { return m.Name[strings.LastIndex(m.Name, "/")+1:] }

// Price is what a unit of a model's work costs, such as 0.293 USD "per M input tokens".
type Price struct {
	Unit     string  `json:"unit"`
	Amount   float64 `json:"price"`
	Currency string  `json:"currency"`
}

// Client lists models and runs them for one account. Any goroutine may use it.
type Client struct {
	session *session.Session
	base    string

	mu      sync.Mutex
	schemas map[string]Schema
}

// NewClient returns a client for the account, sending its requests as s.
func NewClient(s *session.Session, accountID string) *Client {
	return &Client{session: s, base: "accounts/" + url.PathEscape(accountID) + "/ai/", schemas: map[string]Schema{}}
}

// rawModel is a model as the API writes it. The SDK leaves the catalogue's items untyped.
type rawModel struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	CreatedAt   string `json:"created_at"`
	Task        struct {
		Name string `json:"name"`
	} `json:"task"`
	Properties []struct {
		ID string `json:"property_id"`
		// Value is a string for most properties, "true" among them, a list for price and an object for reasoning_effort.
		Value json.RawMessage `json:"value"`
	} `json:"properties"`
}

func (r rawModel) model() Model {
	m := Model{ID: r.ID, Name: r.Name, Description: strings.TrimSpace(r.Description), Task: r.Task.Name}
	// The catalogue's times have no zone; an RFC 3339 one is read too, should that change.
	for _, layout := range []string{"2006-01-02 15:04:05.999999999", time.RFC3339} {
		if t, err := time.Parse(layout, r.CreatedAt); err == nil {
			m.Created = t
			break
		}
	}
	for _, p := range r.Properties {
		if p.ID == "price" {
			_ = segjson.Unmarshal(p.Value, &m.Prices)
			continue
		}
		text := scalar(p.Value)
		on := text == "true"
		number, _ := strconv.Atoi(text)
		switch p.ID {
		case "context_window":
			m.ContextWindow = number
		case "max_input_tokens":
			m.ContextWindow = cmp.Or(m.ContextWindow, number)
		case "output_dimensions":
			m.Dimensions = number
		case "function_calling":
			m.FunctionCalling = on
		case "reasoning":
			m.Reasoning = on
		case "vision":
			m.Vision = on
		case "async_queue":
			m.Batch = on
		case "lora":
			m.LoRA = on
		case "realtime":
			m.Realtime = on
		case "require_workers_paid":
			m.PaidOnly = on
		case "languages":
			m.Languages = text
		case "info":
			m.Info = text
		case "terms":
			m.Terms = text
		}
	}
	return m
}

// scalar is a JSON string, number or boolean as text, and "" for anything else.
func scalar(raw json.RawMessage) string {
	switch r := gjson.ParseBytes(raw); r.Type {
	case gjson.String:
		return r.Str
	case gjson.Number:
		return r.Raw
	case gjson.True:
		return "true"
	case gjson.False:
		return "false"
	}
	return ""
}

// modelsPage is how many models Models asks for at once.
const modelsPage = 100

// Models returns every model that is not deprecated, newest first.
func (c *Client) Models(ctx context.Context) ([]Model, error) {
	list, seen := []Model{}, map[string]bool{}
	for page := 1; ; page++ {
		var raw []rawModel
		q := url.Values{"page": {strconv.Itoa(page)}, "per_page": {strconv.Itoa(modelsPage)}}
		if err := c.session.JSON(ctx, http.MethodGet, c.base+"models/search", q, nil, &raw); err != nil {
			return nil, err
		}
		fresh := false
		for _, r := range raw {
			if !seen[r.ID] {
				seen[r.ID], fresh = true, true
				list = append(list, r.model())
			}
		}
		// The API may hold per_page to less than was asked, so only a page with nothing new is known to be past the last.
		if !fresh {
			break
		}
	}
	slices.SortStableFunc(list, func(a, b Model) int { return cmp.Or(b.Created.Compare(a.Created), strings.Compare(a.Name, b.Name)) })
	return list, nil
}

// Output is what a model answered. Most answer JSON, which Decode reads; some pictures and all speech come as bytes of ContentType in Data.
type Output struct {
	// Result is the JSON of the answer without the API's envelope, nil for bytes.
	Result      json.RawMessage
	Data        []byte
	ContentType string
}

// Decode reads the JSON answer into v.
func (o Output) Decode(v any) error {
	if o.Result == nil {
		return fmt.Errorf("the model answered %s, not JSON", cmp.Or(o.ContentType, "nothing"))
	}
	return segjson.Unmarshal(o.Result, v)
}

// Run runs model on input, which becomes the JSON the model's page in Cloudflare's documentation describes, such as map[string]any{"prompt": "…"}. The other methods write that JSON for the usual tasks.
func (c *Client) Run(ctx context.Context, model string, input any) (Output, error) {
	data, err := segjson.Marshal(input)
	if err != nil {
		return Output{}, err
	}
	return c.RunBody(ctx, model, "application/json", bytes.NewReader(data))
}

// RunBody is Run with a body of contentType, for the models that take a file's bytes or a multipart form.
func (c *Client) RunBody(ctx context.Context, model, contentType string, body io.Reader) (Output, error) {
	resp, err := c.post(ctx, model, contentType, body)
	if err != nil {
		return Output{}, err
	}
	return readOutput(resp)
}

func (c *Client) post(ctx context.Context, model, contentType string, body io.Reader) (*http.Response, error) {
	return c.session.Do(ctx, http.MethodPost, c.base+"run/"+escapeName(model), nil, contentType, body)
}

// escapeName escapes a model's name for a path. Its slashes are the path's own: the API's route is /ai/run/@cf/meta/…, so only what lies between them is escaped.
func escapeName(model string) string {
	parts := strings.Split(model, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return strings.Join(parts, "/")
}

func readOutput(resp *http.Response) (Output, error) {
	contentType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	// No model answers with a web page, which a network in between does, and Read says so.
	if contentType != "application/json" && contentType != "text/html" {
		defer resp.Body.Close()
		data, err := io.ReadAll(resp.Body)
		if err != nil {
			return Output{}, fmt.Errorf("reading the model's answer: %w", err)
		}
		return Output{Data: data, ContentType: contentType}, nil
	}
	var data json.RawMessage
	if err := session.Read(resp, &data); err != nil {
		return Output{}, err
	}
	var envelope struct {
		Result json.RawMessage `json:"result"`
	}
	if _, err := segjson.Parse(data, &envelope, segjson.DontCopyRawMessage); err != nil {
		return Output{}, fmt.Errorf("reading the model's answer: %w", err)
	}
	if envelope.Result == nil {
		envelope.Result = data
	}
	return Output{Result: envelope.Result, ContentType: contentType}, nil
}
