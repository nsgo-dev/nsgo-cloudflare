package tokens

import "testing"

// TestWide takes an address as an input method writes it.
func TestWide(t *testing.T) {
	if r, ok := CleanRange(" １９２．０．２．０／２４ "); !ok || r != "192.0.2.0/24" {
		t.Errorf("the range reads as %q, %v", r, ok)
	}
}
