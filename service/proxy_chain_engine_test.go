package service

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// Relay-Pick lists the landing node that dials through it, which is how
// include-all front groups look in real subscriptions.
const chainSubscriptionFixture = `proxies:
  - {name: Front-A, type: ss, server: front-a.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-front-a, udp: true}
  - {name: Front-B, type: ss, server: front-b.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-front-b}
  - {name: Landing, type: ss, server: landing.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-landing, udp: true, dialer-proxy: Relay-Auto}
  - {name: Landing-Pick, type: ss, server: pick.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-pick, dialer-proxy: Relay-Pick}
proxy-groups:
  - {name: Relay-Auto, type: url-test, include-all: true, filter: "^(?!.*Pick)", url: "http://probe.invalid/health", interval: 120, tolerance: 50}
  - {name: Relay-Pick, type: select, proxies: [DIRECT, Front-A, Front-B, Landing-Pick]}
  - {name: Exits, type: fallback, proxies: [Landing, Relay-Pick]}
`

type chainPlan struct {
	Proxies   []map[string]any `yaml:"proxies"`
	Groups    []map[string]any `yaml:"proxy-groups"`
	Listeners []mihomoListener `yaml:"listeners"`
	raw       string
	skipped   []*SyncLocalMihomoFailure
}

func (plan chainPlan) proxy(name string) map[string]any {
	for _, entry := range slices.Concat(plan.Proxies, plan.Groups) {
		if entry["name"] == name {
			return entry
		}
	}
	return nil
}

// chainNodes loads nodes and groups of a subscription by source name.
func chainNodes(t *testing.T, subscriptionID int) map[string]model.ProxyNode {
	t.Helper()
	rows, _, err := model.GetProxySubscriptionPlan(t.Context(), subscriptionID)
	require.NoError(t, err)
	byName := make(map[string]model.ProxyNode, len(rows))
	for _, row := range rows {
		byName[row.Name] = row
	}
	return byName
}

func importChainFixture(t *testing.T, name, source string) map[string]model.ProxyNode {
	t.Helper()
	result, err := ImportClashSubscription(t.Context(), ClashSubscriptionImport{Name: name, Source: "file", Data: []byte(source)})
	require.NoError(t, err)
	return chainNodes(t, result.SubscriptionID)
}

func enableChainNode(t *testing.T, node model.ProxyNode) {
	t.Helper()
	_, err := model.SetProxyNodeEnabled(t.Context(), node.Id, true)
	require.NoError(t, err)
}

func localChainPlan(t *testing.T) chainPlan {
	t.Helper()
	snapshot, secret, err := model.BeginLocalMihomoPlan(t.Context(), "synthetic-controller-secret")
	require.NoError(t, err)
	payload, _, skipped, err := buildLocalMihomoPlan(t.Context(), snapshot, string(secret))
	require.NoError(t, err)
	plan := chainPlan{raw: string(payload), skipped: skipped}
	require.NoError(t, yaml.Unmarshal(payload, &plan))
	names := map[string]bool{clashDirectTarget: true}
	for _, entry := range slices.Concat(plan.Proxies, plan.Groups) {
		name := entry["name"].(string)
		require.False(t, names[name], "the engine rejects a repeated name: %s", name)
		names[name] = true
	}
	for _, entry := range plan.Proxies {
		if dialer, ok := entry["dialer-proxy"].(string); ok {
			require.True(t, names[dialer], "every front is part of the configuration")
		}
	}
	for _, entry := range plan.Groups {
		require.NotEmpty(t, entry["proxies"])
		for _, member := range entry["proxies"].([]any) {
			require.True(t, names[member.(string)], "every member is part of the configuration")
		}
	}
	for _, listener := range plan.Listeners {
		require.True(t, names[listener.Proxy])
	}
	return plan
}

