package zones

import (
	"strconv"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/zones/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Security is a zone's page of what is checked of every visitor and hidden from bots, beside its firewall's rules. It fills what holds it. Under Attack mode is on the overview.
type Security struct {
	Session *session.Session
	ZoneID  string
	// ZoneName and AccountID are for the way to Cloudflare's dashboard: without a name there is none, and without an account the dashboard asks for it.
	ZoneName, AccountID string
	// Back, when set, puts a back button before the title.
	Back func()
}

// challengeTTLs are the times ChallengeTTL takes.
var challengeTTLs = []time.Duration{5 * time.Minute, 15 * time.Minute, 30 * time.Minute, 45 * time.Minute, time.Hour, 2 * time.Hour, 3 * time.Hour, 4 * time.Hour, 8 * time.Hour, 16 * time.Hour, day, 7 * day, 30 * day, 365 * day}

// Render implements core.Node.
func (v Security) Render(cx *core.Scope) core.Node {
	return kit.Root(cx, func(cx *core.Scope) core.Node {
		s := newSettings(cx, NewClient(v.Session), v.ZoneID, BrowserCheck, ChallengeTTL, EmailObfuscation, HotlinkProtection)
		return s.page(cx, locales.Security(cx), "security", kit.DashSecurity.In(v.AccountID, v.ZoneName), v.Back, nil, func(cx *core.Scope) []core.Node {
			passages := make([]ui.Option[string], len(challengeTTLs))
			for i, d := range challengeTTLs {
				passages[i] = ui.Option[string]{Value: strconv.Itoa(int(d.Seconds())), Label: kit.Length(cx, d)}
			}
			return []core.Node{
				ui.FormSection{Title: locales.SecurityVisitors(cx), Children: []core.Node{
					s.toggle(locales.BrowserCheck(cx), BrowserCheck),
					s.choice(locales.ChallengePassage(cx), ChallengeTTL, passages),
				}},
				ui.FormSection{Title: locales.SecurityContent(cx), Children: []core.Node{
					s.toggle(locales.EmailObfuscation(cx), EmailObfuscation), s.toggle(locales.HotlinkProtection(cx), HotlinkProtection),
				}},
			}
		})
	})
}
