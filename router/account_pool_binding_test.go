package router

import (
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Reuse the real session/router and disposable three-dialect fixture. The root
// mounts registerAccountPoolRoutes in production; this fixture calls that same
// registration explicitly until the root-owned api-router integration lands.
type accountPoolBindingFixture struct {
	*cpaFixture
	account *model.Account
	channel *model.Channel
}

func newAccountPoolBindingFixture(t *testing.T) *accountPoolBindingFixture {
	t.Helper()
	fixture := newCPAFixture(t)
	previousCache := common.MemoryCacheEnabled
	common.MemoryCacheEnabled = false
	t.Cleanup(func() { common.MemoryCacheEnabled = previousCache })
	require.NoError(t, fixture.database.AutoMigrate(&model.Channel{}, &model.Ability{}, &model.ChannelKeyEntry{},
		&model.ModelChannelPriority{}, &model.ModelKeyRoute{}, &model.ChannelCapacityPolicy{}, &model.ChannelCapacityParticipant{},
		&model.AccountQuotaPolicy{}, &model.CasbinRule{}, &model.AuthzRole{}))
	require.NoError(t, authz.Init(fixture.database))
	account, err := model.CreateAccount(t.Context(), model.AccountInput{
		Name: common.GetPointer("synthetic bound account"), Platform: common.GetPointer("anthropic"), Type: common.GetPointer("oauth"),
		Credentials: map[string]common.RawMessage{"access_token": common.RawMessage(`"synthetic-binding-private-access"`)},
	})
	require.NoError(t, err)
	channel := &model.Channel{Name: "staged binding", Type: constant.ChannelTypeAnthropic,
		Key: "synthetic-static-key-one\nsynthetic-static-key-two", Status: common.ChannelStatusManuallyDisabled,
		Models: "synthetic-model", Group: "default", Tag: common.GetPointer("pool-staging"),
		Setting: common.GetPointer(`{"proxy":"","unknown":{"large":9007199254740993,"flag":false}}`),
		ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2,
			MultiKeyStatusList: map[int]int{0: common.ChannelStatusManuallyDisabled}},
	}
	require.NoError(t, channel.Insert())
	t.Cleanup(func() { model.CacheRemoveChannel(channel.Id) })
	registerAccountPoolRoutes(fixture.engine.Group("/api"))
	return &accountPoolBindingFixture{cpaFixture: fixture, account: account, channel: channel}
}

