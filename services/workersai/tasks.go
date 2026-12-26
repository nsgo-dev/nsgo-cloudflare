package workersai

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"mime/multipart"
	"net/http"
	"slices"
	"strconv"
	"strings"
)

// errAnswer is an answer without what its task promises.
var errAnswer = errors.New("the model's answer holds nothing this client can read")

// schemaOf is the model's schema as far as it can be had: a run goes on with the usual fields without it, and reports what is really wrong itself.
func (c *Client) schemaOf(ctx context.Context, model string) Schema {
	s, _ := c.Schema(ctx, model)
	return s
}

// ImageRequest is a picture to make. Models ignore or lack some of the settings; what is zero is left to the model.
type ImageRequest struct {
	Prompt string
	// Without is what the picture must not show.
	Without string
	// Width and Height are in pixels.
	Width, Height int
	// Steps improve the picture and take longer; the schema's Max bounds them.
	Steps int
	// Seed makes the same picture again.
	Seed int
}

// Picture is an image file's bytes.
type Picture struct {
	Data        []byte
	ContentType string
	// Width and Height are in pixels, 0 for a format other than JPEG, PNG and GIF.
	Width, Height int
}

func pictureOf(data []byte) Picture {
	p := Picture{Data: data, ContentType: http.DetectContentType(data)}
	if c, _, err := image.DecodeConfig(bytes.NewReader(data)); err == nil {
		p.Width, p.Height = c.Width, c.Height
	}
	return p
}

// stepsField is the name s gives the number of steps, "" when it takes none.
func (s Schema) stepsField() string {
	if s.Takes("num_steps") {
		return "num_steps"
	}
	if s.mayTake("steps") || s.Takes("multipart") {
		return "steps"
	}
	return ""
}

// Image makes a picture with a text-to-image model.
func (c *Client) Image(ctx context.Context, model string, r ImageRequest) (Picture, error) {
	schema := c.schemaOf(ctx, model)
	fields := map[string]any{"prompt": r.Prompt}
	form := schema.Takes("multipart")
	set := func(name string, value int) {
		if value > 0 && (form || schema.mayTake(name)) {
			fields[name] = value
		}
	}
	set("width", r.Width)
	set("height", r.Height)
	set("seed", r.Seed)
	if name := schema.stepsField(); name != "" {
		set(name, r.Steps)
	}
	if r.Without != "" && schema.Takes("negative_prompt") {
		fields["negative_prompt"] = r.Without
	}
	var out Output
	var err error
	if form {
		out, err = c.runForm(ctx, model, fields)
	} else {
		out, err = c.Run(ctx, model, fields)
	}
	if err != nil {
		return Picture{}, err
	}
	if out.Result == nil {
		if len(out.Data) == 0 {
			return Picture{}, errAnswer
		}
		return pictureOf(out.Data), nil
	}
	var answer struct {
		Image string `json:"image"`
	}
	if err := out.Decode(&answer); err != nil || answer.Image == "" {
		return Picture{}, errAnswer
	}
	if _, encoded, ok := strings.Cut(answer.Image, ";base64,"); ok {
		answer.Image = encoded
	}
	data, err := base64.StdEncoding.DecodeString(answer.Image)
	if err != nil {
		return Picture{}, errAnswer
	}
	return pictureOf(data), nil
}

// runForm sends fields as a multipart form, which is all the FLUX.2 models take.
func (c *Client) runForm(ctx context.Context, model string, fields map[string]any) (Output, error) {
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	for name, value := range fields {
		text, ok := value.(string)
		if !ok {
			text = strconv.Itoa(value.(int))
		}
		if err := w.WriteField(name, text); err != nil {
			return Output{}, err
		}
	}
	if err := w.Close(); err != nil {
		return Output{}, err
	}
	return c.RunBody(ctx, model, w.FormDataContentType(), &body)
}

// Embed returns a vector for each of texts, in their order.
func (c *Client) Embed(ctx context.Context, model string, texts ...string) ([][]float64, error) {
	field := "text"
	if s := c.schemaOf(ctx, model); !s.mayTake("text") && s.Takes("input") {
		field = "input"
	}
	var in any = texts
	if len(texts) == 1 {
		in = texts[0]
	}
	out, err := c.Run(ctx, model, map[string]any{field: in})
	if err != nil {
		return nil, err
	}
	var answer struct {
		Data []json.RawMessage `json:"data"`
	}
	if err := out.Decode(&answer); err != nil {
		return nil, errAnswer
	}
	vectors := make([][]float64, 0, len(answer.Data))
	for _, raw := range answer.Data {
		var vector []float64
		if json.Unmarshal(raw, &vector) != nil {
			var object struct {
				Embedding []float64 `json:"embedding"`
			}
			_ = json.Unmarshal(raw, &object)
			vector = object.Embedding
		}
		if len(vector) == 0 {
			return nil, errAnswer
		}
		vectors = append(vectors, vector)
	}
	if len(vectors) != len(texts) {
		return nil, errAnswer
	}
	return vectors, nil
}

