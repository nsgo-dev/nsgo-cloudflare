package kit

import "testing"

func TestBreaks(t *testing.T) {
	for _, c := range []struct{ was, typed, want string }{
		{"a\nb", "a\nc", "a\nc"},
		{"a\r\nb\r\n", "a\nb\n", "a\r\nb\r\n"},
		{"a\r\nb\r\n", "a\nx\ny\n", "a\r\nx\r\ny\r\n"},
		{"a\r\nb\nc\rd", "a\nb\nC\nd", "a\r\nb\nC\rd"},
		{"a\nb\r\nc", "a\nb\nc\nd", "a\nb\r\nc\nd"},
		{"a\rb", "a\nb\nc", "a\rb\rc"},
		{"a\r\n\r\nb", "a\nb", "a\r\nb"},
		{"\r\n", "", ""},
		{"", "x\n", "x\n"},
		{"é\r\nü", "è\nü", "è\r\nü"},
	} {
		if got := Breaks(c.was, c.typed); got != c.want {
			t.Errorf("Breaks(%q, %q) = %q, not %q", c.was, c.typed, got, c.want)
		}
	}
}