func TestAccountPoolBindingResolverAndWeightedSelection(t *testing.T) {
	var pool dto.ChannelAccountPool
	require.NoError(t, common.UnmarshalJsonStr(`{"platform":"anthropic","account_ids":[3,1,2],"bindings":[{"account_id":1,"priority":0,"weight":2},{"account_id":2,"enabled":false},{"account_id":4,"weight":0}]}`, &pool))
	bindings, err := pool.NormalizedBindings()
	require.NoError(t, err)
	require.Len(t, bindings, 4)
	assert.Equal(t, []int{1, 2, 3, 4}, []int{bindings[0].AccountID, bindings[1].AccountID, bindings[2].AccountID, bindings[3].AccountID})
	require.NotNil(t, bindings[0].Priority)
	assert.Zero(t, *bindings[0].Priority)
	assert.False(t, *bindings[1].Enabled)
	assert.Zero(t, *bindings[3].Weight)
	*bindings[0].Priority = 99
	assert.Zero(t, *pool.Bindings[0].Priority, "normalization must detach scalar override pointers")
	encoded, err := common.Marshal(pool)
	require.NoError(t, err)
	assert.Contains(t, string(encoded), `"priority":0`)
	assert.Contains(t, string(encoded), `"enabled":false`)
	assert.Contains(t, string(encoded), `"weight":0`)

	now := time.Unix(1900000000, 0)
	accounts := []model.Account{
		{Id: 1, Platform: "anthropic", Type: "oauth", Status: "active", Schedulable: true, Priority: 50, LastUsedAt: 12},
		{Id: 2, Platform: "anthropic", Type: "oauth", Status: "active", Schedulable: true, Priority: 0},
		{Id: 3, Platform: "anthropic", Type: "setup-token", Status: "active", Schedulable: true, Priority: 0, LastUsedAt: 3},
		{Id: 4, Platform: "anthropic", Type: "oauth", Status: "active", Schedulable: true, Priority: 0},
		{Id: 5, Platform: "anthropic", Type: "oauth", Status: "disabled", Schedulable: true, Priority: 0},
	}
	candidates, err := service.AccountPoolBoundCandidates(accounts, &pool, now)
	require.NoError(t, err)
	require.Len(t, candidates, 2)
	assert.Equal(t, 3, candidates[0].Account.Id, "effective priority ties retain oldest-last-used ordering")
	assert.Equal(t, 1, candidates[1].Account.Id)
	assert.Equal(t, 50, candidates[1].Account.Priority, "channel override must not rewrite account defaults")
	assert.Zero(t, candidates[1].Priority)
	for ticket, want := range []int{3, 1, 1} {
		selected, err := service.DrawAccountPoolCandidate(candidates, ticket)
		require.NoError(t, err)
		assert.Equal(t, want, selected.Account.Id)
	}
	_, err = service.DrawAccountPoolCandidate(candidates, 3)
	assert.Error(t, err, "out-of-range tickets must not silently choose an account")
	candidates[0].Priority = 1
	selected, err := service.DrawAccountPoolCandidate(candidates, 0)
	require.NoError(t, err)
	assert.Equal(t, 1, selected.Account.Id, "higher numeric priorities never compete with the first tier")
	candidates[1].Weight = 0
	_, err = service.DrawAccountPoolCandidate(candidates, 0)
	assert.Error(t, err, "zero-weight first tier has no fallback to a lower tier")

	for _, body := range []string{
		`{"platform":"other","account_ids":[1]}`, `{"platform":"anthropic"}`, `{"platform":"anthropic","account_ids":[0]}`,
		`{"platform":"anthropic","account_ids":[1,1]}`, `{"platform":"anthropic","bindings":[{"account_id":1},{"account_id":1}]}`,
		`{"platform":"anthropic","bindings":[{"account_id":1,"priority":-1}]}`,
		`{"platform":"anthropic","bindings":[{"account_id":1,"weight":1000001}]}`,
	} {
		var invalid dto.ChannelAccountPool
		require.NoError(t, common.UnmarshalJsonStr(body, &invalid))
		_, err := invalid.NormalizedBindings()
		assert.Error(t, err, body)
	}
	legacy := service.AccountPoolCandidates(accounts, []int{1, 3}, "anthropic", now)
	require.Len(t, legacy, 2)
	assert.Equal(t, 3, legacy[0].Id)
	assert.Equal(t, 50, legacy[1].Priority, "the existing selector's ordering/defaults remain unchanged")
}

