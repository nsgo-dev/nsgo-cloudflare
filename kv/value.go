package kv

import (
	"bytes"
	"encoding/json"
	"strings"
	"unicode/utf8"
)

// maxText is the longest value the editor takes, past which typing would lag.
const maxText = 1 << 20

// value is a key's value as the page shows it.
type value struct {
	raw []byte
	// text is what the editor starts with: raw, or its JSON indented when raw is JSON without a space in it.
	text string
	// binary has no text, and large more than the editor takes.
	binary, large bool
	// compact and crlf say how raw differs from text, for bytes to write an edit the same way.
	compact, crlf bool
}

func valueOf(raw []byte) value {
	v := value{raw: raw, large: len(raw) > maxText, binary: !isText(raw)}
	if v.binary || v.large {
		return v
	}
	v.text = string(raw)
	if n := strings.Count(v.text, "\r\n"); n > 0 && n == strings.Count(v.text, "\n") {
		v.crlf = true
		v.text = strings.ReplaceAll(v.text, "\r\n", "\n")
	}
	var wide bytes.Buffer
	if bytes.Equal(compact(raw), raw) && json.Indent(&wide, raw, "", "  ") == nil && !bytes.Equal(wide.Bytes(), raw) {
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
	if v.crlf {
		text = strings.ReplaceAll(text, "\n", "\r\n")
	}
	return []byte(text)
}

// compact is JSON without the spaces between its parts, nil for what is not JSON.
func compact(text []byte) json.RawMessage {
	var small bytes.Buffer
	if json.Compact(&small, text) != nil {
		return nil
	}
	return small.Bytes()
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
	if key == "" {
		return "value"
	}
	return key
}
