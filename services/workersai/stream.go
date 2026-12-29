package workersai

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"mime"
	"strings"

	segjson "github.com/segmentio/encoding/json"
	"github.com/tidwall/gjson"
)

// Chunk is a piece of a text model's answer.
type Chunk struct {
	// Text continues the answer, and Reasoning what the model thinks before it. Most chunks have one of them.
	Text, Reasoning string
	// Usage counts the request's tokens, in the last chunks of most models.
	Usage *Usage
	// Finish is why the answer ends, once it does and the model says so: "stop", or "length" when it ran into the limit on its tokens.
	Finish string
	// Raw is the chunk as the model sent it, for what the other fields leave out, such as tool calls.
	Raw json.RawMessage
}

// Usage counts tokens.
type Usage struct {
	Prompt     int `json:"prompt_tokens"`
	Completion int `json:"completion_tokens"`
	Total      int `json:"total_tokens"`
}

// Message is a turn of a conversation, whose Role is "system", "user" or "assistant".
type Message struct {
	Role    string
	Content string
	// Pictures go with a user's turn to a model with Vision, as PNG or JPEG files.
	Pictures []Picture
}

// ChatRequest is a conversation for a text model to continue.
type ChatRequest struct {
	Messages []Message
	// Temperature makes answers more varied as it grows, up to 5 or 2 as the model's schema says; nil leaves it to the model.
	Temperature *float64
	// MaxTokens limits the answer. The model's own limit when 0 is often only 256.
	MaxTokens int
}

// Chat continues a conversation, as Stream does.
func (c *Client) Chat(ctx context.Context, model string, r ChatRequest) iter.Seq2[Chunk, error] {
	input := map[string]any{"messages": r.Messages}
	if r.Temperature != nil {
		input["temperature"] = *r.Temperature
	}
	if r.MaxTokens > 0 {
		input["max_tokens"] = r.MaxTokens
	}
	return c.Stream(ctx, model, input)
}

// ErrCutOff ends a stream whose connection closed before the model said it was done. What came before it is worth keeping.
var ErrCutOff = errors.New("the answer was cut off")

// Stream runs a text model on input, as Run, and yields its answer as it is written, whichever of the two forms the model streams in. An error comes last. Leaving the loop, or canceling ctx, stops the model. A model that cannot stream yields its whole answer as one chunk.
func (c *Client) Stream(ctx context.Context, model string, input any) iter.Seq2[Chunk, error] {
	return func(yield func(Chunk, error) bool) {
		body, whole, err := streamBodies(input)
		if err != nil {
			yield(Chunk{}, err)
			return
		}
		resp, err := c.post(ctx, model, "application/json", bytes.NewReader(body))
		if err != nil {
			yield(Chunk{}, err)
			return
		}
		if t, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type")); t == "text/event-stream" {
			defer resp.Body.Close()
			readEvents(ctx, resp.Body, yield)
			return
		}
		out, err := readOutput(resp)
		if err != nil {
			yield(Chunk{}, err)
			return
		}
		chunk := chunkOf(out.Result)
		if chunk.Text == "" && chunk.Reasoning == "" {
			// Some models answer stream with an empty result, and a request without it with the text.
			if out, err = c.RunBody(ctx, model, "application/json", bytes.NewReader(whole)); err != nil {
				yield(Chunk{}, err)
				return
			}
			chunk = chunkOf(out.Result)
		}
		yield(chunk, nil)
	}
}

// streamBodies is input as JSON that asks for a stream, and that does not.
func streamBodies(input any) (stream, whole []byte, err error) {
	data, err := segjson.Marshal(input)
	if err != nil {
		return nil, nil, err
	}
	fields := map[string]json.RawMessage{}
	if err := segjson.Unmarshal(data, &fields); err != nil {
		return nil, nil, fmt.Errorf("a model's input is an object: %w", err)
	}
	delete(fields, "stream")
	if whole, err = segjson.Marshal(fields); err != nil {
		return nil, nil, err
	}
	fields["stream"] = json.RawMessage("true")
	stream, err = segjson.Marshal(fields)
	return stream, whole, err
}

