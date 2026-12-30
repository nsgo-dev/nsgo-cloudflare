package rules

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"

	segjson "github.com/segmentio/encoding/json"
)

// The providers a Cloud Connector rule can send requests to.
const (
	ProviderR2     = "cloudflare_r2"
	ProviderS3     = "aws_s3"
	ProviderGoogle = "gcp_storage"
	ProviderAzure  = "azure_storage"
	ProviderOracle = "oci_storage"
)

// ConnectorRule is a Cloud Connector rule: the requests of a zone that another provider's storage answers instead of the origin.
type ConnectorRule struct {
	ID, Description, Expression string
	Enabled                     bool
	// Provider is one of the constants above, or one that is newer than this package.
	Provider string
	// Host is the bucket's name in the provider's DNS, or for R2 its custom domain in the same zone.
	Host string
}

// connectorRule is a rule as Cloudflare keeps it, with what ConnectorRule does not show.
type connectorRule map[string]json.RawMessage

func (r connectorRule) read() ConnectorRule {
	rule := ConnectorRule{Enabled: true}
	_ = segjson.Unmarshal(r["id"], &rule.ID)
	_ = segjson.Unmarshal(r["description"], &rule.Description)
	_ = segjson.Unmarshal(r["expression"], &rule.Expression)
	_ = segjson.Unmarshal(r["enabled"], &rule.Enabled)
	_ = segjson.Unmarshal(r["provider"], &rule.Provider)
	_ = segjson.Unmarshal(object(r["parameters"])["host"], &rule.Host)
	return rule
}

func (r connectorRule) write(rule ConnectorRule) {
	r["description"], r["expression"], r["enabled"], r["provider"] = encode(rule.Description), encode(rule.Expression), encode(rule.Enabled), encode(rule.Provider)
	parameters := object(r["parameters"])
	parameters["host"] = encode(rule.Host)
	r["parameters"] = encode(parameters)
}

func readConnector(rules []connectorRule) []ConnectorRule {
	list := make([]ConnectorRule, len(rules))
	for i, r := range rules {
		list[i] = r.read()
	}
	return list
}

// connector sends a request for a zone's Cloud Connector rules, which all have one address.
func (c *Client) connector(ctx context.Context, method, zoneID string, body any) ([]connectorRule, error) {
	var rules []connectorRule
	err := c.session.JSON(ctx, method, "zones/"+url.PathEscape(zoneID)+"/cloud_connector/rules", nil, body, &rules)
	return slices.DeleteFunc(rules, func(r connectorRule) bool { return r == nil }), err
}

// ConnectorRules returns a zone's Cloud Connector rules in their order.
func (c *Client) ConnectorRules(ctx context.Context, zoneID string) ([]ConnectorRule, error) {
	rules, err := c.connector(ctx, http.MethodGet, zoneID, nil)
	if noneYet(err) {
		return nil, nil
	}
	return readConnector(rules), err
}

// changeConnector reads a zone's rules, has change edit the list and writes it back, since Cloudflare takes all of them at once and drops those left out. It returns the list after that. What someone else changes between the two is lost.
func (c *Client) changeConnector(ctx context.Context, zoneID string, change func([]connectorRule) ([]connectorRule, error)) ([]ConnectorRule, error) {
	rules, err := c.connector(ctx, http.MethodGet, zoneID, nil)
	if err != nil && !noneYet(err) {
		return nil, err
	}
	before := encode(rules)
	next, err := change(rules)
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(encode(next), before) {
		if next == nil {
			next = []connectorRule{}
		}
		if next, err = c.connector(ctx, http.MethodPut, zoneID, next); err != nil {
			return nil, err
		}
	}
	return readConnector(next), nil
}

func connectorAt(rules []connectorRule, id string) int {
	return slices.IndexFunc(rules, func(r connectorRule) bool { return id != "" && r.read().ID == id })
}

// AddConnectorRule adds rule after the zone's other Cloud Connector rules, and returns them all.
func (c *Client) AddConnectorRule(ctx context.Context, zoneID string, rule ConnectorRule) ([]ConnectorRule, error) {
	return c.changeConnector(ctx, zoneID, func(rules []connectorRule) ([]connectorRule, error) {
		added := connectorRule{}
		added.write(rule)
		return append(rules, added), nil
	})
}

// EditConnectorRule reads the rule again, has change edit it and saves the result in its place, with the zone's other rules as they are by then. It returns them all. An error of change saves nothing, and a rule that is gone is ErrGone.
func (c *Client) EditConnectorRule(ctx context.Context, zoneID, id string, change func(*ConnectorRule) error) ([]ConnectorRule, error) {
	return c.changeConnector(ctx, zoneID, func(rules []connectorRule) ([]connectorRule, error) {
		i := connectorAt(rules, id)
		if i < 0 {
			return nil, ErrGone
		}
		was := rules[i].read()
		rule := was
		if err := change(&rule); err != nil {
			return nil, err
		}
		if rule != was {
			rules[i].write(rule)
		}
		return rules, nil
	})
}

// MoveConnectorRule puts the rule before the one whose ID is before, or last when that is empty, and returns all of them.
func (c *Client) MoveConnectorRule(ctx context.Context, zoneID, id, before string) ([]ConnectorRule, error) {
	return c.changeConnector(ctx, zoneID, func(rules []connectorRule) ([]connectorRule, error) {
		i := connectorAt(rules, id)
		if i < 0 {
			return nil, ErrGone
		}
		moved := rules[i]
		rules = slices.Delete(rules, i, i+1)
		to := len(rules)
		if before != "" {
			if to = connectorAt(rules, before); to < 0 {
				return nil, ErrGone
			}
		}
		return slices.Insert(rules, to, moved), nil
	})
}

// DeleteConnectorRule removes the rule and returns the others. One that is gone already is no failure.
func (c *Client) DeleteConnectorRule(ctx context.Context, zoneID, id string) ([]ConnectorRule, error) {
	return c.changeConnector(ctx, zoneID, func(rules []connectorRule) ([]connectorRule, error) {
		if i := connectorAt(rules, id); i >= 0 {
			rules = slices.Delete(rules, i, i+1)
		}
		return rules, nil
	})
}
