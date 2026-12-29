// Package devices works with the devices that run Cloudflare's client: who uses them and when they were last seen, taking a lost one's access away, and the profiles that set the client up, with their split tunnels and local domains.
package devices

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/cloudflare/cloudflare-go/v7/option"
	"github.com/cloudflare/cloudflare-go/v7/zero_trust"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/keep"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Device is a computer or a phone with Cloudflare's client.
type Device struct {
	ID, Name string
	// Email and User are of whoever used it last. Both are empty for a device a service token enrolled.
	Email, User string
	// System is Cloudflare's name of the operating system, such as "windows" or "mac".
	System, Version, Client     string
	Manufacturer, Model, Serial string
	// Profile is the name of the profile it last had.
	Profile string
	// Active is how many of its registrations may connect. A device with none was revoked, or its registrations were deleted.
	Active int
	// Seen is zero for a device that never connected.
	Seen, Created time.Time
}

// Registration is one enrolling of a device by one person. It keeps its key and its addresses until it is deleted.
type Registration struct {
	ID          string
	Email, User string
	IPv4, IPv6  string
	Profile     string
	Seen        time.Time
	Created     time.Time
	// Revoked is when its access was taken away, zero for one that may connect.
	Revoked time.Time
}

// Access chooses devices by whether they may connect.
type Access string

const (
	Any Access = "include"
	// Active are the devices with a registration that may connect, and Inactive those without.
	Active   Access = "only"
	Inactive Access = "exclude"
)

// Query chooses devices.
type Query struct {
	// Search is compared with the devices' details, by Cloudflare.
	Search string
	// Access is Any when empty.
	Access Access
}

// Page is some of the devices.
type Page struct {
	Devices []Device
	// Cursor asks Devices for those after these, empty when there are none.
	Cursor string
}

// PageSize is how many devices a Page has.
const PageSize = 50

// Client reads and changes the devices of accounts and their profiles.
type Client struct {
	session       *session.Session
	devices       *zero_trust.DeviceDeviceService
	registrations *zero_trust.DeviceRegistrationService
	profiles      *zero_trust.DevicePolicyCustomService
}

// NewClient returns a Client that uses the credentials of s.
func NewClient(s *session.Session) *Client {
	return &Client{session: s, devices: zero_trust.NewDeviceDeviceService(s.Options()...), registrations: zero_trust.NewDeviceRegistrationService(s.Options()...), profiles: zero_trust.NewDevicePolicyCustomService(s.Options()...)}
}

func deviceOf(f keep.Object) Device {
	user := f.Object("last_seen_user")
	d := Device{ID: f.Text("id"), Name: strings.TrimSpace(f.Text("name")), Email: user.Text("email"), User: user.Text("name"), System: f.Text("device_type"), Version: strings.TrimSpace(f.Text("os_version") + " " + f.Text("os_version_extra")), Client: f.Text("client_version"),
		Manufacturer: f.Text("manufacturer"), Model: f.Text("model"), Serial: f.Text("serial_number"), Profile: f.Object("last_seen_registration").Object("policy").Text("name"), Seen: f.Time("last_seen_at"), Created: f.Time("created_at")}
	f.Get("active_registrations", &d.Active)
	return d
}

type deviceJSON struct {
	ID                  string    `json:"id"`
	Name                string    `json:"name"`
	DeviceType          string    `json:"device_type"`
	OSVersion           string    `json:"os_version"`
	OSVersionExtra      string    `json:"os_version_extra"`
	ClientVersion       string    `json:"client_version"`
	Manufacturer        string    `json:"manufacturer"`
	Model               string    `json:"model"`
	SerialNumber        string    `json:"serial_number"`
	ActiveRegistrations int       `json:"active_registrations"`
	LastSeenAt          time.Time `json:"last_seen_at"`
	CreatedAt           time.Time `json:"created_at"`
	LastSeenUser        struct {
		Email string `json:"email"`
		Name  string `json:"name"`
	} `json:"last_seen_user"`
	LastSeenRegistration struct {
		Policy struct {
			Name string `json:"name"`
		} `json:"policy"`
	} `json:"last_seen_registration"`
}

