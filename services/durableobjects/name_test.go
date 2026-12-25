package durableobjects

import "testing"

// TestFileName offers a name that reads as it is, whatever the object is called.
func TestFileName(t *testing.T) {
	for name, want := range map[string]string{"lobby": "lobby", "a/b:c": "a_b_c", "..": "object", "invoice\u202egnp.exe": "invoice_gnp.exe"} {
		if got := fileName(Target{Name: name}); got != want {
			t.Errorf("fileName(%q) = %q, not %q", name, got, want)
		}
	}
}
