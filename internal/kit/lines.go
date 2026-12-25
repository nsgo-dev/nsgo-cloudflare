package kit

import "strings"

// Lines is s with "\n" for every line break, which is how a text field hands back what it was given.
func Lines(s string) string {
	if !strings.Contains(s, "\r") {
		return s
	}
	return strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
}

// Breaks is typed, which a field began as Lines(was), with the line breaks was had: those before and after the edit stay as they are, and those within it become as the first of was.
func Breaks(was, typed string) string {
	at := strings.IndexByte(was, '\r')
	if at < 0 {
		return typed
	}
	// A break of was begins at each "\n" of plain, and offsets maps plain's bytes to was's.
	plain := Lines(was)
	offsets := make([]int, 0, len(plain)+1)
	for i := 0; i < len(was); i++ {
		offsets = append(offsets, i)
		if was[i] == '\r' && i+1 < len(was) && was[i+1] == '\n' {
			i++
		}
	}
	offsets = append(offsets, len(was))
	start := 0
	for start < len(plain) && start < len(typed) && plain[start] == typed[start] {
		start++
	}
	end := 0
	for end < len(plain)-start && end < len(typed)-start && plain[len(plain)-1-end] == typed[len(typed)-1-end] {
		end++
	}
	first := "\r"
	if nl := strings.IndexByte(was, '\n'); nl >= 0 && nl < at {
		first = "\n"
	} else if nl == at+1 {
		first = "\r\n"
	}
	return was[:offsets[start]] + strings.ReplaceAll(typed[start:len(typed)-end], "\n", first) + was[offsets[len(plain)-end]:]
}
