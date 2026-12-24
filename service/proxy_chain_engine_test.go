package service

import (
	"strconv"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Synthetic subscription: Front is the front node, Landing dials through it.
const chainSubscriptionFixture = `proxies:
  - {name: Front, type: ss, server: front.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-front}
  - {name: Landing, type: ss, server: landing.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-landing, dialer-proxy: Front}
proxy-groups:
  - {name: Auto, type: url-test, proxies: [Landing, Front]}
  - {name: Choice, type: select, proxies: [Landing, Front, DIRECT]}
  - {name: Failover, type: fallback, proxies: [Landing, Front]}
  - {name: Balanced, type: load-balance, proxies: [Front, Landing]}
`

func chainNodesByName(t *testing.T, db *gorm.DB, subscriptionID int) (map[string]model.ProxyNode, []model.ProxyNode) {
	t.Helper()
	var nodes []model.ProxyNode
	require.NoError(t, db.Where("subscription_id = ?", subscriptionID).Order("id").Find(&nodes).Error)
	byName := map[string]model.ProxyNode{}
	for _, node := range nodes {
		byName[node.Name] = node
	}
	return byName, nodes
}

func TestManagedProxyClashEngineEnablesFrontWithLanding(t *testing.T) {
	db := managedProxyStoreFixture(t)
	result, err := ImportClashSubscription(t.Context(), ClashSubscriptionImport{Name: "Chain", Source: "file", Data: []byte(chainSubscriptionFixture)})
	require.NoError(t, err)
	localMihomoFixture(t, db)
	byName, _ := chainNodesByName(t, db, result.SubscriptionID)
	require.Contains(t, byName, "Front")
	require.Contains(t, byName, "Landing")
	require.False(t, byName["Front"].Enabled)

	// Enabling the landing node brings its front node up in the same call.
	enabled, err := model.SetProxyNodeEnabled(t.Context(), byName["Landing"].Id, true)
	require.NoError(t, err)
	assert.True(t, enabled.Enabled)
	storedFront, err := model.GetProxyNode(t.Context(), byName["Front"].Id)
	require.NoError(t, err)
	assert.True(t, storedFront.Enabled, "enabling a landing node enables its front")
	assert.NotNil(t, storedFront.ListenerPort)

	// The front node stays registered as an endpoint but is not a bindable
	// egress exit: it exists only as the landing node's chain dependency.
	var endpoint model.EgressEndpoint
	require.NoError(t, db.Where("kind = ? AND source_key = ?", model.EgressEndpointKindMihomoNode, strconv.Itoa(storedFront.Id)).First(&endpoint).Error)
	assert.False(t, endpoint.Enabled, "a chain dependency is not a bindable egress exit")
}

func TestManagedProxyClashEngineRejectsLandingWhenFrontUnavailable(t *testing.T) {
	db := managedProxyStoreFixture(t)
	const yamlData = `proxies:
  - {name: Landing, type: ss, server: landing.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-landing, dialer-proxy: Nowhere}
`
	result, err := ImportClashSubscription(t.Context(), ClashSubscriptionImport{Name: "Broken", Source: "file", Data: []byte(yamlData)})
	require.NoError(t, err)
	localMihomoFixture(t, db)
	byName, _ := chainNodesByName(t, db, result.SubscriptionID)
	_, err = model.SetProxyNodeEnabled(t.Context(), byName["Landing"].Id, true)
	require.Error(t, err, "a landing node without a resolvable front must not enable")
	var stored model.ProxyNode
	require.NoError(t, db.First(&stored, byName["Landing"].Id).Error)
	assert.False(t, stored.Enabled, "the landing node stays disabled so it cannot dial directly")
}

func TestManagedProxyClashEngineGroupTypesAndSelectPersist(t *testing.T) {
	db := managedProxyStoreFixture(t)
	result, err := ImportClashSubscription(t.Context(), ClashSubscriptionImport{Name: "Groups", Source: "file", Data: []byte(chainSubscriptionFixture)})
	require.NoError(t, err)
	localMihomoFixture(t, db)
	byName, _ := chainNodesByName(t, db, result.SubscriptionID)
	_, err = model.SetProxyNodeEnabled(t.Context(), byName["Landing"].Id, true)
	require.NoError(t, err)

	var groups []model.EgressGroup
	require.NoError(t, db.Where("source_subscription_id = ?", result.SubscriptionID).Order("id").Find(&groups).Error)
	kinds := map[string]string{}
	groupsByName := map[string]model.EgressGroup{}
	for _, group := range groups {
		kinds[group.SourceName] = group.Kind
		groupsByName[group.SourceName] = group
	}
	assert.Equal(t, "url-test", kinds["Auto"])
	assert.Equal(t, "select", kinds["Choice"])
	assert.Equal(t, "fallback", kinds["Failover"])
	assert.Equal(t, "load-balance", kinds["Balanced"])

	// The select choice is written to the group row, so every replica and a
	// restart read the same value.
	choice := groupsByName["Choice"]
	updated, err := model.SelectEgressGroupMember(t.Context(), choice.Id, "Front", false)
	require.NoError(t, err)
	assert.Equal(t, "Front", updated.Selected)
	var reloaded model.EgressGroup
	require.NoError(t, db.First(&reloaded, choice.Id).Error)
	assert.Equal(t, "Front", reloaded.Selected, "the select choice persists across reads")

	// Engine definitions keep the source types and carry the stored choice.
	nodeIDsByGroup := map[int][]int{}
	var members []model.EgressGroupMember
	require.NoError(t, db.Find(&members).Error)
	var endpoints []model.EgressEndpoint
	require.NoError(t, db.Where("kind = ?", model.EgressEndpointKindMihomoNode).Find(&endpoints).Error)
	nodeByEndpoint := map[int]int{}
	for _, endpoint := range endpoints {
		if id, convErr := strconv.Atoi(endpoint.SourceKey); convErr == nil {
			nodeByEndpoint[endpoint.Id] = id
		}
	}
	for _, member := range members {
		if id, ok := nodeByEndpoint[member.EndpointId]; ok {
			nodeIDsByGroup[member.GroupId] = append(nodeIDsByGroup[member.GroupId], id)
		}
	}
	nodeByID := map[int]model.ProxyNode{}
	var storedNodes []model.ProxyNode
	require.NoError(t, db.Where("subscription_id = ?", result.SubscriptionID).Find(&storedNodes).Error)
	for _, node := range storedNodes {
		if node.Enabled {
			nodeByID[node.Id] = node
		}
	}
	assert.Len(t, nodeByID, 2, "both the front and the landing node are enabled")
	require.NoError(t, db.Where("source_subscription_id = ?", result.SubscriptionID).Order("id").Find(&groups).Error)
	for _, group := range groups {
		assert.Len(t, nodeIDsByGroup[group.Id], 2, "group %s keeps both enabled nodes", group.SourceName)
	}
	definitions := buildClashEngineGroupDefinitions(groups, nodeIDsByGroup, nodeByID, nil, nil)
	byKind := map[string]map[string]any{}
	for _, definition := range definitions {
		byKind[definition["type"].(string)] = definition
	}
	assert.Contains(t, byKind, "url-test")
	assert.Contains(t, byKind, "fallback")
	assert.Contains(t, byKind, "load-balance")
	selectDefinition, ok := byKind["select"]
	require.True(t, ok)
	assert.Equal(t, engineNodeName(byName["Front"].Id), selectDefinition["selected"], "the selected member is emitted as its engine proxy name")
}


func TestManagedProxyClashEngineRefusesLandingWhenFrontDisabled(t *testing.T) {
	db := managedProxyStoreFixture(t)
	result, err := ImportClashSubscription(t.Context(), ClashSubscriptionImport{Name: "Chain", Source: "file", Data: []byte(chainSubscriptionFixture)})
	require.NoError(t, err)
	localMihomoFixture(t, db)
	byName, _ := chainNodesByName(t, db, result.SubscriptionID)
	// The landing node is enabled in the snapshot while its front is off: the
	// engine plan must refuse it instead of letting it dial directly.
	landing := byName["Landing"]
	landing.Enabled = true
	port := 9001
	landing.ListenerPort = &port
	snapshot := &model.ProxyMihomoSnapshot{Nodes: []model.ProxyNode{landing}}
	_, waitingFor, err := clashChainFronts(t.Context(), snapshot)
	require.NoError(t, err)
	assert.Contains(t, waitingFor, landing.Id, "a landing node whose front is off is refused")
}

func TestManagedProxyClashEngineProviderMembersRespectFilters(t *testing.T) {
	groups := []model.EgressGroup{{Id: 1, Kind: "url-test", SourceName: "Auto"}}
	portA, portB := 9001, 9002
	nodes := map[int]model.ProxyNode{
		1: {Id: 1, Name: "HK-01", Supported: true, Enabled: true, ListenerPort: &portA},
		2: {Id: 2, Name: "US-01", Supported: true, Enabled: true, ListenerPort: &portB},
	}
	members := map[int][]int{1: {1, 2}}
	providers := map[string][]string{"Auto": {"engine_provider_a_b"}}
	definitions := buildClashEngineGroupDefinitions(groups, members, nodes, providers, nil)
	require.Len(t, definitions, 1)
	assert.Equal(t, "url-test", definitions[0]["type"])
	assert.Equal(t, []string{engineNodeName(1), engineNodeName(2), "engine_provider_a_b"}, definitions[0]["proxies"])
}