func TestAccountPoolStagingRootSessionCASAndPreservedSettings(t *testing.T) {
	fixture := newAccountPoolBindingFixture(t)
	path := fmt.Sprintf("/api/channel/%d/account_pool", fixture.channel.Id)
	response := fixture.request(t, http.MethodGet, path, fixture.browser, "", nil)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var result cpaHTTPResult[model.ChannelAccountPoolView]
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	require.True(t, result.Success)
	assert.Nil(t, result.Data.AccountPool)
	assert.False(t, result.Data.RelayReady)
	assert.Contains(t, response.Header().Get("Cache-Control"), "no-store")
	initialRevision := result.Data.Revision
	pool := &dto.ChannelAccountPool{Platform: "anthropic", AccountIDs: []int{fixture.account.Id},
		Bindings: []dto.ChannelAccountBinding{{AccountID: fixture.account.Id, Priority: common.GetPointer(0), Weight: common.GetPointer(2)}}}
	common.MemoryCacheEnabled = true
	response = fixture.request(t, http.MethodPut, path, fixture.browser, "", map[string]any{"revision": initialRevision, "account_pool": pool})
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	require.True(t, result.Success)
	assert.False(t, result.Data.RelayReady, "staging config is never advertised as live relay")
	assert.NotEqual(t, initialRevision, result.Data.Revision)
	stored, err := model.GetChannelById(fixture.channel.Id, true)
	require.NoError(t, err)
	assert.Contains(t, *stored.Setting, `9007199254740993`)
	assert.Contains(t, *stored.Setting, `"flag":false`)
	assert.Equal(t, fixture.channel.Key, stored.Key)
	cached, err := model.CacheGetChannel(stored.Id)
	require.NoError(t, err)
	assert.Equal(t, stored.Setting, cached.Setting)
	assert.Equal(t, common.ChannelStatusManuallyDisabled, cached.Status)
	before := *stored
	response = fixture.request(t, http.MethodPut, path, fixture.browser, "", map[string]any{"revision": initialRevision, "account_pool": nil})
	assert.Equal(t, http.StatusConflict, response.Code, response.Body.String())
	stored, err = model.GetChannelById(before.Id, true)
	require.NoError(t, err)
	assert.Equal(t, before, *stored, "stale pool CAS does not mutate config or allocation revisions")
	var successes int64
	require.NoError(t, fixture.database.Model(&model.AuditEventOutbox{}).Where("action = ? AND success = ? AND route = ?", "channel.update", true, "/api/channel/:id/account_pool").Count(&successes).Error)
	assert.EqualValues(t, 1, successes)

	for _, input := range []map[string]any{
		{"id": stored.Id, "name": "rename without settings"},
		{"id": stored.Id, "setting": `{"proxy":""}`},
		{"id": stored.Id, "setting": ""},
	} {
		response = fixture.request(t, http.MethodPut, "/api/channel/", fixture.browser, "", input)
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		require.Contains(t, response.Body.String(), `"success":true`)
		current, err := model.GetChannelAccountPool(t.Context(), stored.Id)
		require.NoError(t, err)
		assert.Equal(t, result.Data.Revision, current.Revision, "an old editor cannot implicitly clear bindings")
	}
	for _, body := range []map[string]any{
		{"revision": result.Data.Revision},
		{"revision": result.Data.Revision, "account_pool": map[string]any{"platform": "anthropic", "account_ids": []int{-1}}},
		{"revision": result.Data.Revision, "account_pool": map[string]any{"platform": "anthropic", "account_ids": []int{fixture.account.Id + 9999}}},
	} {
		response = fixture.request(t, http.MethodPut, path, fixture.browser, "", body)
		assert.Equal(t, http.StatusBadRequest, response.Code, response.Body.String())
	}
	response = fixture.request(t, http.MethodPut, path, fixture.browser, "", map[string]any{"revision": result.Data.Revision, "account_pool": nil})
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	assert.True(t, result.Success)
	assert.Nil(t, result.Data.AccountPool)
	for _, secret := range []string{"synthetic-binding-private-access", fixture.account.Credentials, fixture.channel.Key} {
		assert.NotContains(t, response.Body.String(), secret)
	}
}

