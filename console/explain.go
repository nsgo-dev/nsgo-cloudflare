package console

import (
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
)

// Explain is what the console's pages say of err, for an app's own page to say the same: in the user's language that the credentials were not taken or lack a permission, that Cloudflare asks to wait, that no answer came or that the session is read-only, and what Cloudflare said otherwise. It is empty without an error. Read inside a ContentFunc, it follows the language.
func Explain(cx *core.Scope, err error) string { return kit.Explain(cx, err) }