// readEvents yields the chunks of a server-sent event stream.
func readEvents(ctx context.Context, r io.Reader, yield func(Chunk, error) bool) {
	lines := bufio.NewReader(r)
	var data []string
	finished := false
	for {
		line, err := lines.ReadString('\n')
		ended := err != nil
		line = strings.TrimRight(line, "\r\n")
		if value, ok := strings.CutPrefix(line, "data:"); ok {
			data = append(data, strings.TrimPrefix(value, " "))
		}
		// A blank line ends an event; so does the end, which not every model precedes with one.
		if (line == "" || ended) && len(data) > 0 {
			event := strings.Join(data, "\n")
			data = nil
			if event == "[DONE]" {
				return
			}
			if refused := refusal(event); refused != nil {
				yield(Chunk{}, refused)
				return
			}
			chunk := chunkOf(json.RawMessage(event))
			finished = finished || chunk.Finish != ""
			if gjson.Valid(event) && !yield(chunk, nil) {
				return
			}
		}
		if !ended {
			continue
		}
		switch {
		case ctx.Err() != nil:
			yield(Chunk{}, ctx.Err())
		case !errors.Is(err, io.EOF):
			yield(Chunk{}, fmt.Errorf("%w: %w", ErrCutOff, err))
		case !finished:
			yield(Chunk{}, ErrCutOff)
		}
		return
	}
}

// refusal is the error an event tells of, since the status was already sent when it happened.
func refusal(event string) error {
	var e struct {
		Error  json.RawMessage `json:"error"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if segjson.Unmarshal([]byte(event), &e) != nil {
		return nil
	}
	if len(e.Errors) > 0 && e.Errors[0].Message != "" {
		return errors.New(e.Errors[0].Message)
	}
	var object struct {
		Message string `json:"message"`
	}
	_ = segjson.Unmarshal(e.Error, &object)
	if text := cmp.Or(object.Message, scalar(e.Error)); text != "" {
		return errors.New(text)
	}
	return nil
}

// chunkOf reads a chunk or a whole answer. Cloudflare's own form has the text in response; the other is OpenAI's, whose choices hold a delta while streaming and a message otherwise.
func chunkOf(raw json.RawMessage) Chunk {
	type message struct {
		Content          json.RawMessage `json:"content"`
		ReasoningContent string          `json:"reasoning_content"`
		Reasoning        string          `json:"reasoning"`
	}
	var a struct {
		Response json.RawMessage `json:"response"`
		Choices  []struct {
			Delta   message `json:"delta"`
			Message message `json:"message"`
			Text    string  `json:"text"`
			Finish  string  `json:"finish_reason"`
		} `json:"choices"`
		Usage  *Usage `json:"usage"`
		Finish string `json:"finish_reason"`
	}
	chunk := Chunk{Raw: raw}
	if segjson.Unmarshal(raw, &a) != nil {
		return chunk
	}
	chunk.Usage, chunk.Finish, chunk.Text = a.Usage, a.Finish, textOf(a.Response)
	if len(a.Choices) > 0 {
		c := a.Choices[0]
		chunk.Text += cmp.Or(textOf(c.Delta.Content), textOf(c.Message.Content), c.Text)
		chunk.Reasoning = cmp.Or(c.Delta.ReasoningContent, c.Delta.Reasoning, c.Message.ReasoningContent, c.Message.Reasoning)
		chunk.Finish = cmp.Or(c.Finish, chunk.Finish)
	}
	return chunk
}

// textOf is a response's text: a string, a token that looks like a number and so came as one, or what a model asked for JSON answers with.
func textOf(raw json.RawMessage) string {
	switch r := gjson.ParseBytes(raw); r.Type {
	case gjson.Null:
		return ""
	case gjson.String:
		return r.Str
	case gjson.JSON:
		return r.Raw
	case gjson.Number:
		return r.Raw
	case gjson.True:
		return "true"
	case gjson.False:
		return "false"
	}
	return ""
}