func TestAccountPoolRootAuthorizationCoversGenericCreateEditAndCopy(t *testing.T) {
	fixture := newAccountPoolBindingFixture(t)
	admin := &model.User{Username: "binding-admin", Role: common.RoleAdminUser, Status: common.UserStatusEnabled, AuthVersion: 1, Group: "default", AffCode: "binding-admin"}
	require.NoError(t, fixture.database.Create(admin).Error)
	bundle, err := service.CreateLoginSession(admin.Id, "password", "127.0.0.1", "binding-admin")
	require.NoError(t, err)
	rootPAT := createAdminSurfacePAT(t, fixture.root.Id, authz.ChannelRead, authz.ChannelWrite, authz.ChannelSensitiveWrite)
	path := fmt.Sprintf("/api/channel/%d/account_pool", fixture.channel.Id)
	view, err := model.GetChannelAccountPool(t.Context(), fixture.channel.Id)
	require.NoError(t, err)
	pool := &dto.ChannelAccountPool{Platform: "anthropic", AccountIDs: []int{fixture.account.Id}}
	setting, err := common.Marshal(dto.ChannelSettings{AccountPool: pool})
	require.NoError(t, err)
	for _, identity := range []struct {
		credential string
		status int
	}{{"", http.StatusUnauthorized}, {bundle.AccessToken, http.StatusForbidden}, {rootPAT, http.StatusForbidden}} {
		for _, method := range []string{http.MethodGet, http.MethodPut} {
			response := fixture.request(t, method, path, identity.credential, "", map[string]any{"revision": view.Revision, "account_pool": pool})
			assert.Equal(t, identity.status, response.Code, response.Body.String())
			assert.Contains(t, response.Header().Get("Cache-Control"), "no-store")
		}
	}
	createBody := map[string]any{"mode": "single", "channel": map[string]any{"type": constant.ChannelTypeAnthropic,
		"name": "root-staging-created", "key": "synthetic-create-key", "status": common.ChannelStatusManuallyDisabled,
		"group": "default", "models": "synthetic-model", "setting": string(setting)}}
	for _, credential := range []string{bundle.AccessToken, rootPAT} {
		response := fixture.request(t, http.MethodPost, "/api/channel/", credential, "", createBody)
		assert.Equal(t, http.StatusForbidden, response.Code, response.Body.String())
		response = fixture.request(t, http.MethodPut, "/api/channel/", credential, "", map[string]any{"id": fixture.channel.Id, "setting": string(setting)})
		assert.Equal(t, http.StatusForbidden, response.Code, response.Body.String())
	}
	response := fixture.request(t, http.MethodPost, "/api/channel/", fixture.browser, "", createBody)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.Contains(t, response.Body.String(), `"success":true`)
	response = fixture.request(t, http.MethodPut, path, fixture.browser, "", map[string]any{"revision": view.Revision, "account_pool": pool})
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	copyPath := fmt.Sprintf("/api/channel/copy/%d", fixture.channel.Id)
	for _, credential := range []string{bundle.AccessToken, rootPAT} {
		response = fixture.request(t, http.MethodPost, copyPath, credential, "", nil)
		assert.Equal(t, http.StatusForbidden, response.Code, response.Body.String())
		response = fixture.request(t, http.MethodPut, "/api/channel/", credential, "", map[string]any{"id": fixture.channel.Id, "setting": `{"account_pool":null}`})
		assert.Equal(t, http.StatusForbidden, response.Code, response.Body.String())
	}
	response = fixture.request(t, http.MethodPost, copyPath, fixture.browser, "", nil)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.Contains(t, response.Body.String(), `"success":true`)
	response = fixture.request(t, http.MethodPut, "/api/channel/", fixture.browser, "", map[string]any{"id": fixture.channel.Id, "setting": `{"account_pool":null}`})
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.Contains(t, response.Body.String(), `"success":true`)
	view, err = model.GetChannelAccountPool(t.Context(), fixture.channel.Id)
	require.NoError(t, err)
	assert.Nil(t, view.AccountPool)
	_, err = model.RevokeUserSession(fixture.root.Id, fixture.identity.SessionID, "binding-test-revoked")
	require.NoError(t, err)
	response = fixture.request(t, http.MethodPut, path, fixture.browser, "", map[string]any{"revision": view.Revision, "account_pool": pool})
	assert.Equal(t, http.StatusUnauthorized, response.Code, response.Body.String())
}

