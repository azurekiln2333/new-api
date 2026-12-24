package service

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestManagedProxyClashDialerProxyAcceptsNodesAndGroups(t *testing.T) {
	const syntheticYAML = `proxies:
  - {name: Front, type: ss, server: front.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-front}
  - {name: Landing-A, type: ss, server: land-a.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-a, dialer-proxy: FrontGroup}
  - {name: Landing-B, type: ss, server: land-b.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-b, dialer-proxy: Front}
  - {name: Missing, type: ss, server: missing.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-m, dialer-proxy: Nowhere}
  - {name: Self, type: ss, server: self.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-s, dialer-proxy: Self}
proxy-groups:
  - {name: FrontGroup, type: select, proxies: [Front, DIRECT]}
`
	parsed, err := ParseClashSubscription([]byte(syntheticYAML))
	require.NoError(t, err)
	byName := map[string]bool{}
	reasons := map[string]string{}
	for _, node := range parsed.Nodes {
		byName[node.Name] = node.Supported
		reasons[node.Name] = node.UnsupportedReason
	}
	assert.True(t, byName["Front"])
	assert.True(t, byName["Landing-A"], "dialer-proxy pointing at a group is supported")
	assert.True(t, byName["Landing-B"], "dialer-proxy pointing at a node is supported")
	assert.False(t, byName["Missing"])
	assert.NotEmpty(t, reasons["Missing"])
	assert.False(t, byName["Self"])
	assert.NotEmpty(t, reasons["Self"])
}

func TestManagedProxyClashDialerProxyCyclesMarkOnlyTheChainUnsupported(t *testing.T) {
	const syntheticYAML = `proxies:
  - {name: Good, type: ss, server: good.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-good}
  - {name: A, type: ss, server: a.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-a, dialer-proxy: Group-A}
  - {name: B, type: ss, server: b.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-b, dialer-proxy: A}
  - {name: C, type: ss, server: c.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-c, dialer-proxy: Group-C}
proxy-groups:
  - {name: Group-A, type: select, proxies: [B, Good]}
  - {name: Group-C, type: select, proxies: [C]}
`
	parsed, err := ParseClashSubscription([]byte(syntheticYAML))
	require.NoError(t, err)
	byName := map[string]model.ProxyNodeInput{}
	for _, node := range parsed.Nodes {
		byName[node.Name] = node
	}
	assert.True(t, byName["Good"].Supported)
	assert.True(t, byName["A"].Supported, "the group still has a front that does not loop")
	assert.True(t, byName["B"].Supported)
	assert.False(t, byName["C"].Supported)
	assert.Equal(t, "Proxy chain loops back to the node", byName["C"].UnsupportedReason)
}

func TestManagedProxyClashProviderAndGroupUseAreParsed(t *testing.T) {
	const syntheticYAML = `proxy-providers:
  Remote:
    type: http
    url: https://provider.invalid/sub.yaml
    override:
      dialer-proxy: Front
    filter: "(?i)hk"
    exclude-filter: "(?i)test"
  Local:
    type: file
    path: ./local.yaml
proxies:
  - {name: Front, type: ss, server: front.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-front}
  - {name: Placeholder, type: direct}
proxy-groups:
  - {name: Auto, type: url-test, use: [Remote, Local]}
`
	parsed, err := ParseClashSubscription([]byte(syntheticYAML))
	require.NoError(t, err)
	assert.Equal(t, 1, parsed.Skipped, "direct placeholder is skipped and counted")
	require.Len(t, parsed.Providers, 2)
	assert.Equal(t, "http", parsed.Providers[0].Type)
	assert.Equal(t, "Front", parsed.Providers[0].OverrideDialer)
	assert.Equal(t, "(?i)hk", parsed.Providers[0].Filter)
	assert.Equal(t, "(?i)test", parsed.Providers[0].ExcludeFilter)
	assert.False(t, parsed.Providers[0].NeedUpload)
	assert.True(t, parsed.Providers[1].NeedUpload)
	require.Len(t, parsed.Groups, 1)
	assert.Equal(t, []string{"Remote", "Local"}, parsed.Groups[0].Use)
	require.Len(t, parsed.Nodes, 1)
}

func TestManagedProxyClashExtendedProtocolsAndIgnoredExtraFields(t *testing.T) {
	for _, mapping := range []string{
		"{name: N, type: tuic, server: a.invalid, port: 443, uuid: 00000000-0000-4000-8000-000000000009, password: synthetic}",
		"{name: N, type: hysteria, server: a.invalid, port: 443, auth-str: synthetic, up: 10, down: 50}",
		"{name: N, type: ssr, server: a.invalid, port: 443, cipher: aes-256-cfb, password: synthetic, protocol: auth_aes128_md5, obfs: tls1.2_ticket_auth}",
		"{name: N, type: anytls, server: a.invalid, port: 443, password: synthetic}",
		"{name: N, type: vless, server: a.invalid, port: 443, uuid: 00000000-0000-4000-8000-000000000010, alterId: 0, cipher: auto}",
	} {
		parsed, err := ParseClashSubscription([]byte("proxies: [" + mapping + "]"))
		require.NoError(t, err)
		require.Len(t, parsed.Nodes, 1)
		assert.True(t, parsed.Nodes[0].Supported, "expected supported: %s", parsed.Nodes[0].UnsupportedReason)
		clear(parsed.Nodes[0].Config)
	}
}

func TestManagedProxyClashSkipCertVerifyStaysUnsupported(t *testing.T) {
	parsed, err := ParseClashSubscription([]byte("proxies: [{name: N, type: socks5, server: a.invalid, port: 1080, skip-cert-verify: true}]"))
	require.NoError(t, err)
	require.Len(t, parsed.Nodes, 1)
	assert.False(t, parsed.Nodes[0].Supported)
	assert.Equal(t, "该节点关闭了证书校验", parsed.Nodes[0].UnsupportedReason)
}

func TestManagedProxyClashCatalogProjectsChainAndProviders(t *testing.T) {
	const syntheticYAML = `proxy-providers:
  Remote:
    type: http
    url: https://provider.invalid/sub.yaml
    override:
      dialer-proxy: Front
proxies:
  - {name: Front, type: ss, server: front.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-front}
  - {name: Landing, type: ss, server: land.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-land, dialer-proxy: Front}
proxy-groups:
  - {name: Group, type: select, proxies: [Front, Landing]}
`
	parsed, err := ParseClashSubscription([]byte(syntheticYAML))
	require.NoError(t, err)
	catalog := BuildClashSubscriptionCatalogWithMihomo(parsed, true)
	require.Len(t, catalog.Nodes, 2)
	require.Len(t, catalog.Providers, 1)
	assert.Equal(t, "Front", catalog.Providers[0].OverrideDialer)
	for _, node := range catalog.Nodes {
		if node.Name == "Landing" {
			assert.Equal(t, "Front", node.DialerProxy)
		}
		if node.Name == "Front" {
			assert.Empty(t, node.DialerProxy)
		}
	}
	encoded, err := common.Marshal(catalog)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), "synthetic-land")
}
