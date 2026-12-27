package waitingrooms_test

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	_ "github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/waitingrooms"
)

func TestMain(m *testing.M) {
	// An app's catalog decides which languages show; this one has both.
	i18n.SetApp(i18n.NewCatalog("en", "zh-Hans"))
	nsgotest.Main(m)
}

const wait = 5 * time.Second

// otherZone is a zone without rooms.
const otherZone = "9a7806061c88ada191ed06f989cc3dac"

func show(t *testing.T, s *cftest.Server, zone string, width core.Points, locale string) *nsgotest.App {
	t.Helper()
	return nsgotest.Start(t, func(*core.Scope) core.Node {
		return waitingrooms.View{Session: s.Session(), ZoneID: zone, ZoneName: "example.com", AccountID: cftest.AccountID}
	}, nsgotest.Size(width, 900), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: locale}))
}

func room(t *testing.T, s *cftest.Server, name string) waitingrooms.Room {
	t.Helper()
	list, err := waitingrooms.NewClient(s.Session()).Rooms(t.Context(), cftest.ZoneID)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(list, func(r waitingrooms.Room) bool { return r.Name == name })
	if i < 0 {
		t.Fatalf("no room %s in %+v", name, list)
	}
	return list[i]
}

func TestClient(t *testing.T) {
	s := cftest.Demo()
	c, ctx := waitingrooms.NewClient(s.Session()), t.Context()
	list, err := c.Rooms(ctx, cftest.ZoneID)
	if err != nil || len(list) != 2 || list[0].Name != "spring_sale" || list[0].ActiveUsers != 5000 || list[0].NewPerMinute != 1200 || list[0].Suspended || !list[1].QueueAll || !list[1].Suspended {
		t.Fatalf("Rooms = %+v, %v", list, err)
	}
	want := waitingrooms.Room{Name: "launch", Host: "example.com", Path: "/launch", ActiveUsers: 400, NewPerMinute: 200, Session: 7, Suspended: true}
	made, err := c.Create(ctx, cftest.ZoneID, want)
	if err != nil || made.ID == "" {
		t.Fatalf("Create = %+v, %v", made, err)
	}
	want.ID, want.Modified = made.ID, made.Modified
	if made != want {
		t.Errorf("made %+v, want %+v", made, want)
	}
	if saved, err := c.Edit(ctx, cftest.ZoneID, made.ID, func(r *waitingrooms.Room) error { r.Suspended = false; return nil }); err != nil || saved.Suspended || saved.Session != 7 {
		t.Errorf("Edit = %+v, %v", saved, err)
	}
	stop := errors.New("stop")
	if _, err := c.Edit(ctx, cftest.ZoneID, made.ID, func(*waitingrooms.Room) error { return stop }); err != stop {
		t.Errorf("Edit = %v", err)
	}
	for range 2 {
		if err := c.Delete(ctx, cftest.ZoneID, made.ID); err != nil {
			t.Fatal(err)
		}
	}
	s.Handle("GET /zones/{zone}", func(r *cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"id": r.PathValue("zone"), "name": "example.com", "plan": map[string]any{"legacy_id": "free"}})
	})
	if _, err := c.Create(ctx, otherZone, want); err == nil {
		t.Error("the free plan has a waiting room")
	}
}