func TestAccountPoolStagingRejectsEveryChannelEnableSurface(t *testing.T) {
	fixture := newAccountPoolBindingFixture(t)
	pool := &dto.ChannelAccountPool{Platform: "anthropic", AccountIDs: []int{fixture.account.Id}}
	view, err := model.GetChannelAccountPool(t.Context(), fixture.channel.Id)
	require.NoError(t, err)
	_, err = model.SetChannelAccountPool(t.Context(), fixture.channel.Id, view.Revision, pool, model.AuditEventDraft{})
	require.NoError(t, err)
	common.MemoryCacheEnabled = true
	require.NoError(t, model.RefreshChannelRouting(fixture.channel.Id))
	before, err := model.GetChannelById(fixture.channel.Id, true)
	require.NoError(t, err)
	ordinary := &model.Channel{Name: "non-pool tagged", Type: constant.ChannelTypeOpenAI, Key: "synthetic-tag-key", Group: "default",
		Models: "synthetic-model", Status: common.ChannelStatusManuallyDisabled, Tag: fixture.channel.Tag}
	require.NoError(t, ordinary.Insert())
	t.Cleanup(func() { model.CacheRemoveChannel(ordinary.Id) })
	for _, route := range []struct{ path string; body any }{
		{fmt.Sprintf("/api/channel/%d/status", before.Id), map[string]any{"status": common.ChannelStatusEnabled}},
		{"/api/channel/status/batch", map[string]any{"ids": []int{before.Id}, "status": common.ChannelStatusEnabled}},
		{"/api/channel/tag/enabled", map[string]any{"tag": *fixture.channel.Tag}},
		{"/api/channel/multi_key/manage", map[string]any{"channel_id": before.Id, "action": "enable_all_keys", "expected_revision": before.ChannelInfo.KeyEntryRevision}},
	} {
		response := fixture.request(t, http.MethodPost, route.path, fixture.browser, "", route.body)
		assert.NotEqual(t, http.StatusNotFound, response.Code, route.path)
		assert.Contains(t, response.Body.String(), `"success":false`, route.path)
		current, err := model.GetChannelById(before.Id, true)
		require.NoError(t, err)
		assert.Equal(t, *before, *current, route.path+" must not change allocations/status")
		cached, err := model.CacheGetChannel(before.Id)
		require.NoError(t, err)
		assert.Equal(t, common.ChannelStatusManuallyDisabled, cached.Status)
	}
	other, err := model.GetChannelById(ordinary.Id, true)
	require.NoError(t, err)
	assert.Equal(t, common.ChannelStatusManuallyDisabled, other.Status, "mixed tag failure is atomic")
	changed, err := model.UpdateChannelStatusAtomic(before.Id, common.ChannelStatusEnabled, "synthetic manual")
	assert.Error(t, err)
	assert.False(t, changed)
	assert.False(t, model.UpdateChannelStatus(before.Id, "", common.ChannelStatusEnabled, "synthetic automatic"))
	selected, ok := before.ChannelAllocationByPosition(0)
	require.True(t, ok)
	assert.False(t, model.UpdateChannelAllocationStatusChecked(t.Context(), selected, common.ChannelStatusEnabled, "synthetic health", nil))
	_, err = model.MutateChannelKeyEntries(t.Context(), before.Id, before.ChannelInfo.KeyEntryRevision,
		func(_ *gorm.DB, _ *model.Channel, entries []model.ChannelKeyEntry) ([]model.ChannelKeyEntry, []model.ChannelKeyEntry, error) {
			entries[0].Status = common.ChannelStatusEnabled
			return entries, nil, nil
		})
	assert.Error(t, err, "allocation management must not enable a staged key even while the channel is disabled")
	view, err = model.GetChannelAccountPool(t.Context(), before.Id)
	require.NoError(t, err)
	_, err = model.SetChannelAccountPool(t.Context(), before.Id, view.Revision, nil, model.AuditEventDraft{})
	require.NoError(t, err)
	changed, err = model.UpdateChannelStatusAtomic(before.Id, common.ChannelStatusEnabled, "synthetic after clear")
	require.NoError(t, err)
	assert.True(t, changed, "clearing the pool restores the ordinary provider path")
}

