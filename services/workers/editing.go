package workers

import (
	"context"
	"errors"
	"mime"
)

// Code is the code of a script of a single module, as EditableCode gives it to be changed.
type Code struct {
	Module Module
	// Version is the ID of the version it is of.
	Version string
}

var (
	// ErrSeveralModules is EditableCode's answer for a script that is not one JavaScript module alone: one of several, of static assets without code, in the older service worker syntax or in another language.
	ErrSeveralModules = errors.New("the Worker is not a single JavaScript module")
	// ErrNotServing is EditableCode's answer for a script whose newest version does not take all the traffic, so that which code it runs has no one answer.
	ErrNotServing = errors.New("the newest version does not take all the traffic")
	// ErrVersionChanged is PublishCode's answer when another version was made or deployed since the code was read.
	ErrVersionChanged = errors.New("another version of the Worker was made or deployed since")
)

// editable reports whether modules are the one JavaScript module that PublishCode can put another in the place of.
func editable(modules []Module) bool {
	if len(modules) != 1 || !modules[0].IsText() {
		return false
	}
	kind, _, _ := mime.ParseMediaType(modules[0].ContentType)
	return kind == esModule
}

// EditableCode returns the code of the script, to change and hand to PublishCode with the version it is of.
func (c *Client) EditableCode(ctx context.Context, accountID, script string) (Code, error) {
	// The version is read first, so that one deployed before the code comes is noticed when that is published.
	versions, _, err := c.Versions(ctx, accountID, script, 1)
	if err != nil {
		return Code{}, err
	}
	if len(versions) == 0 {
		return Code{}, ErrNotServing
	}
	version := versions[0].ID
	serves, err := c.serves(ctx, accountID, script, version)
	if err != nil {
		return Code{}, err
	}
	if !serves {
		return Code{}, ErrNotServing
	}
	modules, err := c.Source(ctx, accountID, script)
	if err != nil {
		return Code{}, err
	}
	if !editable(modules) {
		return Code{}, ErrSeveralModules
	}
	return Code{modules[0], version}, nil
}

// serves reports whether version takes all the script's traffic now.
func (c *Client) serves(ctx context.Context, accountID, script, version string) (bool, error) {
	deployments, _, err := c.Deployments(ctx, accountID, script, 1)
	if err != nil || len(deployments) == 0 {
		return false, err
	}
	shares := deployments[0].Shares
	return len(shares) == 1 && shares[0].VersionID == version, nil
}

// PublishCode uploads code as a new version of the script and gives that all the traffic. What the script is bound to, its settings and its static assets stay. It fails with ErrVersionChanged when the version the code is of is no longer the newest one, or not the one that takes the traffic: a version uploaded by then stays without any. Cloudflare cuts message, which may be empty, after 1,000 bytes.
func (c *Client) PublishCode(ctx context.Context, accountID, script string, code Code, message string) error {
	// unchanged reports whether the script's newest versions are those, and the last of them takes the traffic.
	unchanged := func(newest ...string) error {
		versions, _, err := c.Versions(ctx, accountID, script, 1)
		if err != nil {
			return err
		}
		for i, id := range newest {
			if i >= len(versions) || versions[i].ID != id {
				return ErrVersionChanged
			}
		}
		serves, err := c.serves(ctx, accountID, script, code.Version)
		if err == nil && !serves {
			err = ErrVersionChanged
		}
		return err
	}
	if err := unchanged(code.Version); err != nil {
		return err
	}
	made, err := c.UploadVersion(ctx, accountID, Upload{Name: script, File: code.Module.Name, Source: code.Module.Content, KeepAssets: true}, message)
	if err != nil {
		return err
	}
	if err := unchanged(made.ID, code.Version); err != nil {
		return err
	}
	return c.Deploy(ctx, accountID, script, []Share{{VersionID: made.ID, Percentage: 100}}, message, false)
}
