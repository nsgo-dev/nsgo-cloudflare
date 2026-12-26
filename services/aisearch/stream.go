package aisearch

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
	"net/http"
	"strings"
)

// Message is a turn of a conversation, whose Role is "system", "user" or "assistant".
type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// Piece is a part of an answer as it comes.
type Piece struct {
	// Chunks are what the answer is written from. They come once, before the text.
	Chunks []Chunk
	// Text continues the answer.
	Text string
	// Cut is an answer that ran into the model's limit on its length.
	Cut bool
}

// ErrCutOff ends an answer whose connection closed before the model said it was done. What came before it is worth keeping.
var ErrCutOff = errors.New("the answer was cut off")

// Chat has the instance's model answer the last of messages, which is the user's, from what the instance finds for it, and yields the answer as it is written. An error comes last. Leaving the loop, or canceling ctx, stops the model.
func (c *Client) Chat(ctx context.Context, accountID string, r Ref, messages []Message) iter.Seq2[Piece, error] {
	return func(yield func(Piece, error) bool) {
		body, err := json.Marshal(map[string]any{"messages": messages, "stream": true})
		if err != nil {
			yield(Piece{}, err)
			return
		}
		resp, err := c.session.Do(ctx, http.MethodPost, path(accountID, r)+"/chat/completions", nil, "application/json", bytes.NewReader(body))
		if err != nil {
			yield(Piece{}, err)
			return
		}
		defer resp.Body.Close()
		if t, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type")); t == "text/event-stream" {
			readEvents(ctx, resp.Body, yield)
			return
		}
		whole, err := io.ReadAll(resp.Body)
		if err != nil {
			yield(Piece{}, cmp.Or(ctx.Err(), err))
			return
		}
		piece, _, err := pieceOf("", string(whole))
		yield(piece, err)
	}
}

// readEvents yields the pieces of a server-sent event stream.
func readEvents(ctx context.Context, r io.Reader, yield func(Piece, error) bool) {
	lines := bufio.NewReader(r)
	name, finished := "", false
	var data []string
	for {
		line, err := lines.ReadString('\n')
		line = strings.TrimRight(line, "\r\n")
		if value, ok := strings.CutPrefix(line, "data:"); ok {
			data = append(data, strings.TrimPrefix(value, " "))
		} else if value, ok := strings.CutPrefix(line, "event:"); ok {
			name = strings.TrimSpace(value)
		}
		// A blank line ends an event; so does the end.
		if (line == "" || err != nil) && len(data) > 0 {
			text := strings.Join(data, "\n")
			if text == "[DONE]" {
				return
			}
			piece, last, refused := pieceOf(name, text)
			if finished = finished || last; !yield(piece, refused) || refused != nil {
				return
			}
			name, data = "", nil
		}
		switch {
		case err == nil:
			continue
		case ctx.Err() != nil:
			yield(Piece{}, ctx.Err())
		case !errors.Is(err, io.EOF):
			yield(Piece{}, fmt.Errorf("%w: %w", ErrCutOff, err))
		case !finished:
			yield(Piece{}, ErrCutOff)
		}
		return
	}
}

// pieceOf reads an event, or a whole answer, whose choices hold a message in place of a delta. last reports the end of the text. The error is one that data tells of, since the status was already sent when it happened.
func pieceOf(event, data string) (piece Piece, last bool, err error) {
	if event == "chunks" {
		var found []chunkWire
		if json.Unmarshal([]byte(data), &found) == nil {
			piece.Chunks = chunksOf(found)
		}
		return piece, false, nil
	}
	type message struct {
		Content string `json:"content"`
	}
	type reason struct {
		Message string `json:"message"`
	}
	var a struct {
		Chunks  []chunkWire `json:"chunks"`
		Choices []struct {
			Delta   message `json:"delta"`
			Message message `json:"message"`
			Finish  string  `json:"finish_reason"`
		} `json:"choices"`
		Error  json.RawMessage `json:"error"`
		Errors []reason        `json:"errors"`
	}
	if json.Unmarshal([]byte(data), &a) != nil {
		return piece, false, nil
	}
	if len(a.Errors) > 0 && a.Errors[0].Message != "" {
		return piece, false, errors.New(a.Errors[0].Message)
	}
	if len(a.Error) > 0 && string(a.Error) != "null" {
		var one reason
		var text string
		_ = json.Unmarshal(a.Error, &one)
		_ = json.Unmarshal(a.Error, &text)
		return piece, false, errors.New(cmp.Or(one.Message, text, string(a.Error)))
	}
	if len(a.Chunks) > 0 {
		piece.Chunks = chunksOf(a.Chunks)
	}
	if len(a.Choices) > 0 {
		c := a.Choices[0]
		piece.Text, piece.Cut, last = cmp.Or(c.Delta.Content, c.Message.Content), c.Finish == "length", c.Finish != ""
	}
	return piece, last, nil
}