func TestAccountPoolGenericSavePreservesConcurrentBindingAndNonPoolIsolation(t *testing.T) {
	fixture := newAccountPoolBindingFixture(t)
	second, err := model.CreateAccount(t.Context(), model.AccountInput{
		Name: common.GetPointer("newer binding"), Platform: common.GetPointer("anthropic"), Type: common.GetPointer("oauth"),
		Credentials: map[string]common.RawMessage{"access_token": common.RawMessage(`"synthetic-newer-access"`)},
	})
	require.NoError(t, err)
	view, err := model.GetChannelAccountPool(t.Context(), fixture.channel.Id)
	require.NoError(t, err)
	_, err = model.SetChannelAccountPool(t.Context(), fixture.channel.Id, view.Revision,
		&dto.ChannelAccountPool{Platform: "anthropic", AccountIDs: []int{fixture.account.Id}}, model.AuditEventDraft{})
	require.NoError(t, err)
	old, err := model.GetChannelById(fixture.channel.Id, true)
	require.NoError(t, err)
	newSetting, err := common.Marshal(dto.ChannelSettings{AccountPool: &dto.ChannelAccountPool{Platform: "anthropic", AccountIDs: []int{second.Id}}})
	require.NoError(t, err)
	var replaced atomic.Bool
	const callback = "test:replace_binding_after_unlocked_read"
	require.NoError(t, fixture.database.Callback().Query().After("gorm:after_query").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Schema == nil || tx.Statement.Schema.ModelType != reflect.TypeFor[model.Channel]() {
			return
		}
		if _, inTransaction := tx.Statement.ConnPool.(gorm.TxCommitter); inTransaction || !replaced.CompareAndSwap(false, true) {
			return
		}
		require.NoError(t, fixture.database.Session(&gorm.Session{Logger: logger.Discard}).Model(&model.Channel{}).
			Where("id = ?", old.Id).Update("setting", string(newSetting)).Error)
	}))
	response := fixture.request(t, http.MethodPut, "/api/channel/", fixture.browser, "", map[string]any{"id": old.Id, "name": "keep concurrent binding", "setting": *old.Setting})
	require.NoError(t, fixture.database.Callback().Query().Remove(callback))
	require.True(t, replaced.Load())
	require.Contains(t, response.Body.String(), `"success":true`)
	view, err = model.GetChannelAccountPool(t.Context(), old.Id)
	require.NoError(t, err)
	assert.Equal(t, []int{second.Id}, view.AccountPool.AccountIDs, "unchanged submitted pool is not stale edit intent")
	ordinary := &model.Channel{Name: "normal channel", Type: constant.ChannelTypeOpenAI, Key: "synthetic-normal-key", Group: "default", Models: "normal-model", Status: common.ChannelStatusEnabled}
	require.NoError(t, ordinary.Insert())
	const noAccountReads = "test:nonpool_no_accounts"
	var accountReads atomic.Int32
	require.NoError(t, fixture.database.Callback().Query().Before("gorm:query").Register(noAccountReads, func(tx *gorm.DB) {
		if tx.Statement.Table == "accounts" || tx.Statement.Table == "account_quota_policies" {
			accountReads.Add(1)
			_ = tx.AddError(errors.New("unexpected account storage read"))
		}
	}))
	t.Cleanup(func() { assert.NoError(t, fixture.database.Callback().Query().Remove(noAccountReads)) })
	response = fixture.request(t, http.MethodPut, "/api/channel/", fixture.browser, "", map[string]any{"id": ordinary.Id, "name": "ordinary rename"})
	require.Contains(t, response.Body.String(), `"success":true`)
	_, err = model.GetChannelAccountPool(t.Context(), ordinary.Id)
	require.NoError(t, err)
	assert.Zero(t, accountReads.Load(), "legacy channels never touch account/policy storage")
}

func TestAccountQuotaPolicyNativeHysteresisAndUnknownEvidence(t *testing.T) {
	now := time.Unix(1900000000, 0)
	rules := []model.AccountQuotaRule{{BucketID: "five_hour", Unit: "percent", PauseBelow: 10, ResumeAbove: common.GetPointer(20.0)},
		{BucketID: "credits", Unit: "credits", PauseBelow: 5}}
	for _, scenario := range []struct {
		name string
		paused bool
		buckets []model.AccountQuotaObservation
		want string
	}{
		{"low known wins over unknown sibling", false, []model.AccountQuotaObservation{{BucketID: "five_hour", Unit: "percent", State: "known", Remaining: common.GetPointer(0.0)}}, model.AccountQuotaStatePaused},
		{"all strictly above resumes", true, []model.AccountQuotaObservation{{BucketID: "five_hour", Unit: "percent", State: "known", Remaining: common.GetPointer(21.0)}, {BucketID: "credits", Unit: "credits", State: "known", Remaining: common.GetPointer(6.0)}}, model.AccountQuotaStateActive},
		{"at resume threshold stays paused", true, []model.AccountQuotaObservation{{BucketID: "five_hour", Unit: "percent", State: "known", Remaining: common.GetPointer(20.0)}, {BucketID: "credits", Unit: "credits", State: "known", Remaining: common.GetPointer(6.0)}}, model.AccountQuotaStatePaused},
		{"partial cannot prove recovery", true, []model.AccountQuotaObservation{{BucketID: "five_hour", Unit: "percent", State: "partial", Remaining: common.GetPointer(99.0)}, {BucketID: "credits", Unit: "credits", State: "known", Remaining: common.GetPointer(6.0)}}, model.AccountQuotaStatePaused},
		{"expired reset never invents balance", true, []model.AccountQuotaObservation{{BucketID: "five_hour", Unit: "percent", State: "known", Remaining: common.GetPointer(99.0), ResetAt: common.GetPointer(now.Unix() - 1)}, {BucketID: "credits", Unit: "credits", State: "known", Remaining: common.GetPointer(6.0)}}, model.AccountQuotaStatePaused},
		{"failed refresh preserves pause", true, []model.AccountQuotaObservation{{BucketID: "five_hour", Unit: "percent", State: "error"}}, model.AccountQuotaStatePaused},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			state, err := service.EvaluateAccountQuotaPolicy(rules, scenario.buckets, scenario.paused, now)
			require.NoError(t, err)
			assert.Equal(t, scenario.want, state)
		})
	}
	_, err := service.EvaluateAccountQuotaPolicy(rules, []model.AccountQuotaObservation{
		{BucketID: "credits", Unit: "credits", State: "known", Remaining: common.GetPointer(7.0)},
		{BucketID: "credits", Unit: "credits", State: "known", Remaining: common.GetPointer(0.0)},
	}, true, now)
	assert.Error(t, err, "ambiguous duplicated bucket evidence is invalid")
}

