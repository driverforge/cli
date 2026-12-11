package driverforgeapi

import (
	"context"
	"encoding/json"
)

// ProxyValidationRules is the graph's answer for one validate run: the rule
// documents for the proxies it knows, as raw JSON for the caller to decode by
// Format, and the proxies it has no rules for.
type ProxyValidationRules struct {
	Format         int               `json:"format"`
	MaxAgeSeconds  int               `json:"maxAgeSeconds"`
	Rules          []json.RawMessage `json:"rules"`
	UnknownProxies []string          `json:"unknownProxies"`
}

const proxyValidationRulesQuery = `query($platform: AutomationPlatform!, $proxies: [String!]!, $supportedOs: [String!]!) {
  proxyValidationRules(platform: $platform, proxies: $proxies, supportedOs: $supportedOs) {
    format maxAgeSeconds rules unknownProxies
  }
}`

// proxyRulesLimit bounds the rules response: a dozen proxies with every
// command and notification is well under a megabyte.
const proxyRulesLimit = 4 << 20

// ProxyValidationRules fetches the proxy validation rules for the given
// proxies and supported OS releases. The rules are Anvil's, licensed to the
// signed-in account.
func (c *Client) ProxyValidationRules(ctx context.Context, platform string, proxies, supportedOS []string) (ProxyValidationRules, error) {
	if supportedOS == nil {
		supportedOS = []string{}
	}
	vars := map[string]any{"platform": platform, "proxies": proxies, "supportedOs": supportedOS}
	var data struct {
		Rules ProxyValidationRules `json:"proxyValidationRules"`
	}
	if err := c.doLimit(ctx, proxyValidationRulesQuery, vars, &data, proxyRulesLimit); err != nil {
		return ProxyValidationRules{}, err
	}
	return data.Rules, nil
}
