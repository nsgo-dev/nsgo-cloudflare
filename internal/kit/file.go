package kit

import (
	"path"
	"strings"
	"unicode"
	"unicode/utf8"
)

// maxFileName is the longest name FileName gives in bytes: file systems take 255, and a save dialog may add an extension or a number.
const maxFileName = 200

// FileName is name for a file to save, or otherwise when nothing of it is left. Others may have named what is saved: marks that hide what kind of file it is or turn its writing around ("invoice\u202egnp.exe" reads as invoiceexe.png) are gone, and so are the spaces and dots at the end, which Windows drops. What a system does not take in a name, such as a colon, is the caller's or the save dialog's to replace.
func FileName(name, otherwise string) string {
	name = strings.TrimRight(strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) || r == '\u2028' || r == '\u2029' {
			return '_'
		}
		return r
	}, name)), ". ")
	if len(name) > maxFileName {
		ext := path.Ext(name)
		if len(ext) > 16 {
			ext = ""
		}
		end := maxFileName - len(ext)
		for !utf8.RuneStart(name[end]) {
			end--
		}
		name = strings.TrimRight(name[:end], ". ") + ext
	}
	if name == "" {
		return otherwise
	}
	return name
}