func (d *deviceJSON) device() Device {
	version := d.OSVersion
	if d.OSVersionExtra != "" {
		if version != "" {
			version += " " + d.OSVersionExtra
		} else {
			version = d.OSVersionExtra
		}
	}
	return Device{
		ID: d.ID, Name: strings.TrimSpace(d.Name), Email: d.LastSeenUser.Email, User: d.LastSeenUser.Name,
		System: d.DeviceType, Version: strings.TrimSpace(version), Client: d.ClientVersion,
		Manufacturer: d.Manufacturer, Model: d.Model, Serial: d.SerialNumber,
		Profile: d.LastSeenRegistration.Policy.Name, Active: d.ActiveRegistrations,
		Seen: d.LastSeenAt, Created: d.CreatedAt,
	}
}

// Devices returns the devices of q that follow cursor, a Page's, or the first ones when it is empty: those seen last are in front.
func (c *Client) Devices(ctx context.Context, accountID string, q Query, cursor string) (Page, error) {
	params := zero_trust.DeviceDeviceListParams{AccountID: sdk.String(accountID), PerPage: sdk.Int(int64(PageSize)), Include: sdk.String(withProfile)}
	params.ActiveRegistrations.Value, params.ActiveRegistrations.Present = zero_trust.DeviceDeviceListParamsActiveRegistrationsInclude, true
	params.SortBy.Value, params.SortBy.Present = zero_trust.DeviceDeviceListParamsSortByLastSeenAt, true
	params.SortOrder.Value, params.SortOrder.Present = zero_trust.DeviceDeviceListParamsSortOrderDesc, true
	if q.Access != "" {
		params.ActiveRegistrations.Value, params.ActiveRegistrations.Present = zero_trust.DeviceDeviceListParamsActiveRegistrations(q.Access), true
	}
	if q.Search != "" {
		params.Search = sdk.String(q.Search)
	}
	if cursor != "" {
		params.Cursor = sdk.String(cursor)
	}
	var got struct {
		sdk.Status
		Result     []deviceJSON `json:"result"`
		ResultInfo struct {
			Cursor string `json:"cursor"`
		} `json:"result_info"`
	}
	var resp *http.Response
	if _, err := c.devices.List(ctx, params, option.WithResponseBodyInto(&resp), sdk.DeferRefusal); err != nil {
		return Page{}, err
	}
	if err := session.Read(resp, &got); err != nil {
		return Page{}, err
	}
	page := Page{Devices: make([]Device, len(got.Result))}
	for i := range got.Result {
		page.Devices[i] = got.Result[i].device()
	}
	// A cursor that repeats would never end.
	if next := got.ResultInfo.Cursor; next != cursor && len(page.Devices) > 0 {
		page.Cursor = next
	}
	return page, nil
}

// withProfile asks for a device's profile too.
const withProfile = "last_seen_registration.policy"

// Device returns the device id.
func (c *Client) Device(ctx context.Context, accountID, id string) (Device, error) {
	var f keep.Object
	if err := c.session.JSON(ctx, http.MethodGet, path(accountID, "physical-devices", id), url.Values{"include": {withProfile}}, nil, &f); err != nil {
		return Device{}, err
	}
	return deviceOf(f), nil
}

type registrationJSON struct {
	ID          string    `json:"id"`
	VirtualIPv4 string    `json:"virtual_ipv4"`
	VirtualIPv6 string    `json:"virtual_ipv6"`
	LastSeenAt  time.Time `json:"last_seen_at"`
	CreatedAt   time.Time `json:"created_at"`
	RevokedAt   time.Time `json:"revoked_at"`
	User        struct {
		Email string `json:"email"`
		Name  string `json:"name"`
	} `json:"user"`
	Policy struct {
		Name string `json:"name"`
	} `json:"policy"`
}