// Translate translates text between languages the model names, such as "en" and "fr". A model whose schema has target_language takes one of its Options as to, and finds the text's language itself.
func (c *Client) Translate(ctx context.Context, model, text, from, to string) (string, error) {
	input := map[string]any{"text": text}
	if c.schemaOf(ctx, model).Takes("target_language") {
		input["target_language"] = to
	} else {
		input["target_lang"] = to
		if from != "" {
			input["source_lang"] = from
		}
	}
	out, err := c.Run(ctx, model, input)
	if err != nil {
		return "", err
	}
	var answer struct {
		Text         string   `json:"translated_text"`
		Translations []string `json:"translations"`
	}
	if err := out.Decode(&answer); err != nil {
		return "", errAnswer
	}
	if answer.Text == "" && len(answer.Translations) > 0 {
		answer.Text = answer.Translations[0]
	}
	if answer.Text == "" {
		return "", errAnswer
	}
	return answer.Text, nil
}

// Label is a class a text or a picture may have, with how sure the model is from 0 to 1.
type Label struct {
	Name  string  `json:"label"`
	Score float64 `json:"score"`
}

// Classify returns the classes of text, the surest first.
func (c *Client) Classify(ctx context.Context, model, text string) ([]Label, error) {
	out, err := c.Run(ctx, model, map[string]any{"text": text})
	return labelsOf(out, err)
}

// labelsOf reads a classification, the surest class first.
func labelsOf(out Output, err error) ([]Label, error) {
	if err != nil {
		return nil, err
	}
	var labels []Label
	if err := out.Decode(&labels); err != nil || len(labels) == 0 {
		return nil, errAnswer
	}
	slices.SortStableFunc(labels, func(a, b Label) int { return cmp.Compare(b.Score, a.Score) })
	return labels, nil
}

// Ranked is a document by its place in what Rank was given, with how well it answers the query: the more, the better.
type Ranked struct {
	Index int     `json:"id"`
	Score float64 `json:"score"`
}

// Rank orders documents by how well they answer query, the best first.
func (c *Client) Rank(ctx context.Context, model, query string, documents []string) ([]Ranked, error) {
	contexts := make([]map[string]string, len(documents))
	for i, d := range documents {
		contexts[i] = map[string]string{"text": d}
	}
	out, err := c.Run(ctx, model, map[string]any{"query": query, "contexts": contexts})
	if err != nil {
		return nil, err
	}
	var answer struct {
		Response []Ranked `json:"response"`
	}
	if err := out.Decode(&answer); err != nil || len(answer.Response) == 0 {
		return nil, errAnswer
	}
	ranked := slices.DeleteFunc(answer.Response, func(r Ranked) bool { return r.Index < 0 || r.Index >= len(documents) })
	slices.SortStableFunc(ranked, func(a, b Ranked) int { return cmp.Compare(b.Score, a.Score) })
	return ranked, nil
}

// Summarize shortens text to at most maxLength tokens, the model's own limit when 0.
func (c *Client) Summarize(ctx context.Context, model, text string, maxLength int) (string, error) {
	input := map[string]any{"input_text": text}
	if maxLength > 0 {
		input["max_length"] = maxLength
	}
	out, err := c.Run(ctx, model, input)
	if err != nil {
		return "", err
	}
	var answer struct {
		Summary string `json:"summary"`
	}
	if err := out.Decode(&answer); err != nil || answer.Summary == "" {
		return "", errAnswer
	}
	return answer.Summary, nil
}

// Transcript is what was said in a recording.
type Transcript struct {
	Text string
	// Language is the one the model heard, such as "en", and VTT its subtitles; empty where the model gives none.
	Language, VTT string
}

// Transcribe writes down what is said in an audio file. contentType is the file's, such as "audio/mpeg"; language, such as "en", helps the models that take a recording within JSON, such as Whisper's, and may be empty; Deepgram's take the file alone, so it is not sent to them.
func (c *Client) Transcribe(ctx context.Context, model string, audio []byte, contentType, language string) (Transcript, error) {
	schema := c.schemaOf(ctx, model)
	var out Output
	var err error
	if schema.audioInJSON() {
		input := map[string]any{"audio": base64.StdEncoding.EncodeToString(audio)}
		if language != "" && schema.Takes("language") {
			input["language"] = language
		}
		out, err = c.Run(ctx, model, input)
	} else {
		// The others take the file itself.
		out, err = c.RunBody(ctx, model, cmp.Or(contentType, "application/octet-stream"), bytes.NewReader(audio))
	}
	if err != nil {
		return Transcript{}, err
	}
	var answer struct {
		Text string `json:"text"`
		VTT  string `json:"vtt"`
		Info struct {
			Language string `json:"language"`
		} `json:"transcription_info"`
		// Deepgram's models answer in its own form.
		Results *struct {
			Channels []struct {
				Alternatives []struct {
					Transcript string `json:"transcript"`
				} `json:"alternatives"`
			} `json:"channels"`
		} `json:"results"`
	}
	if err := out.Decode(&answer); err != nil {
		return Transcript{}, errAnswer
	}
	t := Transcript{Text: strings.TrimSpace(answer.Text), Language: answer.Info.Language, VTT: answer.VTT}
	if answer.Results != nil {
		var channels []string
		for _, channel := range answer.Results.Channels {
			if len(channel.Alternatives) > 0 {
				channels = append(channels, channel.Alternatives[0].Transcript)
			}
		}
		t.Text = strings.Join(channels, "\n\n")
	}
	return t, nil
}
