package hyperdrive

import "testing"

// TestWide takes a port as an input method writes it.
func TestWide(t *testing.T) {
	if n, ok := whole("５４３２ ", 1, 65535); !ok || n != 5432 {
		t.Errorf("the port reads as %d, %v", n, ok)
	}
	if _, ok := whole("70000", 1, 65535); ok {
		t.Error("a port past the last is taken")
	}
}