func TestManagedProxyClashEngineAddsFrontsWithoutMakingThemExits(t *testing.T) {
	managedProxyStoreFixture(t)
	nodes := importChainFixture(t, "Chain", chainSubscriptionFixture)
	localMihomoFixture(t, model.DB)
	enableChainNode(t, nodes["Landing"])
	plan := localChainPlan(t)

	require.Len(t, plan.Listeners, 1, "only the enabled node gets a listener")
	landing := plan.proxy(localMihomoNodeName(nodes["Landing"].Id))
	require.NotNil(t, landing)
	assert.Equal(t, plan.Listeners[0].Proxy, landing["name"])
	assert.NotContains(t, landing, "udp", "an exit only carries TCP")
	relay := plan.proxy(landing["dialer-proxy"].(string))
	require.NotNil(t, relay)
	assert.Equal(t, "url-test", relay["type"])
	assert.Equal(t, []any{localMihomoNodeName(nodes["Front-A"].Id), localMihomoNodeName(nodes["Front-B"].Id)}, relay["proxies"],
		"the landing node is left out of the group it dials through")
	assert.Equal(t, "http://probe.invalid/health", relay["url"])
	assert.Equal(t, 120, relay["interval"])
	assert.Equal(t, 50, relay["tolerance"])
	assert.Equal(t, true, plan.proxy(localMihomoNodeName(nodes["Front-A"].Id))["udp"], "a front keeps UDP for QUIC landing nodes")

	stored := chainNodes(t, nodes["Landing"].SubscriptionId)
	assert.False(t, stored["Front-A"].Enabled, "enabling a landing node leaves its front alone")
	assert.Nil(t, stored["Front-A"].ListenerPort)

	// The front can be switched on and off as its own exit without touching the
	// landing node.
	enableChainNode(t, nodes["Front-A"])
	assert.Len(t, localChainPlan(t).Listeners, 2)
	_, err := model.SetProxyNodeEnabled(t.Context(), nodes["Front-A"].Id, false)
	require.NoError(t, err)
	plan = localChainPlan(t)
	assert.Len(t, plan.Listeners, 1)
	assert.NotNil(t, plan.proxy(localMihomoNodeName(nodes["Front-A"].Id)))
}

func TestManagedProxyClashEngineRunsAGroupAsAnExit(t *testing.T) {
	db := managedProxyStoreFixture(t)
	nodes := importChainFixture(t, "Groups", chainSubscriptionFixture)
	localMihomoFixture(t, db)
	enableChainNode(t, nodes["Exits"])
	plan := localChainPlan(t)
	require.Len(t, plan.Listeners, 1)
	exits := plan.proxy(plan.Listeners[0].Proxy)
	require.NotNil(t, exits)
	assert.Equal(t, "fallback", exits["type"])
	assert.Equal(t, []any{localMihomoNodeName(nodes["Landing"].Id), localMihomoNodeName(nodes["Front-A"].Id)}, exits["proxies"],
		"a select group runs as its first node; DIRECT is never picked on its own")

	// The enabled group is bindable the same way a node is.
	var managed model.Proxy
	require.NoError(t, db.Where("node_id = ?", nodes["Exits"].Id).First(&managed).Error)
	assert.Equal(t, "active", managed.Status)

	var group model.EgressGroup
	require.NoError(t, db.Where("source_name = ?", "Relay-Pick").First(&group).Error)
	_, err := model.SelectEgressGroupMember(t.Context(), group.Id, "Nobody", false)
	require.ErrorIs(t, err, model.ErrEgressInvalid)
	before, _, err := model.BeginLocalMihomoPlan(t.Context(), "synthetic-controller-secret")
	require.NoError(t, err)
	_, err = model.SelectEgressGroupMember(t.Context(), group.Id, "Front-B", false)
	require.NoError(t, err)
	after, _, err := model.BeginLocalMihomoPlan(t.Context(), "synthetic-controller-secret")
	require.NoError(t, err)
	assert.Greater(t, after.Generation, before.Generation, "a plan built before the choice cannot be committed after it")
	plan = localChainPlan(t)
	assert.Equal(t, []any{localMihomoNodeName(nodes["Landing"].Id), localMihomoNodeName(nodes["Front-B"].Id)}, plan.proxy(plan.Listeners[0].Proxy)["proxies"])

	// Direct is used only after someone picks it.
	_, err = model.SelectEgressGroupMember(t.Context(), group.Id, clashDirectTarget, true)
	require.NoError(t, err)
	plan = localChainPlan(t)
	assert.Equal(t, []any{localMihomoNodeName(nodes["Landing"].Id), clashDirectTarget}, plan.proxy(plan.Listeners[0].Proxy)["proxies"])
}