func TestAccountQuotaPolicyCASPreservesManualDisableAndRollsBackAudit(t *testing.T) {
	fixture := newAccountPoolBindingFixture(t)
	account, err := model.UpdateAccount(t.Context(), fixture.account.Id, model.AccountInput{Status: common.GetPointer("disabled"), Schedulable: common.GetPointer(false)})
	require.NoError(t, err)
	policy, err := model.GetAccountQuotaPolicy(t.Context(), account.Id)
	require.NoError(t, err)
	assert.Empty(t, policy.Revision)
	rules := []model.AccountQuotaRule{{BucketID: "credits", Unit: "credits", PauseBelow: 5, ResumeAbove: common.GetPointer(10.0)}}
	audit := model.AuditEventDraft{EventId: common.NewRequestId(), Category: model.AuditCategoryOperation, Action: "channel.update", ActorUserId: fixture.root.Id,
		ActorUsername: fixture.root.Username, ActorRole: common.RoleRootUser, Success: true, Status: http.StatusOK, ParamsJson: `{"changed_fields":["quota_policy"]}`}
	policy, err = model.SetAccountQuotaPolicy(t.Context(), account.Id, "", rules, audit)
	require.NoError(t, err)
	assert.NotEmpty(t, policy.Revision)
	_, err = model.SetAccountQuotaPolicy(t.Context(), account.Id, "", rules, model.AuditEventDraft{})
	assert.ErrorIs(t, err, model.ErrAccountConflict)
	initial := *policy
	policy, err = model.ApplyAccountQuotaObservation(t.Context(), account, policy.Revision,
		[]model.AccountQuotaObservation{{BucketID: "credits", Unit: "credits", State: "known", Remaining: common.GetPointer(0.0)}}, 100)
	require.NoError(t, err)
	assert.Equal(t, model.AccountQuotaStatePaused, policy.State)
	assert.Positive(t, policy.PausedAt)
	_, err = model.ApplyAccountQuotaObservation(t.Context(), account, initial.Revision,
		[]model.AccountQuotaObservation{{BucketID: "credits", Unit: "credits", State: "known", Remaining: common.GetPointer(99.0)}}, 100)
	assert.ErrorIs(t, err, model.ErrAccountConflict, "same-second old observation cannot undo a later pause")
	for _, change := range []func(*model.Account){
		func(row *model.Account) { row.Credentials += "x" }, func(row *model.Account) { row.Platform = "openai" },
		func(row *model.Account) { row.Type = "setup-token" }, func(row *model.Account) { row.ProxyId = common.GetPointer(12) },
		func(row *model.Account) { row.ImportData = "obsolete import" }, func(row *model.Account) { row.UsageSnapshot = "obsolete snapshot" },
		func(row *model.Account) { row.UsageFetchedAt = 1 },
	} {
		obsolete := *account
		change(&obsolete)
		_, err := model.ApplyAccountQuotaObservation(t.Context(), &obsolete, policy.Revision, nil, 101)
		assert.ErrorIs(t, err, model.ErrAccountConflict)
	}
	beforeFailure := *policy
	const callback = "test:quota_policy_audit_failure"
	require.NoError(t, fixture.database.Callback().Create().Before("gorm:create").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Table == "audit_event_outbox" {
			_ = tx.AddError(errors.New("synthetic-binding-private-access private driver detail"))
		}
	}))
	audit.EventId = common.NewRequestId()
	_, err = model.SetAccountQuotaPolicy(t.Context(), account.Id, policy.Revision, nil, audit)
	require.NoError(t, fixture.database.Callback().Create().Remove(callback))
	assert.ErrorIs(t, err, model.ErrAccountStorage)
	assert.NotContains(t, err.Error(), "synthetic-binding-private-access")
	policy, err = model.GetAccountQuotaPolicy(t.Context(), account.Id)
	require.NoError(t, err)
	assert.Equal(t, beforeFailure, *policy)
	policy, err = model.ApplyAccountQuotaObservation(t.Context(), account, policy.Revision,
		[]model.AccountQuotaObservation{{BucketID: "credits", Unit: "credits", State: "partial", Remaining: common.GetPointer(99.0)}}, 101)
	require.NoError(t, err)
	assert.Equal(t, model.AccountQuotaStatePaused, policy.State)
	policy, err = model.ApplyAccountQuotaObservation(t.Context(), account, policy.Revision,
		[]model.AccountQuotaObservation{{BucketID: "credits", Unit: "credits", State: "known", Remaining: common.GetPointer(11.0)}}, 102)
	require.NoError(t, err)
	assert.Equal(t, model.AccountQuotaStateActive, policy.State)
	assert.Zero(t, policy.PausedAt)
	stored, err := model.GetAccount(t.Context(), account.Id)
	require.NoError(t, err)
	assert.Equal(t, *account, *stored, "quota recovery never rewrites any manually controlled account field")
	assert.Empty(t, service.AccountPoolCandidates([]model.Account{*stored}, []int{stored.Id}, "anthropic", time.Now()))
	assert.NotContains(t, fixture.logs.String(), "synthetic-binding-private-access")
	beforeMigration := *policy
	for range 2 {
		require.NoError(t, fixture.database.AutoMigrate(&model.AccountQuotaPolicy{}))
	}
	policy, err = model.GetAccountQuotaPolicy(t.Context(), account.Id)
	require.NoError(t, err)
	assert.Equal(t, beforeMigration, *policy, "repeat schema migration preserves pause history and revision")
	duplicate := *policy
	assert.Error(t, fixture.database.Session(&gorm.Session{Logger: logger.Discard}).Create(&duplicate).Error, "one policy owns each account ID")
}

