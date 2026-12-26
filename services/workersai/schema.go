package workersai

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"

	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Schema is what a model takes and answers. The zero value knows nothing, as for the models that publish none.
type Schema struct {
	// Input and Output are JSON Schemas.
	Input, Output json.RawMessage
	// Fields are the input's own fields by name, from all the forms it may take.
	Fields map[string]Field
}

// Field is a field of a model's input.
type Field struct {
	// Types are the JSON types it may have, such as "string".
	Types []string
	// Options are the only values it takes, when it lists them.
	Options []string
	// Default is the value it has when left out, as text, and Max its largest, 0 when none is given.
	Default string
	Max     float64
}

// Known reports whether the model publishes what it takes.
func (s Schema) Known() bool { return len(s.Fields) > 0 }

// Takes reports whether the input has a field of that name.
func (s Schema) Takes(name string) bool { _, ok := s.Fields[name]; return ok }

// audioInJSON reports whether a speech model takes a recording as text in its JSON input, beside the other fields. The rest take the file itself, and with it nothing else.
func (s Schema) audioInJSON() bool { return slices.Contains(s.Fields["audio"].Types, "string") }

// mayTake is Takes, giving a model that publishes nothing the benefit of the doubt.
func (s Schema) mayTake(name string) bool { return !s.Known() || s.Takes(name) }

// node is as much of a JSON Schema as Fields needs.
type node struct {
	Type       json.RawMessage `json:"type"`
	Properties map[string]node `json:"properties"`
	OneOf      []node          `json:"oneOf"`
	AnyOf      []node          `json:"anyOf"`
	Enum       []any           `json:"enum"`
	Default    json.RawMessage `json:"default"`
	Maximum    float64         `json:"maximum"`
}

// types are n's types and its alternatives'.
func (n node) types() []string {
	var out []string
	if one := scalar(n.Type); one != "" {
		out = append(out, one)
	} else {
		_ = json.Unmarshal(n.Type, &out)
	}
	for _, alternative := range append(slices.Clone(n.OneOf), n.AnyOf...) {
		out = append(out, alternative.types()...)
	}
	return out
}

func (n node) collect(into map[string]Field) {
	for name, p := range n.Properties {
		f := into[name]
		for _, t := range p.types() {
			if !slices.Contains(f.Types, t) {
				f.Types = append(f.Types, t)
			}
		}
		for _, o := range p.Enum {
			if s, ok := o.(string); ok && !slices.Contains(f.Options, s) {
				f.Options = append(f.Options, s)
			}
		}
		if f.Default == "" {
			f.Default = scalar(p.Default)
		}
		f.Max = max(f.Max, p.Maximum)
		into[name] = f
	}
	for _, alternative := range append(slices.Clone(n.OneOf), n.AnyOf...) {
		alternative.collect(into)
	}
}

// Schema returns what model takes and answers, asking only once for each model.
func (c *Client) Schema(ctx context.Context, model string) (Schema, error) {
	c.mu.Lock()
	s, ok := c.schemas[model]
	c.mu.Unlock()
	if ok {
		return s, nil
	}
	// The SDK's type for this answer drops the fields themselves.
	var raw struct {
		Input  json.RawMessage `json:"input"`
		Output json.RawMessage `json:"output"`
	}
	err := c.session.JSON(ctx, http.MethodGet, c.base+"models/schema", url.Values{"model": {model}}, nil, &raw)
	// A model without a schema is refused as unknown, which is not a failure: it runs all the same.
	if e, ok := session.AsAPIError(err); ok && session.KindOf(err) != session.KindSignedOut && (e.Status == http.StatusNotFound || e.Status == http.StatusBadRequest) {
		err = nil
	}
	if err != nil {
		return Schema{}, err
	}
	s = Schema{Input: raw.Input, Output: raw.Output, Fields: map[string]Field{}}
	var input node
	// A keyword of an unexpected type leaves the rest readable.
	_ = json.Unmarshal(raw.Input, &input)
	input.collect(s.Fields)
	c.mu.Lock()
	c.schemas[model] = s
	c.mu.Unlock()
	return s, nil
}

// Use is which of Client's methods a model is for.
type Use uint8

const (
	// UseOther is for Run alone: each such model has an input of its own.
	UseOther Use = iota
	// UseChat is for Chat.
	UseChat
	// UseImage is for Image.
	UseImage
	// UseEmbed is for Embed.
	UseEmbed
	// UseTranslate is for Translate.
	UseTranslate
	// UseClassify is for Classify.
	UseClassify
	// UseRank is for Rank.
	UseRank
	// UseSummarize is for Summarize.
	UseSummarize
	// UseTranscribe is for Transcribe.
	UseTranscribe
	// UseSpeak is for Speak.
	UseSpeak
	// UseClassifyPicture is for ClassifyPicture.
	UseClassifyPicture
	// UseLook is for Look.
	UseLook
)

// UseOf returns which method m is for, from its task and what it takes: some models of a task have an input unlike the others', such as decision models among the text ones.
func UseOf(m Model, s Schema) Use {
	// Some of the realtime models take a plain request too, which their schema then says.
	if m.Realtime && !s.Known() {
		return UseOther
	}
	switch m.Task {
	case "Text Generation":
		if s.mayTake("messages") {
			return UseChat
		}
	case "Text-to-Image":
		if s.mayTake("prompt") || s.Takes("multipart") {
			return UseImage
		}
	case "Text Embeddings", "Multimodal Embeddings":
		if s.mayTake("text") || s.Takes("input") {
			return UseEmbed
		}
	case "Translation":
		if s.mayTake("text") {
			return UseTranslate
		}
	case "Text Classification":
		if s.Takes("contexts") {
			return UseRank
		}
		if s.mayTake("text") {
			return UseClassify
		}
	case "Summarization":
		if s.mayTake("input_text") {
			return UseSummarize
		}
	case "Automatic Speech Recognition":
		if s.mayTake("audio") {
			return UseTranscribe
		}
	case "Text-to-Speech":
		if s.mayTake("text") {
			return UseSpeak
		}
	case "Image Classification":
		if s.mayTake("image") {
			return UseClassifyPicture
		}
	case "Image-to-Text":
		// Models with one skill alone take the picture's bytes one by one, which none in the catalogue does any more.
		if s.Takes("image") && s.Takes("task") {
			return UseLook
		}
	}
	return UseOther
}
