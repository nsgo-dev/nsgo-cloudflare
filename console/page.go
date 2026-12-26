package console

import (
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
)

// Page is the one page of an app's own service, or one that an app adds to each website, with the title bar the console's services have: in a narrow window a service's leads back to the sidebar, as the system's back does.
type Page struct {
	Title string
	// Actions end the title bar, such as buttons.
	Actions []core.Node
	// Back leads out of a website's page: what its View was given. A service has none.
	Back func()
	// Body fills the rest and scrolls on its own.
	Body   core.Node
	TestID string
}

// Render implements core.Node.
func (p Page) Render(cx *core.Scope) core.Node {
	return kit.Single(cx, kit.Page{Title: p.Title, Actions: p.Actions, Back: p.Back, Body: p.Body, TestID: p.TestID})
}

// Back is the way back to the sidebar for a service that draws its own title bar, called as its first page is built. shown reports whether the sidebar is out of sight, so that a button belongs there, and back shows it. The system's back is the service's to handle with core.Scope.OnBackPress. Outside a console shown is always false.
func Back(cx *core.Scope) (shown func() bool, back func()) {
	leave := kit.LeaveKey.Use(cx)
	if leave == nil {
		return func() bool { return false }, func() {}
	}
	if leave.When == nil {
		return func() bool { return true }, leave.Go
	}
	return leave.When, leave.Go
}