func (r *registrationJSON) registration() Registration {
	return Registration{
		ID: r.ID, Email: r.User.Email, User: r.User.Name,
		IPv4: r.VirtualIPv4, IPv6: r.VirtualIPv6, Profile: r.Policy.Name,
		Seen: r.LastSeenAt, Created: r.CreatedAt, Revoked: r.RevokedAt,
	}
}

// Registrations returns the registrations of a device, the revoked ones too, the newest first.
func (c *Client) Registrations(ctx context.Context, accountID, deviceID string) ([]Registration, error) {
	params := zero_trust.DeviceRegistrationListParams{AccountID: sdk.String(accountID), PerPage: sdk.Int(int64(PageSize)), Include: sdk.String("policy")}
	params.Status.Value, params.Status.Present = zero_trust.DeviceRegistrationListParamsStatusAll, true
	params.Device.Value, params.Device.Present = zero_trust.DeviceRegistrationListParamsDevice{ID: sdk.String(deviceID)}, true
	var list []Registration
	var seen map[string]struct{}
	for cursor := ""; ; {
		if cursor != "" {
			params.Cursor = sdk.String(cursor)
		}
		var page struct {
			sdk.Status
			Result     []registrationJSON `json:"result"`
			ResultInfo struct {
				Cursor     string `json:"cursor"`
				TotalCount int    `json:"total_count"`
			} `json:"result_info"`
		}
		var resp *http.Response
		if _, err := c.registrations.List(ctx, params, option.WithResponseBodyInto(&resp), sdk.DeferRefusal); err != nil {
			return nil, err
		}
		if err := session.Read(resp, &page); err != nil {
			return nil, err
		}
		if len(page.Result) == 0 {
			break
		}
		if cursor == "" {
			capHint := len(page.Result)
			if page.ResultInfo.TotalCount > capHint {
				capHint = min(page.ResultInfo.TotalCount, 100000)
			}
			list = make([]Registration, len(page.Result), capHint)
			for i := range page.Result {
				list[i] = page.Result[i].registration()
			}
		} else {
			if seen == nil {
				seen = make(map[string]struct{}, len(list)+len(page.Result))
				for i := range list {
					if list[i].ID != "" {
						seen[list[i].ID] = struct{}{}
					}
				}
			}
			added := 0
			for i := range page.Result {
				r := page.Result[i].registration()
				if r.ID != "" {
					if _, dup := seen[r.ID]; dup {
						continue
					}
					seen[r.ID] = struct{}{}
				}
				list = append(list, r)
				added++
			}
			if added == 0 {
				break
			}
		}
		next := page.ResultInfo.Cursor
		if next == "" || next == cursor {
			break
		}
		cursor = next
	}
	if list == nil {
		list = []Registration{}
	}
	slices.SortStableFunc(list, func(a, b Registration) int { return b.Created.Compare(a.Created) })
	return list, nil
}

// Revoke takes the access of every registration of the device id away. The device stays in the list and keeps its addresses, and whoever may still enroll a device can sign in on it again.
func (c *Client) Revoke(ctx context.Context, accountID, id string) error {
	return c.session.JSON(ctx, http.MethodPost, path(accountID, "physical-devices", id, "revoke"), nil, nil, nil)
}

// Restore lets revoked registrations connect again.
func (c *Client) Restore(ctx context.Context, accountID string, registrations ...string) error {
	if len(registrations) == 0 {
		return nil
	}
	return c.session.JSON(ctx, http.MethodPost, path(accountID, "registrations", "unrevoke"), url.Values{"id": registrations}, nil, nil)
}

// DeleteDevice removes the device id with its registrations, which frees their addresses. It comes back when somebody who may enroll a device signs in on it.
func (c *Client) DeleteDevice(ctx context.Context, accountID, id string) error {
	_, err := c.devices.Delete(ctx, id, zero_trust.DeviceDeviceDeleteParams{AccountID: sdk.String(accountID)})
	return session.Gone(err)
}

func path(accountID string, parts ...string) string {
	p := "accounts/" + url.PathEscape(accountID) + "/devices"
	for _, part := range parts {
		p += "/" + url.PathEscape(part)
	}
	return p
}