func TestAccountPoolStagingRejectsEnabledOrWrongPlatformCreate(t *testing.T) {
	fixture := newAccountPoolBindingFixture(t)
	for _, scenario := range []struct{ kind, status int; platform string }{
		{constant.ChannelTypeAnthropic, common.ChannelStatusEnabled, "anthropic"},
		{constant.ChannelTypeAnthropic, common.ChannelStatusAutoDisabled, "anthropic"},
		{constant.ChannelTypeOpenAI, common.ChannelStatusManuallyDisabled, "anthropic"},
		{constant.ChannelTypeAnthropic, common.ChannelStatusManuallyDisabled, "openai"},
	} {
		setting, err := common.Marshal(dto.ChannelSettings{AccountPool: &dto.ChannelAccountPool{Platform: scenario.platform, AccountIDs: []int{fixture.account.Id}}})
		require.NoError(t, err)
		response := fixture.request(t, http.MethodPost, "/api/channel/", fixture.browser, "", map[string]any{"mode": "single", "channel": map[string]any{
			"name": "invalid staged create", "key": "synthetic-invalid-create-key", "type": scenario.kind, "status": scenario.status,
			"group": "default", "models": "synthetic-model", "setting": string(setting),
		}})
		assert.Contains(t, response.Body.String(), `"success":false`, response.Body.String())
	}
	var count int64
	require.NoError(t, fixture.database.Model(&model.Channel{}).Where("name = ?", "invalid staged create").Count(&count).Error)
	assert.Zero(t, count)
	var empty dto.ChannelSettings
	require.NoError(t, common.UnmarshalJsonStr(`{"proxy":""}`, &empty))
	encoded, err := common.Marshal(empty)
	require.NoError(t, err)
	assert.NotContains(t, strings.ToLower(string(encoded)), "account_pool", "old channel JSON keeps the new setting absent")
}