// TestKept leaves what Room does not hold out of what it sends, which a PATCH then keeps, and reads a room with parts missing.
func TestKept(t *testing.T) {
	s := cftest.New()
	s.Handle("GET /zones/{zone}/waiting_rooms/{room}", func(*cftest.Request) cftest.Response {
		return cftest.Result(json.RawMessage(`{"id":"x","name":"web","host":"example.com","custom_page_html":"<p>","future":1}`))
	})
	var sent map[string]any
	s.Handle("PATCH /zones/{zone}/waiting_rooms/{room}", func(r *cftest.Request) cftest.Response {
		r.Decode(&sent)
		return cftest.Result(nil)
	})
	c := waitingrooms.NewClient(s.Session())
	if _, err := c.Edit(t.Context(), "z", "x", func(r *waitingrooms.Room) error { r.ActiveUsers, r.NewPerMinute = 300, 300; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, ok := sent["custom_page_html"]; ok || sent["name"] != "web" || sent["path"] != "/" || sent["total_active_users"] != 300.0 {
		t.Errorf("sent %+v", sent)
	}
	s.Handle("GET /zones/{zone}/waiting_rooms", func(*cftest.Request) cftest.Response { return cftest.Result(nil) })
	if list, err := c.Rooms(t.Context(), "z"); err != nil || len(list) != 0 {
		t.Errorf("null is %+v, %v", list, err)
	}
}

// TestPage adds a room, which starts off, turns it on, and deletes it.
func TestPage(t *testing.T) {
	for _, width := range []core.Points{1000, 360} {
		s := cftest.Demo()
		app := show(t, s, cftest.ZoneID, width, "en-US")
		app.WaitFor("text:shop.example.com/sale", wait)
		app.Press("id:add")
		app.WaitFor("id:room-form", wait)
		if app.Enabled("id:room-form-submit") {
			t.Fatal("a room without a name can be saved")
		}
		app.Type("id:room-name", "big sale")
		app.WaitFor("text:/^Letters, digits/", wait)
		app.Clear("id:room-name")
		app.Type("id:room-name", "big_sale")
		app.Type("id:room-path", "big")
		app.Clear("id:room-new")
		app.Type("id:room-new", "1001")
		app.WaitFor("text:/up to the active users/", wait)
		if app.Enabled("id:room-form-submit") {
			t.Fatal("more new users than there may be can be saved")
		}
		app.Clear("id:room-new")
		app.Type("id:room-new", "４００")
		app.Clear("id:room-host")
		app.Type("id:room-host", "shop.example.org")
		app.WaitFor("text:/name of this website/", wait)
		app.Clear("id:room-host")
		app.Type("id:room-host", "https://Shop.example.com/")
		app.Press("id:room-form-submit")
		app.WaitForGone("id:room-form", wait)
		r := room(t, s, "big_sale")
		if !r.Suspended || r.Host != "shop.example.com" || r.Path != "/big" || r.NewPerMinute != 400 || r.ActiveUsers != 1000 {
			t.Fatalf("made %+v", r)
		}
		row := "id:room-" + r.ID
		app.WaitFor(row, wait)
		app.WaitUntil(wait, func() bool { return app.Enabled(row + " >> id:room-enabled") })
		app.Press(row + " >> label:Enable big_sale")
		app.WaitUntil(wait, func() bool { return !room(t, s, "big_sale").Suspended })
		app.WaitUntil(wait, func() bool { return app.Enabled(row + " >> id:room-enabled") })
		app.Press("text:big_sale")
		app.WaitFor("id:room-delete", wait)
		app.Press("id:room-delete")
		app.WaitFor("text:Delete big_sale?", wait)
		app.Press("id:confirm-action")
		app.WaitForGone(row, wait)
	}
}

// TestStale does not overwrite a change made elsewhere, and says what Cloudflare refuses.
func TestStale(t *testing.T) {
	s := cftest.Demo()
	app := show(t, s, cftest.ZoneID, 1000, "en-US")
	app.WaitFor("text:spring_sale", wait)
	app.Press("text:spring_sale")
	app.WaitFor("id:room-form", wait)
	if _, err := waitingrooms.NewClient(s.Session()).Edit(t.Context(), cftest.ZoneID, room(t, s, "spring_sale").ID, func(r *waitingrooms.Room) error { r.ActiveUsers = 6000; return nil }); err != nil {
		t.Fatal(err)
	}
	if app.Enabled("id:room-form-submit") {
		t.Error("a room can be saved without a change")
	}
	app.Type("id:room-note", "!")
	app.Press("id:room-form-submit")
	app.WaitFor("text:/changed elsewhere/", wait)
	app.Press("id:room-form-cancel")
	app.WaitFor("id:confirm-action", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("id:room-form", wait)
	// Closing may load the rooms again by itself.
	app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
	app.Press("id:refresh")
	app.WaitFor("text:/6,000 at once/", wait)
	app.Press("text:spring_sale")
	app.WaitFor("id:room-form", wait)
	app.Clear("id:room-name")
	app.Type("id:room-name", "tickets")
	app.Press("id:room-form-submit")
	app.WaitFor("text:/already exists/", wait)
}

func TestEmpty(t *testing.T) {
	s := cftest.Demo()
	app := show(t, s, otherZone, 360, "en-US")
	app.WaitFor("id:empty", wait)
	s.Handle("GET /zones/{zone}/waiting_rooms", func(*cftest.Request) cftest.Response { return cftest.Refuse(403, 10000, "Authentication error") })
	app = show(t, s, cftest.ZoneID, 360, "en-US")
	app.WaitFor("text:/lacks the permission/", wait)
}

func TestLook(t *testing.T) {
	for name, look := range map[string]struct {
		width  core.Points
		locale string
	}{"": {1000, "en-US"}, "phone-": {360, "en-US"}, "zh-phone-": {360, "zh-CN"}} {
		t.Run(name, func(t *testing.T) {
			app := show(t, cftest.Demo(), cftest.ZoneID, look.width, look.locale)
			app.WaitFor("text:spring_sale", wait)
			app.Advance(time.Second)
			app.Screenshot(name + "waiting-rooms")
			app.Press("text:spring_sale")
			app.WaitFor("id:room-form", wait)
			for _, id := range []string{"room-runs", "room-all", "room-name", "room-host", "room-path", "room-active", "room-new", "room-session", "room-note"} {
				if app.Find("id:"+id).Props.Label == "" {
					t.Errorf("%s has no name", id)
				}
			}
			app.Advance(time.Second)
			app.Screenshot(name + "waiting-room")
		})
	}
}