func TestManagedProxyClashEngineSkipsOnlyTheBrokenChain(t *testing.T) {
	db := managedProxyStoreFixture(t)
	nodes := importChainFixture(t, "Broken", chainSubscriptionFixture)
	localMihomoFixture(t, db)
	var group model.EgressGroup
	require.NoError(t, db.Where("source_name = ?", "Relay-Pick").First(&group).Error)
	// Landing-Pick now dials through a group whose picked member is itself.
	_, err := model.SelectEgressGroupMember(t.Context(), group.Id, "Landing-Pick", false)
	require.NoError(t, err)
	enableChainNode(t, nodes["Landing-Pick"])
	enableChainNode(t, nodes["Front-A"])
	plan := localChainPlan(t)
	require.Len(t, plan.Listeners, 1)
	assert.Equal(t, localMihomoNodeName(nodes["Front-A"].Id), plan.Listeners[0].Proxy)
	require.Len(t, plan.skipped, 1)
	assert.Equal(t, LocalMihomoReasonChainUnavailable, plan.skipped[0].Code)
	assert.NotContains(t, plan.raw, "pick.invalid", "a node without its front is never sent out directly")

	// A later import can turn an enabled node unsupported. It drops out alone.
	changed := strings.Replace(chainSubscriptionFixture, "password: synthetic-pick, dialer-proxy: Relay-Pick", "password: synthetic-pick, dialer-proxy: Nowhere", 1)
	_, err = ImportClashSubscription(t.Context(), ClashSubscriptionImport{SubscriptionID: nodes["Landing"].SubscriptionId, Name: "Broken", Source: "file", Data: []byte(changed)})
	require.NoError(t, err)
	plan = localChainPlan(t)
	assert.Len(t, plan.Listeners, 1)
	assert.Len(t, plan.skipped, 1)
}

func TestManagedProxyClashEngineKeepsSubscriptionsApart(t *testing.T) {
	managedProxyStoreFixture(t)
	first := importChainFixture(t, "First", chainSubscriptionFixture)
	second := importChainFixture(t, "Second", strings.ReplaceAll(chainSubscriptionFixture, ".invalid", ".second.invalid"))
	localMihomoFixture(t, model.DB)
	enableChainNode(t, first["Landing"])
	enableChainNode(t, second["Landing"])
	plan := localChainPlan(t)
	require.Len(t, plan.Listeners, 2)
	for i, nodes := range []map[string]model.ProxyNode{first, second} {
		landing := plan.proxy(localMihomoNodeName(nodes["Landing"].Id))
		relay := plan.proxy(landing["dialer-proxy"].(string))
		front := plan.proxy(relay["proxies"].([]any)[0].(string))
		assert.Equal(t, i == 1, strings.Contains(front["server"].(string), ".second."), "equal names stay inside their own subscription")
	}
}

