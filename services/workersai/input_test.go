package workersai

import "testing"

// TestWide takes numbers as an input method writes them, and none that is only close to one.
func TestWide(t *testing.T) {
	for typed, want := range map[string]int{"": 0, " １００ ": 100, "100": 100} {
		if n, ok := whole(typed); !ok || n != want {
			t.Errorf("%q reads as %d, %v", typed, n, ok)
		}
	}
	for _, typed := range []string{"0", "-1", "1.5", "1e3"} {
		if _, ok := whole(typed); ok {
			t.Errorf("%q is taken", typed)
		}
	}
}
