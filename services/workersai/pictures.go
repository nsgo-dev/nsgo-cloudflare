package workersai

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
)

// dataURI is p as an address that holds the file itself, which is how a model's JSON input takes a picture.
func (p Picture) dataURI() string {
	return "data:" + cmp.Or(p.ContentType, http.DetectContentType(p.Data)) + ";base64," + base64.StdEncoding.EncodeToString(p.Data)
}

// MarshalJSON writes m as the text models read it: the pictures as parts beside the text, or the text alone, which is all that models without vision take.
func (m Message) MarshalJSON() ([]byte, error) {
	type part struct {
		Type  string            `json:"type"`
		Text  string            `json:"text,omitempty"`
		Image map[string]string `json:"image_url,omitempty"`
	}
	message := struct {
		Role    string `json:"role"`
		Content any    `json:"content"`
	}{m.Role, m.Content}
	if len(m.Pictures) > 0 {
		var parts []part
		if m.Content != "" {
			parts = append(parts, part{Type: "text", Text: m.Content})
		}
		for _, p := range m.Pictures {
			parts = append(parts, part{Type: "image_url", Image: map[string]string{"url": p.dataURI()}})
		}
		message.Content = parts
	}
	return json.Marshal(message)
}

// Speech is an audio file's bytes.
type Speech struct {
	Data []byte
	// ContentType is the file's, "audio/mpeg" for most models.
	ContentType string
}

// Speak reads text aloud in voice, one of the Options of the field "speaker" of the model's schema, or its Default when empty.
func (c *Client) Speak(ctx context.Context, model, text, voice string) (Speech, error) {
	input := map[string]any{"text": text}
	if voice != "" {
		input["speaker"] = voice
	}
	out, err := c.Run(ctx, model, input)
	if err != nil {
		return Speech{}, err
	}
	if len(out.Data) == 0 {
		return Speech{}, errAnswer
	}
	s := Speech{Data: out.Data, ContentType: out.ContentType}
	if !strings.HasPrefix(s.ContentType, "audio/") {
		// The schemas promise MP3, whatever a network in between made of the type.
		s.ContentType = "audio/mpeg"
	}
	return s, nil
}

// ClassifyPicture returns what an image classification model takes picture for, the surest first.
func (c *Client) ClassifyPicture(ctx context.Context, model string, picture Picture) ([]Label, error) {
	out, err := c.RunBody(ctx, model, "application/octet-stream", bytes.NewReader(picture.Data))
	return labelsOf(out, err)
}

// LookTask is what an image-to-text model does with a picture.
type LookTask string

const (
	// LookAsk answers the question in Text, and LookDescribe describes the picture.
	LookAsk      LookTask = "query"
	LookDescribe LookTask = "caption"
	// LookFind finds every one of what Text names, such as "person wearing a red shirt", as boxes, and LookPoint as points.
	LookFind  LookTask = "detect"
	LookPoint LookTask = "point"
)

// LookRequest is a picture for an image-to-text model.
type LookRequest struct {
	Task    LookTask
	Picture Picture
	Text    string
}

// Look is what an image-to-text model saw.
type Look struct {
	// Text is the answer or the description, and Reasoning what the model thought before it.
	Text, Reasoning string
	Boxes           []Box
	Points          []Point
	Usage           Usage
}

// Box is a part of a picture, and Point a place in it, as fractions of its width and height from the top left.
type Box struct{ Left, Top, Right, Bottom float64 }

// Point is described at Box.
type Point struct{ X, Y float64 }

// Look has an image-to-text model look at a picture.
func (c *Client) Look(ctx context.Context, model string, r LookRequest) (Look, error) {
	input := map[string]any{"task": r.Task, "image": r.Picture.dataURI()}
	if r.Text != "" {
		switch r.Task {
		case LookAsk:
			input["question"] = r.Text
		case LookFind, LookPoint:
			input["target"] = r.Text
		}
	}
	out, err := c.Run(ctx, model, input)
	if err != nil {
		return Look{}, err
	}
	var answer struct {
		Answer    string `json:"answer"`
		Caption   string `json:"caption"`
		Reasoning struct {
			Text string `json:"text"`
		} `json:"reasoning"`
		Points []struct{ X, Y float64 } `json:"points"`
		// Objects are nil for a model that did not look for any.
		Objects []struct {
			Left   float64 `json:"x_min"`
			Top    float64 `json:"y_min"`
			Right  float64 `json:"x_max"`
			Bottom float64 `json:"y_max"`
		} `json:"objects"`
		Metrics struct {
			Input  int `json:"input_tokens"`
			Output int `json:"output_tokens"`
		} `json:"metrics"`
	}
	if out.Decode(&answer) != nil {
		return Look{}, errAnswer
	}
	look := Look{Text: strings.TrimSpace(cmp.Or(answer.Answer, answer.Caption)), Reasoning: answer.Reasoning.Text, Usage: Usage{Prompt: answer.Metrics.Input, Completion: answer.Metrics.Output, Total: answer.Metrics.Input + answer.Metrics.Output}}
	switch r.Task {
	case LookFind:
		if answer.Objects == nil {
			return Look{}, errAnswer
		}
	case LookPoint:
		if answer.Points == nil {
			return Look{}, errAnswer
		}
	default:
		if look.Text == "" {
			return Look{}, errAnswer
		}
	}
	// The schema does not say what the numbers count: fractions are never over 1, so greater ones are pixels.
	most := 0.0
	for _, o := range answer.Objects {
		most = max(most, o.Right, o.Bottom)
	}
	for _, p := range answer.Points {
		most = max(most, p.X, p.Y)
	}
	wide, high := 1.0, 1.0
	if most > 1.5 {
		size := pictureOf(r.Picture.Data)
		if size.Width == 0 || size.Height == 0 {
			return Look{}, errAnswer
		}
		wide, high = float64(size.Width), float64(size.Height)
	}
	part := func(v, of float64) float64 { return min(max(v/of, 0), 1) }
	for _, o := range answer.Objects {
		look.Boxes = append(look.Boxes, Box{part(o.Left, wide), part(o.Top, high), part(o.Right, wide), part(o.Bottom, high)})
	}
	for _, p := range answer.Points {
		look.Points = append(look.Points, Point{part(p.X, wide), part(p.Y, high)})
	}
	return look, nil
}
