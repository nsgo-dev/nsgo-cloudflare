package kv

import (
	"bytes"
	"encoding/json"
	"strings"
	"unicode/utf8"

	segjson "github.com/segmentio/encoding/json"
	"github.com/tidwall/gjson"
	"github.com/tidwall/pretty"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
)

// maxText is the longest value the editor takes, past which typing would lag.
const maxText = 1 << 20

// value is a key's value as the page shows it.
type value struct {
	raw []byte
	// text is what the editor starts with: raw with "\n" for its line breaks, or its JSON indented when raw is JSON without a space in it.
	text string
	// binary has no text, and large more than the editor takes.
	binary, large bool
	// compact is whether text is the indented JSON, for bytes to write an edit without spaces again.
	compact bool
}

func valueOf(raw []byte) value {
	v := value{raw: raw, large: len(raw) > maxText, binary: !isText(raw)}
	if v.binary || v.large {
		return v
	}
	v.text = kit.Lines(string(raw))
	var wide bytes.Buffer
	if bytes.Equal(compact(raw), raw) && segjson.Indent(&wide, raw, "", "  ") == nil && !bytes.Equal(wide.Bytes(), raw) {
		v.compact, v.text = true, wide.String()
	}
	return v
}

// isText reports whether raw reads as text: UTF-8 without the control characters only other data has.
func isText(raw []byte) bool {
	return utf8.Valid(raw) && !bytes.ContainsFunc(raw, func(r rune) bool { return r < ' ' && !strings.ContainsRune("\t\n\r\f\x1b", r) })
}

// bytes is what to store for text, which started as v.text.
func (v value) bytes(text string) []byte {
	if text == v.text || v.binary || v.large {
		return v.raw
	}
	if v.compact {
		if small := compact([]byte(text)); small != nil {
			return small
		}
	}
	return []byte(kit.Breaks(string(v.raw), text))
}

// compact is JSON without the spaces between its parts, nil for what is not JSON.
func compact(text []byte) json.RawMessage {
	if !gjson.ValidBytes(text) {
		return nil
	}
	return pretty.Ugly(text)
}

// looksJSON reports whether text is meant as an object or an array, valid or not yet.
func looksJSON(text string) bool {
	text = strings.TrimLeft(text, " \t\r\n")
	return text != "" && (text[0] == '{' || text[0] == '[')
}

// fileName is a name for a key's value as a file: what follows its last slash, without what file systems refuse.
func fileName(key string) string {
	key = strings.TrimRight(key, "/")
	key = key[strings.LastIndexByte(key, '/')+1:]
	key = strings.Trim(strings.Map(func(r rune) rune {
		if r < ' ' || strings.ContainsRune(`\:*?"<>|`, r) {
			return '_'
		}
		return r
	}, key), ". ")
	return kit.FileName(key, "value")
}