func TestManagedProxyClashProvidersBecomeOrdinaryNodes(t *testing.T) {
	db := managedProxyStoreFixture(t)
	const source = `proxies:
  - {name: Front, type: ss, server: front.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-front}
proxy-providers:
  Remote:
    type: http
    url: https://provider.invalid/nodes?token=synthetic-token
    filter: "^(?!.*expire).*HK"
    exclude-filter: Bad
    override: {dialer-proxy: Front, additional-prefix: "[R] "}
  Local: {type: file, path: ./local.yaml}
  Down: {type: http, url: "https://down.invalid/nodes"}
proxy-groups:
  - {name: HK, type: select, use: [Remote, Local, Down]}
  - {name: Shared, type: select, proxies: [HK, Auto]}
  - {name: Auto, type: url-test, include-all-providers: true, proxies: [HK]}
  - {name: Nothing, type: url-test, use: [Local]}
`
	calls := map[string]int{}
	remoteDown := false
	previous := fetchClashProviderBody
	fetchClashProviderBody = func(_ context.Context, address string) ([]byte, error) {
		calls[address]++
		if remoteDown || !strings.HasPrefix(address, "https://provider.invalid/") {
			return nil, errors.New("synthetic outage")
		}
		return []byte(`proxies:
  - {name: HK-1, type: ss, server: hk.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-hk}
  - {name: HK-Bad, type: ss, server: bad.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-bad}
  - {name: HK expire soon, type: ss, server: expire.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-expire}
  - {name: US-1, type: ss, server: us.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-us}
`), nil
	}
	t.Cleanup(func() { fetchClashProviderBody = previous })

	preview, err := PreviewClashSubscription(t.Context(), ClashSubscriptionImport{Name: "Providers", Source: "file", Data: []byte(source)})
	require.NoError(t, err)
	assert.Equal(t, 2, preview.Nodes)
	assert.Equal(t, 1, calls["https://provider.invalid/nodes?token=synthetic-token"], "each provider is downloaded once")
	require.Len(t, preview.Catalog.Providers, 3)
	assert.Equal(t, 1, preview.Catalog.Providers[0].Nodes)
	assert.Empty(t, preview.Catalog.Providers[0].Skipped)
	assert.NotEmpty(t, preview.Catalog.Providers[1].Skipped)
	assert.NotEmpty(t, preview.Catalog.Providers[2].Skipped)
	encoded, err := common.Marshal(preview)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), "synthetic-token")
	require.Len(t, preview.UnsupportedGroups, 1)
	assert.Equal(t, "Nothing", preview.UnsupportedGroups[0].Name)

	nodes := importChainFixture(t, "Providers", source)
	require.Contains(t, nodes, "[R] HK-1")
	assert.NotContains(t, nodes, "[R] US-1")
	assert.NotContains(t, nodes, "[R] HK expire soon", "look-ahead filters work")
	assert.Equal(t, "Front", (func() string { node := nodes["[R] HK-1"]; return node.ChainNext() })())
	for _, name := range []string{"HK", "Auto", "Shared"} {
		assert.True(t, nodes[name].Supported, "a member shared by nested groups is not a loop: %s", name)
	}
	var subscription model.ProxySubscription
	require.NoError(t, db.First(&subscription, nodes["Front"].SubscriptionId).Error)
	assert.NotContains(t, subscription.Providers+subscription.Groups, "synthetic-token")
	assert.NotContains(t, subscription.Providers+subscription.Groups, "synthetic-hk")
	assert.Equal(t, 2, subscription.NodeCount, "groups are not counted as nodes")

	localMihomoFixture(t, db)
	enableChainNode(t, nodes["HK"])
	plan := localChainPlan(t)
	assert.Equal(t, localMihomoNodeName(nodes["Front"].Id), plan.proxy(plan.Listeners[0].Proxy)["dialer-proxy"], "the provider override puts its nodes behind the front")

	// A provider that worked before and is down now changes nothing.
	remoteDown = true
	_, err = ImportClashSubscription(t.Context(), ClashSubscriptionImport{SubscriptionID: subscription.Id, Name: "Providers", Source: "file", Data: []byte(source)})
	var unavailable *ClashProviderUnavailableError
	require.ErrorAs(t, err, &unavailable)
	assert.Equal(t, "Remote", unavailable.Name)
	assert.Len(t, localChainPlan(t).Listeners, 1)
}
