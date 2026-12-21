package requestplugin

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"math/rand/v2"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/pkg/requestpatch"
	"github.com/QuantumNous/new-api/plugins"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/request_plugin_setting"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"golang.org/x/image/webp"
	"gorm.io/gorm"
)

// stagePlugin runs every stage as its instance config says: throw, allocate
// without bound, reject at a stage, return the effects listed for the stage,
// or echo what it saw.
const stagePlugin = `export const meta = {apiVersion: 1, key: "rp-stages", name: "Stages", version: "1.2.3", author: {name: "Test"}};
function run(ctx, req) {
  const c = ctx.config;
  if (c.throw === ctx.stage) throw new Error("secret plugin detail");
  if (c.alloc === ctx.stage) { const kept = []; for (;;) kept.push([c]); }
  if (c.reject === ctx.stage) return {action: "reject", code: "blocked.test", message: "Blocked here"};
  let effects = (c.effects && c.effects[ctx.stage]) || [];
  if (c.echo === ctx.stage) {
    effects = effects.concat([{type: "json.patch", ops: [{op: "add", path: "/echo_" + ctx.instance.id, value: {
      format: ctx.format, channel: ctx.channel || null, upstreamModel: ctx.upstreamModel || null,
      headers: req.headers || null, media: req.media || null}}]}]);
  }
  const result = {action: "continue", effects, findings: [{rule: "r1", category: "test", count: 2}]};
  if (c.notice) result.notice = c.notice;
  return result;
}
export function ingress(ctx, req) { return run(ctx, req); }
export function request(ctx, req) { return run(ctx, req); }
export function outbound(ctx, req) { return run(ctx, req); }
export function egress(ctx, req) { return run(ctx, req); }`

// optionalPlugin is stagePlugin declaring meta.optional: a request skips its
// failing instances.
var optionalPlugin = strings.Replace(stagePlugin, `key: "rp-stages", name: "Stages",`, `key: "rp-optional", name: "Optional", optional: true,`, 1)

// egressPlugin exports egress alone.
const egressPlugin = `export const meta = {apiVersion: 1, key: "rp-egress", name: "Egress", version: "1.0.0", author: {name: "Test"}};
export function egress() { return {action: "continue"}; }`

// The two plugins below are the request-filter key, whose configSchema carries
// the review fields. A hook busy until the engine stops it fails as class
// "timeout", exactly as a filter whose own scan or review overruns does, so
// the host's release policy can be tested without waiting for the real one.
const filterTimeoutMeta = `export const meta = {apiVersion: 1, key: "request-filter", name: "Filter", version: "1.0.0", author: {name: "Test"},`
const filterTimeoutSchema = `configSchema: {type: "object", properties: {
  keywords: {type: "string", format: "keywords", title: "Keywords", default: ""},
  reviewEnabled: {type: "boolean", title: "Review", default: false},
  reviewModel: {type: "string", title: "Model", default: "deepseek-v4.1-flash"},
  reviewFailurePolicy: {type: "string", title: "Failure", enum: ["reject", "allow"], default: "reject"}}}};`

// filterTimeoutPlugin spins until the engine's call timeout interrupts it.
const filterTimeoutPlugin = filterTimeoutMeta + filterTimeoutSchema + `
export function ingress() { for (;;) {} }`

// optionalTimeoutPlugin declares meta.optional, so the host skips it instead.
var optionalTimeoutPlugin = strings.Replace(filterTimeoutPlugin, `version: "1.0.0",`, `version: "1.0.0", optional: true,`, 1)

// setupFilterTimeoutPlugin registers the filter stub with a short call
// timeout and the given list, so a timeout is reached in milliseconds.
func setupFilterTimeoutPlugin(t *testing.T, instances string) {
	t.Helper()
	require.NoError(t, i18n.Init())
	plugin, err := jsplugin.DefaultRegistry.Register(filterTimeoutPlugin, jsplugin.Options{Timeout: 20 * time.Millisecond})
	require.NoError(t, err)
	t.Cleanup(func() { _ = jsplugin.DefaultRegistry.Unregister(plugin.Meta.Key) })
	setInstances(t, instances)
}

func setupOptionalFilterTimeoutPlugin(t *testing.T, instances string) {
	t.Helper()
	require.NoError(t, i18n.Init())
	plugin, err := jsplugin.DefaultRegistry.Register(optionalTimeoutPlugin, jsplugin.Options{Timeout: 20 * time.Millisecond})
	require.NoError(t, err)
	t.Cleanup(func() { _ = jsplugin.DefaultRegistry.Unregister(plugin.Meta.Key) })
	setInstances(t, instances)
}

func setupPlugins(t *testing.T, instances string) {
	t.Helper()
	require.NoError(t, i18n.Init())
	for _, source := range []string{stagePlugin, optionalPlugin, egressPlugin} {
		plugin, err := jsplugin.DefaultRegistry.Register(source, jsplugin.Options{})
		require.NoError(t, err)
		t.Cleanup(func() { _ = jsplugin.DefaultRegistry.Unregister(plugin.Meta.Key) })
	}
	setInstances(t, instances)
}

func setInstances(t *testing.T, instances string) {
	t.Helper()
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{request_plugin_setting.InstancesOption: instances}))
	t.Cleanup(func() {
		require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{request_plugin_setting.InstancesOption: "[]"}))
	})
}

func newContext(body, group string) *gin.Context {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("group", group)
	return c
}

func newInfo(bound ...string) *relaycommon.RelayInfo {
	return &relaycommon.RelayInfo{
		OriginModelName: "gpt",
		RelayFormat:     types.RelayFormatOpenAI,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelId: 7, ChannelType: 1, UpstreamModelName: "gpt-up",
			ChannelSetting: dto.ChannelSettings{RequestPlugins: bound},
		},
	}
}

func stepOf(t *testing.T, steps []relaycommon.RequestPluginStep, instance, stage string) relaycommon.RequestPluginStep {
	t.Helper()
	for _, step := range steps {
		if step.Instance == instance && step.Stage == stage {
			return step
		}
	}
	t.Fatalf("no %s step of %s", stage, instance)
	return relaycommon.RequestPluginStep{}
}

func newReviewToken(t *testing.T, key string) *model.Token {
	t.Helper()
	previous := model.DB
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	model.DB = db
	t.Cleanup(func() { model.DB = previous; assert.NoError(t, pool.Close()) })
	require.NoError(t, db.AutoMigrate(&model.Token{}, &model.User{}))
	owner := &model.User{Username: "review-owner", Role: common.RoleRootUser, Status: common.UserStatusEnabled, Group: "default"}
	require.NoError(t, db.Create(owner).Error)
	token := &model.Token{UserId: owner.Id, Key: key, Name: "review", RemainQuota: 100}
	require.NoError(t, db.Create(token).Error)
	return token
}

func TestSiteReviewCachePolicyAndOriginatingUserLimit(t *testing.T) {
	previousRedis := common.RedisEnabled
	common.RedisEnabled = false
	previousRelay := reviewRelay.Load()
	t.Cleanup(func() { common.RedisEnabled = previousRedis; reviewRelay.Store(previousRelay) })
	token := newReviewToken(t, "SyntheticReviewCacheCredential1234567890")
	instance := request_plugin_setting.Instance{ID: "cache-review", Plugin: "request-filter", ReviewOwnerID: token.UserId, Enabled: true}
	makePlan := func(policy string) *Plan {
		encoded, err := common.Marshal(map[string]any{"reviewEnabled": true, "reviewModel": "cache-model", "reviewFailurePolicy": policy, "reviewTokenId": token.Id})
		require.NoError(t, err)
		instance.Config = encoded
		return &Plan{instances: []request_plugin_setting.Instance{instance}}
	}
	calls := 0
	SetReviewRelayFunc(func(ctx context.Context, credential []byte, request jsplugin.ReviewModelRequest) jsplugin.ReviewModelResult {
		if err := common.SiteReviewFrom(common.WithSiteReviewCall(ctx, "cache-source", request.Model)).ClaimDispatch(); err != nil {
			return jsplugin.ReviewFailure("rate_limited")
		}
		assert.True(t, string(credential) == "SyntheticReviewCacheCredential1234567890", "only host receives the usable credential")
		calls++
		return jsplugin.ReviewModelResult{Verdict: "allowed", Category: "none"}
	})
	userID := 812341
	reviewCosts.Lock()
	reviewCosts.verdicts = map[[32]byte]reviewCacheEntry{}
	delete(reviewCosts.users, userID)
	reviewCosts.Unlock()
	t.Cleanup(func() {
		reviewCosts.Lock()
		reviewCosts.verdicts = map[[32]byte]reviewCacheEntry{}
		delete(reviewCosts.users, userID)
		delete(reviewCosts.users, userID+1)
		reviewCosts.Unlock()
	})
	request := jsplugin.ReviewModelRequest{Endpoint: "/v1/chat/completions", Model: "cache-model", SystemPrompt: "policy", Text: "unique selected text", MaxTokens: 32, Temperature: 0, TimeoutMS: 5000}
	calling := jsplugin.TransformContext{User: jsplugin.TransformUser{ID: userID}, Instance: jsplugin.TransformInstance{ID: instance.ID}}
	plan := makePlan("reject")
	for i := range 2 {
		request.Truncated = i == 1
		result, err := plan.reviewModel(t.Context(), calling, request)
		require.NoError(t, err)
		assert.Equal(t, "allowed", result.Verdict)
	}
	assert.Equal(t, 1, calls, "same plan reuses the verdict across stages")
	_, err := makePlan("reject").reviewModel(t.Context(), calling, request)
	require.NoError(t, err)
	assert.Equal(t, 1, calls, "a separate request reuses the ten-minute digest verdict")
	_, err = makePlan("allow").reviewModel(t.Context(), calling, request)
	require.NoError(t, err)
	assert.Equal(t, 2, calls, "policy changes cannot share an old verdict")
	reviewCosts.Lock()
	for key, entry := range reviewCosts.verdicts {
		entry.expires = time.Now().Add(-time.Second)
		reviewCosts.verdicts[key] = entry
	}
	reviewCosts.Unlock()
	_, err = makePlan("reject").reviewModel(t.Context(), calling, request)
	require.NoError(t, err)
	assert.Equal(t, 3, calls, "expired verdicts dispatch again")
	changed := request
	changed.Model = "changed-model"
	_, err = makePlan("reject").reviewModel(t.Context(), calling, changed)
	require.NoError(t, err)
	changed = request
	changed.SystemPrompt = "changed policy prompt"
	_, err = makePlan("reject").reviewModel(t.Context(), calling, changed)
	require.NoError(t, err)
	assert.Equal(t, 5, calls, "model and prompt changes cannot reuse an old verdict")
	// Exactly thirty distinct calls consume this user's rolling allowance;
	// repeated cached calls above do not. Other users keep their own bucket.
	for index := 5; index < 30; index++ {
		request.Text = "selected text " + strconv.Itoa(index)
		result, err := makePlan("reject").reviewModel(t.Context(), calling, request)
		require.NoError(t, err)
		assert.Equal(t, "allowed", result.Verdict)
	}
	request.Text = "over the actual-call budget"
	result, err := makePlan("reject").reviewModel(t.Context(), calling, request)
	require.NoError(t, err)
	assert.Equal(t, jsplugin.ReviewFailure("rate_limited"), result)
	assert.Equal(t, 30, calls)
	calling.User.ID++
	result, err = makePlan("reject").reviewModel(t.Context(), calling, request)
	require.NoError(t, err)
	assert.Equal(t, "allowed", result.Verdict)
	assert.Equal(t, 31, calls)
}

func TestSiteReviewAcrossFilterStages(t *testing.T) {
	previousRelay, previousRedis := reviewRelay.Load(), common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { reviewRelay.Store(previousRelay); common.RedisEnabled = previousRedis })
	token := newReviewToken(t, "SyntheticStageReviewFixture1234567890")
	source, err := plugins.Source("request-filter")
	require.NoError(t, err)
	plugin, err := jsplugin.DefaultRegistry.Register(source, jsplugin.Options{Key: "request-filter"})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, jsplugin.DefaultRegistry.Unregister(plugin.Meta.Key)) })
	config, err := plugin.ValidateConfig([]byte(fmt.Sprintf(`{"keywords":"hax0r","reviewEnabled":true,"reviewTokenId":%d,"reviewFailurePolicy":"allow","reviewInvalidVerdictPolicy":"allow"}`, token.Id)))
	require.NoError(t, err)
	instances, err := common.Marshal([]request_plugin_setting.Instance{{ID: "stage-review", Plugin: "request-filter", ReviewOwnerID: token.UserId, Enabled: true, Global: true, Config: config}})
	require.NoError(t, err)
	setInstances(t, string(instances))
	plan := NewPlan(t.Context())
	require.NotNil(t, plan)
	var sent []string
	SetReviewRelayFunc(func(ctx context.Context, _ []byte, request jsplugin.ReviewModelRequest) jsplugin.ReviewModelResult {
		sent = append(sent, request.Text)
		assert.Nil(t, NewPlan(common.WithSiteReviewCall(ctx, "origin", request.Model)))
		if strings.Contains(request.Text, "changed") {
			return jsplugin.ReviewFailure("invalid_verdict")
		}
		return jsplugin.ReviewFailure("timeout")
	})
	for _, tc := range []struct {
		stage, text, failure, judgment string
		reused                         bool
	}{
		{StageIngress, "hax0r", "timeout", "review_failed", false},
		{StageEgress, "hax0r", "timeout", "review_failed", true},
		{StageEgress, "hax0r changed", "invalid_verdict", "invalid_verdict", false},
	} {
		body := []byte(fmt.Sprintf(`{"messages":[{"role":"user","content":%q}]}`, tc.text))
		out := plan.Run(t.Context(), Call{Stage: tc.stage, Format: "openai", User: jsplugin.TransformUser{ID: 812490}, Body: body})
		require.Nil(t, out.Failed)
		require.Nil(t, out.Rejected)
		require.Len(t, out.Steps, 1)
		step := out.Steps[0].RequestPluginStep
		require.NotNil(t, step.Review)
		assert.Equal(t, tc.stage, step.Stage)
		assert.Equal(t, tc.failure, step.Review.Failure)
		record, err := common.Marshal(step)
		require.NoError(t, err)
		assert.Equal(t, tc.reused, gjson.GetBytes(record, "review.reused").Bool())
		assert.Equal(t, tc.judgment, gjson.GetBytes(record, "judgment").Str)
		assert.True(t, gjson.GetBytes(record, "released").Bool())
		assert.Empty(t, out.Record)
	}
	assert.Equal(t, []string{"[user]\nhax0r", "[user]\nhax0r changed"}, sent)
}

func TestSiteReviewRefreshesTokenBeforeCachedVerdicts(t *testing.T) {
	previousRelay, previousRedis := reviewRelay.Load(), common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { reviewRelay.Store(previousRelay); common.RedisEnabled = previousRedis })
	token := newReviewToken(t, "SyntheticReviewInitialFixture1234567890")
	instance := request_plugin_setting.Instance{ID: "rotate-review", Plugin: "request-filter", Enabled: true, ReviewOwnerID: token.UserId, Config: []byte(fmt.Sprintf(`{"reviewEnabled":true,"reviewTokenId":%d}`, token.Id))}
	plan := &Plan{instances: []request_plugin_setting.Instance{instance}}
	actor := jsplugin.TransformContext{User: jsplugin.TransformUser{ID: 812380}, Instance: jsplugin.TransformInstance{ID: instance.ID}}
	request := jsplugin.ReviewModelRequest{Endpoint: "/v1/chat/completions", Model: "review-model", SystemPrompt: "policy", Text: "check this text", MaxTokens: 32, TimeoutMS: 5000}
	calls := 0
	expected := token.Key
	SetReviewRelayFunc(func(_ context.Context, key []byte, _ jsplugin.ReviewModelRequest) jsplugin.ReviewModelResult {
		calls++
		assert.True(t, string(key) == expected)
		return jsplugin.ReviewModelResult{Verdict: "allowed", Category: "none"}
	})
	check := func(p *Plan) jsplugin.ReviewModelResult {
		t.Helper()
		result, err := p.reviewModel(t.Context(), actor, request)
		require.NoError(t, err)
		return result
	}
	require.Equal(t, "allowed", check(plan).Verdict)
	expected = "SyntheticReviewRotatedFixture1234567890"
	require.NoError(t, model.DB.Model(token).Update("key", expected).Error)
	require.Equal(t, "allowed", check(plan).Verdict)
	assert.Equal(t, 2, calls)
	require.NoError(t, model.DB.AutoMigrate(&model.Channel{}))
	request.Model = "claude-3-7-sonnet-thinking"
	require.NoError(t, model.DB.Model(token).Updates(map[string]any{"model_limits_enabled": true, "model_limits": "claude-3-7-sonnet"}).Error)
	require.Equal(t, "allowed", check(plan).Verdict)
	assert.Equal(t, 3, calls)
	saved := *token
	for name, changes := range map[string]map[string]any{
		"malformed auto": {"group": "auto", "auto_groups": "invalid"},
		"revoked auto":   {"group": "auto", "auto_groups": `["removed-group"]`},
		"owner":          {"user_id": token.UserId + 1}, "disabled": {"status": common.TokenStatusDisabled}, "expired": {"expired_time": common.GetTimestamp() - 1}, "exhausted": {"remain_quota": 0}, "model": {"model_limits_enabled": true, "model_limits": "other-model"}, "ip": {"allow_ips": "192.0.2.42"}, "group": {"group": "unavailable-group"},
	} {
		t.Run(name, func(t *testing.T) {
			require.NoError(t, model.DB.Model(&model.Token{}).Where("id = ?", token.Id).Updates(changes).Error)
			assert.Equal(t, jsplugin.ReviewFailure("unavailable"), check(plan))
			assert.Equal(t, jsplugin.ReviewFailure("unavailable"), check(&Plan{instances: plan.instances}))
			require.NoError(t, model.DB.Save(&saved).Error)
		})
	}
	require.NoError(t, model.DB.Delete(token).Error)
	assert.Equal(t, jsplugin.ReviewFailure("unavailable"), check(plan))
	assert.Equal(t, 3, calls)
}

func TestSiteReviewConcurrentIdenticalMissesShareOneActualCall(t *testing.T) {
	previousRelay, previousRedis := reviewRelay.Load(), common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { reviewRelay.Store(previousRelay); common.RedisEnabled = previousRedis })
	token := newReviewToken(t, "SyntheticConcurrentReviewCredential1234")
	config, err := common.Marshal(map[string]any{"reviewEnabled": true, "reviewTokenId": token.Id})
	require.NoError(t, err)
	instance := request_plugin_setting.Instance{ID: "concurrent-review", Plugin: "request-filter", ReviewOwnerID: token.UserId, Enabled: true, Config: config}
	request := jsplugin.ReviewModelRequest{Endpoint: "/v1/chat/completions", Model: "concurrent-model", SystemPrompt: "policy", Text: "same selected text", MaxTokens: 32, TimeoutMS: 5000}
	calling := jsplugin.TransformContext{User: jsplugin.TransformUser{ID: 812361}, Instance: jsplugin.TransformInstance{ID: instance.ID}}
	t.Cleanup(func() {
		reviewCosts.Lock()
		delete(reviewCosts.users, calling.User.ID)
		reviewCosts.verdicts = map[[32]byte]reviewCacheEntry{}
		reviewCosts.Unlock()
	})
	synctest.Test(t, func(t *testing.T) {
		entered, release := make(chan struct{}), make(chan struct{})
		var calls atomic.Int32
		SetReviewRelayFunc(func(ctx context.Context, _ []byte, request jsplugin.ReviewModelRequest) jsplugin.ReviewModelResult {
			if common.SiteReviewFrom(common.WithSiteReviewCall(ctx, "source", request.Model)).ClaimDispatch() != nil {
				return jsplugin.ReviewFailure("rate_limited")
			}
			if calls.Add(1) == 1 {
				close(entered)
			}
			<-release
			return jsplugin.ReviewModelResult{Verdict: "allowed", Category: "none"}
		})
		results := make(chan jsplugin.ReviewModelResult, 2)
		var workers sync.WaitGroup
		workers.Go(func() {
			result, _ := (&Plan{instances: []request_plugin_setting.Instance{instance}}).reviewModel(t.Context(), calling, request)
			results <- result
		})
		<-entered
		workers.Go(func() {
			result, _ := (&Plan{instances: []request_plugin_setting.Instance{instance}}).reviewModel(t.Context(), calling, request)
			results <- result
		})
		synctest.Wait()
		assert.EqualValues(t, 1, calls.Load(), "identical concurrent misses must not multiply paid calls")
		close(release)
		workers.Wait()
		for range 2 {
			assert.Equal(t, "allowed", (<-results).Verdict)
		}
	})
}

func TestPublicSiteReviewUsesSavedInstanceAndTrustedActorGuards(t *testing.T) {
	previousRegistry := jsplugin.DefaultRegistry
	previousRelay := reviewRelay.Load()
	previousRedis := common.RedisEnabled
	jsplugin.DefaultRegistry = jsplugin.NewRegistry()
	common.RedisEnabled = false
	t.Cleanup(func() {
		jsplugin.DefaultRegistry = previousRegistry
		reviewRelay.Store(previousRelay)
		common.RedisEnabled = previousRedis
	})
	_, err := jsplugin.DefaultRegistry.Register(`export const meta={apiVersion:1,key:"request-filter",name:"Filter",version:"1.0.0",author:{name:"Test"},configSchema:{type:"object",properties:{
reviewEnabled:{type:"boolean",title:"Enabled",default:true},reviewModel:{type:"string",title:"Model",default:"saved-model"},reviewEndpoint:{type:"string",title:"Endpoint",default:"/v1/chat/completions"},
reviewPrompt:{type:"string",title:"Policy",default:"saved administrator policy"},reviewTimeoutSeconds:{type:"integer",title:"Timeout",default:5}}}};
export function ingress(){return {action:"continue"};}`, jsplugin.Options{})
	require.NoError(t, err)
	const instanceID = "public-review"
	token := newReviewToken(t, "SyntheticPublicReviewCredential1234567890")
	encodedConfig, err := common.Marshal(map[string]any{"reviewEnabled": true, "reviewModel": "saved-model", "reviewEndpoint": "/v1/chat/completions", "reviewPrompt": "saved administrator policy", "reviewTimeoutSeconds": 5, "reviewTokenId": token.Id})
	require.NoError(t, err)
	instances, err := common.Marshal([]request_plugin_setting.Instance{{ID: instanceID, Plugin: "request-filter", ReviewOwnerID: token.UserId, Name: "Review", Enabled: true, Global: true, Config: encodedConfig}})
	require.NoError(t, err)
	setInstances(t, string(instances))
	calls := 0
	SetReviewRelayFunc(func(ctx context.Context, credential []byte, request jsplugin.ReviewModelRequest) jsplugin.ReviewModelResult {
		call := common.SiteReviewFrom(common.WithSiteReviewCall(ctx, "source", request.Model))
		if call.ClaimDispatch() != nil {
			return jsplugin.ReviewFailure("rate_limited")
		}
		calls++
		assert.Equal(t, "public-origin-request", ctx.Value(common.RequestIdKey))
		_, bounded := ctx.Deadline()
		assert.True(t, bounded)
		assert.Equal(t, "saved-model", request.Model)
		assert.Equal(t, "saved administrator policy", request.SystemPrompt)
		assert.Equal(t, 5000, request.TimeoutMS)
		assert.Equal(t, 32, request.MaxTokens)
		assert.True(t, string(credential) == "SyntheticPublicReviewCredential1234567890")
		return jsplugin.ReviewModelResult{Verdict: "allowed", Category: "none"}
	})
	actor := ReviewActor{UserID: 812351, SourceRequestID: "public-origin-request"}
	t.Cleanup(func() {
		reviewCosts.Lock()
		delete(reviewCosts.users, actor.UserID)
		reviewCosts.verdicts = map[[32]byte]reviewCacheEntry{}
		reviewCosts.Unlock()
	})
	for _, tc := range []struct {
		name  string
		actor ReviewActor
		text  string
	}{
		{name: "missing actor", text: "selected text"},
		{name: "negative origin", actor: ReviewActor{UserID: -1, SourceRequestID: actor.SourceRequestID}, text: "selected text"},
		{name: "missing request id", actor: ReviewActor{UserID: actor.UserID}, text: "selected text"},
		{name: "oversized request id", actor: ReviewActor{UserID: actor.UserID, SourceRequestID: strings.Repeat("r", 129)}, text: "selected text"},
		{name: "empty selected text", actor: actor},
		{name: "blank selected text", actor: actor, text: " \n\t"},
		{name: "invalid selected UTF-8", actor: actor, text: "selected\xfftext"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, jsplugin.ReviewFailure("invalid_request"), ReviewModel(t.Context(), tc.actor, instanceID, tc.text))
		})
	}
	assert.Equal(t, jsplugin.ReviewFailure("invalid_request"), ReviewModel(nil, actor, instanceID, "selected text"))
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	assert.Equal(t, jsplugin.ReviewFailure("timeout"), ReviewModel(cancelled, actor, instanceID, "selected text"))
	assert.Equal(t, jsplugin.ReviewFailure("unavailable"), ReviewModel(common.WithSiteReviewCall(t.Context(), "nested", "saved-model"), actor, instanceID, "selected text"))
	assert.Equal(t, "unavailable", ReviewModel(t.Context(), actor, "missing", "selected text").Failure)
	assert.Equal(t, "too_long", ReviewModel(t.Context(), actor, instanceID, strings.Repeat("x", jsplugin.MaxReviewTextBytes+1)).Failure)
	assert.Zero(t, calls)
	assert.Equal(t, "allowed", ReviewModel(t.Context(), actor, instanceID, "selected text").Verdict)
	assert.Equal(t, "allowed", ReviewModel(t.Context(), actor, instanceID, "selected text").Verdict)
	assert.Equal(t, 1, calls, "public callers reuse the same saved-instance digest verdict")
	assert.Equal(t, jsplugin.ReviewFailure("timeout"), ReviewModel(cancelled, actor, instanceID, "selected text"), "cancellation is checked even after a verdict is cached")
}

func TestPlanScopeOrder(t *testing.T) {
	setupPlugins(t, `[
		{"id":"bound","name":"Bound","plugin":"rp-stages","enabled":true},
		{"id":"group","name":"Group","plugin":"rp-stages","enabled":true,"groups":["vip"]},
		{"id":"off","name":"Off","plugin":"rp-stages","enabled":false,"global":true},
		{"id":"global","name":"Global","plugin":"rp-stages","enabled":true,"global":true,"groups":["vip"]},
		{"id":"egress","name":"Egress","plugin":"rp-egress","enabled":true,"global":true},
		{"id":"gone","name":"Gone","plugin":"rp-missing","enabled":true,"global":true}
	]`)
	plan := NewPlan()
	require.NotNil(t, plan)
	ids := func(stage, group string, bound []string) []string {
		var scoped []string
		for _, instance := range plan.scope(stage, group, "gpt-4o", 0, bound) {
			scoped = append(scoped, instance.ID)
		}
		return scoped
	}

	// Global, then group, then bound; each once; disabled ones never; a
	// plugin without the hook skips the stage; a missing plugin never runs.
	assert.Equal(t, []string{"global", "group", "bound"}, ids(StageOutbound, "vip", []string{"bound", "global", "unknown", "gone", "bound"}))
	assert.Equal(t, []string{"global", "egress", "group"}, ids(StageEgress, "vip", nil))
	assert.Equal(t, []string{"global"}, ids(StageIngress, "default", nil))
}

func TestOutboundEffectsAndAudit(t *testing.T) {
	setupPlugins(t, `[
		{"id":"patch","name":"Patch","plugin":"rp-stages","enabled":true,"global":true,"config":{"effects":{"outbound":[
			{"type":"json.patch","ops":[{"op":"add","path":"/store","value":false}]},
			{"type":"header.patch","set":{"X-Vendor":"one"},"remove":["X-Client-Hint"]}]}}},
		{"id":"seen","name":"Seen","plugin":"rp-stages","enabled":true,"config":{"echo":"outbound"}}
	]`)
	c := newContext(`{}`, "default")
	_, _, apiErr := Ingress(c, types.RelayFormatOpenAI)
	require.Nil(t, apiErr)
	info := newInfo("seen")

	body, apiErr := Outbound(c, info, []byte(`{"model":"gpt-up","messages":[]}`))
	require.Nil(t, apiErr)
	assert.False(t, gjson.GetBytes(body, "store").Bool())
	assert.True(t, gjson.GetBytes(body, "store").Exists())
	// A later instance sees the headers an earlier one queued, and the
	// attempt's channel.
	assert.JSONEq(t, `{"format":"openai","channel":{"id":7,"type":1},"upstreamModel":"gpt-up","headers":{"X-Vendor":"one"},"media":null}`, gjson.GetBytes(body, "echo_seen").Raw)
	require.Len(t, info.RequestPluginHeaders, 1)
	assert.Equal(t, map[string]string{"X-Vendor": "one"}, info.RequestPluginHeaders[0].Set)

	// The bound instance ran its ingress hook late; the global one ran at
	// ingress, before the attempt. Egress waits for the param override.
	assert.Len(t, info.RequestPluginSteps, 3)
	stepOf(t, info.RequestPluginSteps, "seen", StageIngress)
	step := stepOf(t, info.RequestPluginSteps, "patch", StageOutbound)
	assert.Equal(t, relaycommon.RequestPluginStep{Instance: "patch", Name: "Patch", Plugin: "rp-stages", Version: "1.2.3", Stage: StageOutbound, Action: "continue", Effects: 2,
		Findings: []relaycommon.RequestPluginFinding{{Rule: "r1", Category: "test", Count: 2}}, DurationMS: step.DurationMS}, step)

	// Users see what changed, header names without values, and category counts
	// without private rule IDs.
	record, err := common.Marshal(info.RequestPluginRecord)
	require.NoError(t, err)
	assert.JSONEq(t, `{"plugin":"rp-stages","name":{"en":"Stages"},"stage":"outbound",
		"changes":[{"op":"add","path":"store","value":false}],
		"headers":{"set":["x-vendor"],"remove":["x-client-hint"]},
		"findings":[{"category":"test","count":2}]}`, gjson.GetBytes(record, "#(stage==\"outbound\")").Raw)
	assert.NotContains(t, string(record), "one")
	assert.NotContains(t, string(record), "r1")
}

func TestStageGuardsAndFailures(t *testing.T) {
	tests := map[string]struct {
		stage  string
		config string
		class  string
	}{
		"ingress changes model":      {StageIngress, `{"effects":{"ingress":[{"type":"json.patch","ops":[{"op":"replace","path":"/model","value":"other"}]}]}}`, errorGuard},
		"ingress changes stream":     {StageIngress, `{"effects":{"ingress":[{"type":"json.patch","ops":[{"op":"add","path":"/stream","value":true}]}]}}`, errorGuard},
		"outbound changes billing":   {StageOutbound, `{"effects":{"outbound":[{"type":"json.patch","ops":[{"op":"add","path":"/n","value":4}]}]}}`, errorGuard},
		"egress returns an effect":   {StageEgress, `{"effects":{"egress":[{"type":"json.patch","ops":[{"op":"add","path":"/x","value":1}]}]}}`, errorInvalidEffect},
		"ingress returns a header":   {StageIngress, `{"effects":{"ingress":[{"type":"header.patch","set":{"X-A":"1"}}]}}`, errorInvalidEffect},
		"media placeholder in patch": {StageOutbound, `{"effects":{"outbound":[{"type":"json.patch","ops":[{"op":"add","path":"/x","value":"[media:0]"}]}]}}`, errorInvalidEffect},
		"hook throws":                {StageOutbound, `{"throw":"outbound"}`, jsplugin.TransformErrorThrow},
		"hook runs out of memory":    {StageOutbound, `{"alloc":"outbound"}`, jsplugin.TransformErrorMemory},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			setupPlugins(t, `[{"id":"rp","name":"Rp","plugin":"rp-stages","enabled":true,"global":true,"config":`+tc.config+`}]`)
			body := []byte(`{"model":"gpt","messages":[]}`)
			outcome := NewPlan().Run(context.Background(), Call{Stage: tc.stage, Body: body})
			require.NotNil(t, outcome.Failed)
			assert.Equal(t, tc.class, outcome.Failed.Class)
			assert.Equal(t, body, outcome.Body)
			require.Len(t, outcome.Steps, 1)
			assert.Equal(t, "fail", outcome.Steps[0].Action)
			assert.Equal(t, tc.class, outcome.Steps[0].Error)
		})
	}

	// An ingress json.patch may change a billing member other than model
	// and stream; a late ingress, on the upstream body, may not.
	setupPlugins(t, `[{"id":"rp","name":"Rp","plugin":"rp-stages","enabled":true,"config":{"effects":{"ingress":[{"type":"json.patch","ops":[{"op":"add","path":"/n","value":2}]}]}}}]`)
	plan := NewPlan()
	body := []byte(`{"model":"gpt"}`)
	outcome := plan.Run(context.Background(), Call{Stage: StageIngress, Bound: []string{"rp"}, Body: body})
	require.Nil(t, outcome.Failed)
	assert.JSONEq(t, `{"model":"gpt","n":2}`, string(outcome.Body))
	plan.ingressRan = map[string]bool{}
	outcome = plan.Run(context.Background(), Call{Stage: StageIngress, Late: true, Bound: []string{"rp"}, Body: body})
	require.NotNil(t, outcome.Failed)
	assert.Equal(t, errorGuard, outcome.Failed.Class)
}

func TestSettleAnswers(t *testing.T) {
	t.Run("egress reject", func(t *testing.T) {
		setupPlugins(t, `[{"id":"rp","name":"Rp","plugin":"rp-stages","enabled":true,"global":true,"config":{"reject":"egress"}}]`)
		c := newContext(`{}`, "default")
		c.Set(planContextKey, NewPlan())
		info := newInfo()
		apiErr := Egress(c, info, []byte(`{"model":"gpt-up"}`))
		require.NotNil(t, apiErr)
		assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
		assert.Equal(t, types.ErrorCodeRequestRejected, apiErr.GetErrorCode())
		assert.True(t, types.IsSkipRetryError(apiErr))
		assert.Equal(t, "Blocked here (code: blocked.test)", apiErr.Error())
		require.NotEmpty(t, info.RequestPluginRecord)
		last := info.RequestPluginRecord[len(info.RequestPluginRecord)-1]
		assert.Equal(t, &relaycommon.RequestPluginRejected{Code: "blocked.test"}, last.Rejected)
		assert.Equal(t, StageEgress, last.Stage)
	})
	t.Run("failure hides plugin text", func(t *testing.T) {
		// A saved list from before plugins decided failures still loads; its
		// required member changes nothing.
		setupPlugins(t, `[{"id":"rp","name":"Rp","plugin":"rp-stages","enabled":true,"required":false,"global":true,"config":{"throw":"outbound"}}]`)
		c := newContext(`{}`, "default")
		c.Set(planContextKey, NewPlan())
		info := newInfo()
		_, apiErr := Outbound(c, info, []byte(`{"model":"gpt-up"}`))
		require.NotNil(t, apiErr)
		assert.Equal(t, http.StatusInternalServerError, apiErr.StatusCode)
		assert.Equal(t, types.ErrorCodeRequestPluginFailed, apiErr.GetErrorCode())
		assert.True(t, types.IsSkipRetryError(apiErr))
		assert.Equal(t, i18n.T(c, i18n.MsgRelayRequestPluginFailed), apiErr.Error())
		assert.NotContains(t, apiErr.Error(), "secret")
		last := info.RequestPluginRecord[len(info.RequestPluginRecord)-1]
		assert.Equal(t, relaycommon.RequestPluginRecord{Plugin: "rp-stages", Name: map[string]string{"en": "Stages"}, Stage: StageOutbound,
			Rejected: &relaycommon.RequestPluginRejected{Code: "request_plugin_failed"}}, last)
	})
	t.Run("optional plugin failure is dropped and the chain continues", func(t *testing.T) {
		setupPlugins(t, `[
			{"id":"bad","name":"Bad","plugin":"rp-optional","enabled":true,"required":true,"global":true,"config":{"effects":{"outbound":[{"type":"json.patch","ops":[{"op":"add","path":"/n","value":3}]}]}}},
			{"id":"good","name":"Good","plugin":"rp-stages","enabled":true,"global":true,"config":{"effects":{"outbound":[{"type":"json.patch","ops":[{"op":"add","path":"/user","value":"u"}]}]}}}
		]`)
		c := newContext(`{}`, "default")
		c.Set(planContextKey, NewPlan())
		info := newInfo()
		body, apiErr := Outbound(c, info, []byte(`{"model":"gpt-up"}`))
		require.Nil(t, apiErr)
		assert.JSONEq(t, `{"model":"gpt-up","user":"u"}`, string(body))
		failed := stepOf(t, info.RequestPluginSteps, "bad", StageOutbound)
		assert.Equal(t, "fail", failed.Action)
		assert.Equal(t, errorGuard, failed.Error)
		assert.Equal(t, "continue", stepOf(t, info.RequestPluginSteps, "good", StageOutbound).Action)
		// Users see no entry of the skipped instance.
		for _, entry := range info.RequestPluginRecord {
			assert.False(t, entry.Plugin == "rp-optional" && entry.Stage == StageOutbound)
		}
	})
	t.Run("pass-through leaves outbound unchecked", func(t *testing.T) {
		setupPlugins(t, `[{"id":"rp","name":"Rp","plugin":"rp-stages","enabled":true,"global":true,"config":{"throw":"egress"}},
			{"id":"late","name":"Late","plugin":"rp-stages","enabled":true}]`)
		c := newContext(`{"model":"gpt"}`, "default")
		_, _, apiErr := Ingress(c, types.RelayFormatOpenAI)
		require.Nil(t, apiErr)
		storage, err := common.GetBodyStorage(c)
		require.NoError(t, err)
		info := newInfo("late")
		apiErr = PassThrough(c, info, storage)
		// Egress reads the stored body, so its failure still stops the
		// request; the stages that cannot read it do not run.
		require.NotNil(t, apiErr)
		assert.Equal(t, types.ErrorCodeRequestPluginFailed, apiErr.GetErrorCode())
		assert.Equal(t, "unchecked", stepOf(t, info.RequestPluginSteps, "late", StageIngress).Action)
		assert.Equal(t, "unchecked", stepOf(t, info.RequestPluginSteps, "rp", StageOutbound).Action)
		assert.Equal(t, "fail", stepOf(t, info.RequestPluginSteps, "rp", StageEgress).Action)
		name := map[string]string{"en": "Stages"}
		assert.Equal(t, []relaycommon.RequestPluginRecord{
			{Plugin: "rp-stages", Name: name, Stage: StageIngress, Unchecked: true},
			{Plugin: "rp-stages", Name: name, Stage: StageOutbound, Unchecked: true},
			{Plugin: "rp-stages", Name: name, Stage: StageOutbound, Unchecked: true},
			{Plugin: "rp-stages", Name: name, Stage: StageEgress, Rejected: &relaycommon.RequestPluginRejected{Code: "request_plugin_failed"}},
		}, info.RequestPluginRecord)
	})
	// A filter whose review check fails open releases a timeout: the
	// administrator already answered what happens when the check cannot
	// finish, and the host interrupts the hook before the plugin can apply
	// that answer itself.
	t.Run("a released review timeout goes on", func(t *testing.T) {
		// Saving the instance needs a review token it may bind, so the loaded
		// config survives SanitizeReviewConfig.
		token := newReviewToken(t, "SyntheticReleasedTimeoutCredential12345")
		instance := func(reviewEnabled bool, policy, model string) string {
			config, err := common.Marshal(map[string]any{"reviewEnabled": reviewEnabled, "reviewFailurePolicy": policy,
				"reviewModel": model, "reviewTokenId": token.Id})
			require.NoError(t, err)
			list, err := common.Marshal([]request_plugin_setting.Instance{{ID: "rp", Name: "Filter", Plugin: "request-filter",
				Enabled: true, Global: true, Config: config}})
			require.NoError(t, err)
			return string(list)
		}
		for _, tc := range []struct {
			name      string
			instance  string
			released  bool
			policy    string
			wantModel string
		}{
			{name: "allow", instance: instance(true, "allow", "released-model"), released: true, policy: "allow", wantModel: "released-model"},
			{name: "allow with the default model", instance: instance(true, "allow", ""), released: true, policy: "allow", wantModel: "deepseek-v4.1-flash"},
			{name: "reject", instance: instance(true, "reject", "released-model")},
			{name: "review off", instance: instance(false, "allow", "released-model")},
		} {
			t.Run(tc.name, func(t *testing.T) {
				setupFilterTimeoutPlugin(t, tc.instance)
				steps, record, apiErr := Ingress(newContext(`{"model":"gpt"}`, "default"), types.RelayFormatOpenAI)
				require.Len(t, steps, 1)
				step := steps[0]
				assert.Equal(t, "fail", step.Action)
				assert.Equal(t, jsplugin.TransformErrorTimeout, step.Error)
				if !tc.released {
					require.NotNil(t, apiErr, "only a configured release lets the request go on")
					assert.Equal(t, types.ErrorCodeRequestPluginFailed, apiErr.GetErrorCode())
					assert.Nil(t, step.Review, "a failure the host does not release on records no review")
					return
				}
				require.Nil(t, apiErr)
				assert.Empty(t, record, "the check named no finding it could not reach")
				require.NotNil(t, step.Review)
				assert.Equal(t, tc.policy, step.Review.Policy)
				assert.Equal(t, jsplugin.TransformErrorTimeout, step.Review.Failure)
				assert.Equal(t, tc.wantModel, step.Review.Model)
				assert.Equal(t, "review_failed", step.Judgment)
				require.NotNil(t, step.Released)
				assert.True(t, *step.Released)
			})
		}
	})
	t.Run("an optional filter timeout is skipped", func(t *testing.T) {
		setupOptionalFilterTimeoutPlugin(t, `[{"id":"rp","name":"Filter","plugin":"request-filter","enabled":true,"global":true,"config":{}}]`)
		steps, record, apiErr := Ingress(newContext(`{"model":"gpt"}`, "default"), types.RelayFormatOpenAI)
		require.Nil(t, apiErr, "an optional plugin is skipped instead")
		assert.Empty(t, record)
		require.Len(t, steps, 1)
		assert.Equal(t, "fail", steps[0].Action)
		assert.Nil(t, steps[0].Review, "a skipped instance ran no review decision")
	})
}

func TestPreparePassthroughBodyCanonicalModel(t *testing.T) {
	previous := common.GetDiskCacheConfig()
	t.Cleanup(func() { common.SetDiskCacheConfig(previous) })
	for _, disk := range []bool{false, true} {
		t.Run(fmt.Sprint(disk), func(t *testing.T) {
			common.SetDiskCacheConfig(common.DiskCacheConfig{Enabled: disk, ThresholdMB: 0, MaxSizeMB: 16, Path: t.TempDir()})
			for _, tc := range []struct {
				name, raw, want string
				format          types.RelayFormat
				invalid         bool
			}{
				{name: "JSON unknown fields and zeros", raw: `{"model":"case-model", "temperature":0,"stream":false,"vendor":{"model":"keep"}}`, want: `{"model":"Case-Model", "temperature":0,"stream":false,"vendor":{"model":"keep"}}`},
				{name: "Gemini model lives in path", format: types.RelayFormatGemini, raw: `{"contents":[],"generationConfig":{"temperature":0}}`, want: `{"contents":[],"generationConfig":{"temperature":0}}`},
				{name: "repeated model rejected", raw: `{"model":"case-model","model":"other"}`, invalid: true},
				{name: "differently cased model member rejected", raw: `{"model":"case-model","Model":"other"}`, invalid: true},
				{name: "changed identity rejected", raw: `{"model":"other"}`, invalid: true},
			} {
				t.Run(tc.name, func(t *testing.T) {
					c := newContext(tc.raw, "default")
					t.Cleanup(func() { common.CleanupBodyStorage(c) })
					info := &relaycommon.RelayInfo{RequestedModelName: "case-model", OriginModelName: "Case-Model", RelayFormat: tc.format,
						ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "ignored-map", IsModelMapped: true}}
					storage, owned, apiErr := PreparePassthroughBody(c, info)
					if tc.invalid {
						require.NotNil(t, apiErr)
						assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
						assert.Nil(t, storage)
						return
					}
					require.Nil(t, apiErr)
					require.NotNil(t, owned)
					defer owned.Close()
					wire, err := storage.Bytes()
					require.NoError(t, err)
					assert.Equal(t, tc.want, string(wire))
					assert.Equal(t, "Case-Model", info.UpstreamModelName)
					assert.False(t, info.IsModelMapped, "passthrough still bypasses mapping")
					original, err := common.GetBodyStorage(c)
					require.NoError(t, err)
					raw, err := original.Bytes()
					require.NoError(t, err)
					assert.Equal(t, tc.raw, string(raw))
				})
			}
		})
	}
	t.Run("multipart keeps files and quantities byte for byte", func(t *testing.T) {
		var raw bytes.Buffer
		writer := multipart.NewWriter(&raw)
		require.NoError(t, writer.SetBoundary("case-boundary"))
		require.NoError(t, writer.WriteField("model", "case-model"))
		require.NoError(t, writer.WriteField("n", "1"))
		file, err := writer.CreateFormFile("image", "fixture.bin")
		require.NoError(t, err)
		_, err = file.Write([]byte("file bytes with case-model stay unchanged"))
		require.NoError(t, err)
		require.NoError(t, writer.Close())
		c := newContext(raw.String(), "default")
		c.Request.Header.Set("Content-Type", writer.FormDataContentType())
		t.Cleanup(func() { common.CleanupBodyStorage(c) })
		info := &relaycommon.RelayInfo{RequestedModelName: "case-model", OriginModelName: "Case-Model",
			ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "case-model"}}
		storage, owned, apiErr := PreparePassthroughBody(c, info)
		require.Nil(t, apiErr)
		require.NotNil(t, owned)
		defer owned.Close()
		wire, err := storage.Bytes()
		require.NoError(t, err)
		want := strings.Replace(raw.String(), "\r\ncase-model\r\n", "\r\nCase-Model\r\n", 1)
		assert.Equal(t, want, string(wire))
	})
}

// A body the stage cannot read and an instance whose plugin is gone stop
// nothing: the first is recorded as unchecked, the second does not run.
func TestUnreadableBodyAndMissingPlugin(t *testing.T) {
	setupPlugins(t, `[
		{"id":"gone","name":"Gone","plugin":"rp-missing","enabled":true,"global":true},
		{"id":"egress","name":"Egress","plugin":"rp-egress","enabled":true,"global":true},
		{"id":"rp","name":"Rp","plugin":"rp-stages","enabled":true,"global":true,"config":{"throw":"ingress"}}
	]`)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/edits", strings.NewReader("--x\r\n"))
	c.Request.Header.Set("Content-Type", "multipart/form-data; boundary=x")
	c.Set("group", "default")

	steps, record, apiErr := Ingress(c, types.RelayFormatOpenAIImage)
	require.Nil(t, apiErr)
	require.Len(t, steps, 1)
	assert.Equal(t, relaycommon.RequestPluginStep{Instance: "rp", Name: "Rp", Plugin: "rp-stages", Version: "1.2.3", Stage: StageIngress, Action: "unchecked"}, steps[0])
	assert.Equal(t, []relaycommon.RequestPluginRecord{{Plugin: "rp-stages", Name: map[string]string{"en": "Stages"}, Stage: StageIngress, Unchecked: true}}, record)
	encoded, err := common.Marshal(record)
	require.NoError(t, err)
	assert.JSONEq(t, `[{"plugin":"rp-stages","name":{"en":"Stages"},"stage":"ingress","unchecked":true}]`, string(encoded))

	// A multipart upstream body: outbound is unchecked, egress cannot read it
	// either, and the instance that ran at ingress does not run late.
	info := newInfo()
	info.SetRequestPluginIngress(steps, record)
	require.Nil(t, PassThrough(c, info, nil))
	var stages []string
	for _, step := range info.RequestPluginSteps {
		assert.Equal(t, "unchecked", step.Action)
		assert.NotEqual(t, "gone", step.Instance)
		stages = append(stages, step.Instance+":"+step.Stage)
	}
	assert.Equal(t, []string{"rp:ingress", "rp:outbound", "egress:egress", "rp:egress"}, stages)

	// A plan whose only enabled instance has no plugin is no plan.
	setInstances(t, `[{"id":"gone","name":"Gone","plugin":"rp-missing","enabled":true,"global":true}]`)
	assert.Nil(t, NewPlan())
}

func TestEmptyConfigurationChangesNothing(t *testing.T) {
	setupPlugins(t, `[{"id":"rp","name":"Rp","plugin":"rp-stages","enabled":false,"global":true,"config":{"throw":"ingress"}}]`)
	assert.Nil(t, NewPlan())

	body := `{"model":"gpt", "messages" : [ ]}`
	c := newContext(body, "default")
	steps, _, apiErr := Ingress(c, types.RelayFormatOpenAI)
	require.Nil(t, apiErr)
	assert.Nil(t, steps)
	_, planned := c.Get(planContextKey)
	assert.False(t, planned)

	info := newInfo("rp")
	sent := []byte(body)
	out, apiErr := Outbound(c, info, sent)
	require.Nil(t, apiErr)
	assert.Same(t, &sent[0], &out[0])
	assert.Nil(t, Egress(c, info, out))
	assert.Nil(t, info.RequestPluginSteps)
	assert.Nil(t, info.RequestPluginHeaders)
}

func TestIngressWritesBackTheBody(t *testing.T) {
	setupPlugins(t, `[
		{"id":"redact","name":"Redact","plugin":"rp-stages","enabled":true,"global":true,"config":{"effects":{"ingress":[{"type":"json.patch","ops":[{"op":"replace","path":"/messages/0/content","value":"[redacted]"}]}]}}},
		{"id":"late","name":"Late","plugin":"rp-stages","enabled":true,"config":{"echo":"ingress"}}
	]`)
	c := newContext(`{"model":"gpt","messages":[{"role":"user","content":"mail me at a@b.c"}]}`, "default")
	steps, _, apiErr := Ingress(c, types.RelayFormatOpenAI)
	require.Nil(t, apiErr)
	require.Len(t, steps, 1)
	storage, err := common.GetBodyStorage(c)
	require.NoError(t, err)
	stored, err := storage.Bytes()
	require.NoError(t, err)
	assert.JSONEq(t, `{"model":"gpt","messages":[{"role":"user","content":"[redacted]"}]}`, string(stored))

	// The bound instance's ingress hook runs late, on the upstream body of
	// the attempt; the global one, which ran at ingress, does not run again.
	info := newInfo("late")
	info.FinalRequestRelayFormat = types.RelayFormatClaude
	body, apiErr := Outbound(c, info, []byte(`{"model":"gpt-up","messages":[]}`))
	require.Nil(t, apiErr)
	assert.JSONEq(t, `{"format":"claude","channel":{"id":7,"type":1},"upstreamModel":"gpt-up","headers":null,"media":null}`, gjson.GetBytes(body, "echo_late").Raw)
	assert.Equal(t, StageIngress, info.RequestPluginRecord[0].Stage)
	assert.Equal(t, "echo_late", info.RequestPluginRecord[0].Changes[0].Path)
	assert.Equal(t, "late", info.RequestPluginSteps[0].Instance)
	assert.Equal(t, StageIngress, info.RequestPluginSteps[0].Stage)
	for _, step := range info.RequestPluginSteps[1:] {
		assert.NotEqual(t, StageIngress, step.Stage)
	}
}

func TestPatchOverTheBodyLimit(t *testing.T) {
	limit := constant.MaxRequestBodyMB
	constant.MaxRequestBodyMB = 1
	t.Cleanup(func() { constant.MaxRequestBodyMB = limit })
	padding := strings.Repeat("a", 1<<20)
	setupPlugins(t, `[{"id":"grow","name":"Grow","plugin":"rp-stages","enabled":true,"global":true,"config":{"effects":{"ingress":[{"type":"json.patch","ops":[{"op":"add","path":"/padding","value":"`+padding+`"}]}]}}}]`)
	c := newContext(`{"model":"gpt","messages":[]}`, "default")
	_, _, apiErr := Ingress(c, types.RelayFormatOpenAI)
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusRequestEntityTooLarge, apiErr.StatusCode)
	assert.Equal(t, types.ErrorCodeReadRequestBodyFailed, apiErr.GetErrorCode())

	// An outbound patch that grows the upstream body past the limit is
	// refused the same way and is not retried on another channel.
	setupPlugins(t, `[{"id":"grow","name":"Grow","plugin":"rp-stages","enabled":true,"global":true,"config":{"effects":{"outbound":[{"type":"json.patch","ops":[{"op":"add","path":"/padding","value":"`+padding+`"}]}]}}}]`)
	c = newContext(`{"model":"gpt","messages":[]}`, "default")
	_, _, apiErr = Ingress(c, types.RelayFormatOpenAI)
	require.Nil(t, apiErr)
	_, apiErr = Outbound(c, newInfo(), []byte(`{"model":"gpt-up","messages":[]}`))
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusRequestEntityTooLarge, apiErr.StatusCode)
	assert.True(t, types.IsSkipRetryError(apiErr))

	// Copies of the root double the body: the patch stops at the limit
	// instead of building the body, with the same answer.
	copies := make([]string, 40)
	for index := range copies {
		copies[index] = `{"op":"copy","from":"","path":"/k` + strconv.Itoa(index) + `"}`
	}
	setupPlugins(t, `[{"id":"grow","name":"Grow","plugin":"rp-stages","enabled":true,"global":true,"config":{"effects":{"ingress":[{"type":"json.patch","ops":[`+strings.Join(copies, ",")+`]}]}}}]`)
	steps, _, apiErr := Ingress(newContext(`{"model":"gpt","messages":[]}`, "default"), types.RelayFormatOpenAI)
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusRequestEntityTooLarge, apiErr.StatusCode)
	assert.True(t, types.IsSkipRetryError(apiErr))
	assert.Equal(t, "fail", stepOf(t, steps, "grow", StageIngress).Action)
}

func TestMediaReencode(t *testing.T) {
	noise := image.NewRGBA(image.Rect(0, 0, 256, 256))
	random := rand.New(rand.NewPCG(1, 2))
	for i := range noise.Pix {
		noise.Pix[i] = uint8(random.IntN(256))
	}
	for i := 3; i < len(noise.Pix); i += 4 {
		noise.Pix[i] = 255
	}
	tiny := image.NewRGBA(image.Rect(0, 0, 1, 1))
	tiny.Set(0, 0, color.RGBA{R: 9, A: 255})
	encode := func(img image.Image) string {
		var buffer bytes.Buffer
		require.NoError(t, png.Encode(&buffer, img))
		return base64.StdEncoding.EncodeToString(buffer.Bytes())
	}
	large, small := encode(noise), encode(tiny)
	body := `{"model":"gpt-up","messages":[{"role":"user","content":[
		{"type":"image_url","image_url":{"url":"data:image/png;base64,` + large + `"}},
		{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` + large + `"}},
		{"type":"image_url","image_url":{"url":"data:image/png;base64,` + small + `"}}]}]}`
	setupPlugins(t, `[{"id":"rp","name":"Rp","plugin":"rp-stages","enabled":true,"global":true,"config":{"echo":"outbound","effects":{"outbound":[
		{"type":"media.reencode","media":0,"format":"auto","maxSide":128},
		{"type":"media.reencode","media":1,"format":"jpeg","quality":60},
		{"type":"media.reencode","media":2,"format":"jpeg"}]}}}]`)

	outcome := NewPlan().Run(context.Background(), Call{Stage: StageOutbound, Body: []byte(body)})
	require.Nil(t, outcome.Failed)
	content := gjson.GetBytes(outcome.Body, "messages.0.content")
	url := content.Get("0.image_url.url").Str
	require.True(t, strings.HasPrefix(url, "data:image/jpeg;base64,"))
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(url, "data:image/jpeg;base64,"))
	require.NoError(t, err)
	config, format, err := image.DecodeConfig(bytes.NewReader(decoded))
	require.NoError(t, err)
	assert.Equal(t, "jpeg", format)
	assert.Equal(t, 128, config.Width)
	assert.Equal(t, "image/jpeg", content.Get("1.source.media_type").Str)
	assert.Less(t, len(content.Get("1.source.data").Str), len(large))
	// A re-encode that is not smaller keeps the image.
	assert.Equal(t, "data:image/png;base64,"+small, content.Get("2.image_url.url").Str)
	// The hook saw placeholders, sizes and, at outbound, dimensions.
	assert.JSONEq(t, `[
		{"index":0,"path":"/messages/0/content/0/image_url/url","mimeType":"image/png","bytes":`+strconv.Itoa(len(large)*3/4-strings.Count(large[len(large)-2:], "="))+`,"width":256,"height":256},
		{"index":1,"path":"/messages/0/content/1/source/data","mimeType":"image/png","bytes":`+strconv.Itoa(len(large)*3/4-strings.Count(large[len(large)-2:], "="))+`,"width":256,"height":256},
		{"index":2,"path":"/messages/0/content/2/image_url/url","mimeType":"image/png","bytes":`+strconv.Itoa(len(small)*3/4-strings.Count(small[len(small)-2:], "="))+`,"width":1,"height":1}]`,
		gjson.GetBytes(outcome.Body, "echo_rp.media").Raw)
}

func TestDryRun(t *testing.T) {
	setupPlugins(t, `[
		{"id":"global","name":"Global","plugin":"rp-stages","enabled":true,"global":true,"config":{"effects":{
			"request":[{"type":"reasoning.set","effort":"high"}],
			"outbound":[{"type":"header.patch","set":{"x-vendor":"one"}}]}}},
		{"id":"bound","name":"Bound","plugin":"rp-optional","enabled":true,"config":{"throw":"egress"}}
	]`)
	result := DryRun(context.Background(), DryRunInput{Format: "openai", Model: "gpt", Group: "default", Channel: &jsplugin.TransformChannel{ID: 1, Type: 1}, Bound: []string{"bound"}, Body: []byte(`{"model":"gpt"}`)})
	assert.Nil(t, result.Rejected)
	assert.Nil(t, result.Failed)
	assert.Equal(t, "high", result.ReasoningEffort)
	assert.Equal(t, map[string]string{"X-Vendor": "one"}, result.Headers.Set)
	// The record users would see is part of the result.
	require.Len(t, result.Record, 7)
	assert.Equal(t, StageRequest, result.Record[1].Stage)
	assert.Equal(t, "high", result.Record[1].ReasoningEffort)
	encoded, err := common.Marshal(result)
	require.NoError(t, err)
	// The administrator sees the thrown text of an optional plugin's failure.
	steps := gjson.GetBytes(encoded, "steps").Array()
	last := steps[len(steps)-1]
	assert.Equal(t, "bound", last.Get("instance").Str)
	assert.Equal(t, "Bound", last.Get("name").Str)
	assert.Contains(t, last.Get("error").Str, "secret plugin detail")

	// An editor's unsaved instance runs alone, whatever its scope.
	result = DryRun(context.Background(), DryRunInput{Format: "openai", Model: "gpt", Body: []byte(`{"model":"gpt"}`), Instance: &request_plugin_setting.Instance{
		ID: "try", Name: "Try", Plugin: "rp-stages", Groups: []string{"vip"},
		Config: json.RawMessage(`{"effects":{"request":[{"type":"reasoning.set","effort":"low"}]}}`),
	}})
	assert.Nil(t, result.Failed)
	assert.Equal(t, "low", result.ReasoningEffort)
	assert.Empty(t, result.Headers.Set)
	for _, step := range result.Steps {
		assert.Equal(t, "try", step.Instance)
	}
}

func TestParamOverrideReply(t *testing.T) {
	tctx := jsplugin.TransformContext{Stage: StageOutbound, Model: "gpt"}
	reply, err := ParamOverride(tctx, []byte(`{"model":"gpt"}`), []byte(`{"operations":[{"mode":"set_header","path":"X-A","value":"1"},{"path":"user","mode":"set","value":"u"}]}`))
	require.NoError(t, err)
	assert.JSONEq(t, `{"body":{"model":"gpt","user":"u"},"headers":{"set":{"x-a":"1"}}}`, string(reply))

	reply, err = ParamOverride(tctx, []byte(`{}`), []byte(`{"operations":[{"mode":"return_error","value":{"message":"Not here","code":"Bad Code!"}}]}`))
	require.NoError(t, err)
	assert.JSONEq(t, `{"reject":{"code":"param_override","message":"Not here"}}`, string(reply))

	// The channel's header override stays out of the plugin's reach: a value
	// an administrator set cannot be read into the body.
	cacheEnabled := common.MemoryCacheEnabled
	common.MemoryCacheEnabled = true
	t.Cleanup(func() { common.MemoryCacheEnabled = cacheEnabled })
	model.CacheUpdateChannel(&model.Channel{Id: 990601, HeaderOverride: common.GetPointer(`{"X-Secret":"s3cret"}`)})
	tctx.Channel = &jsplugin.TransformChannel{ID: 990601, Type: 1}
	reply, err = ParamOverride(tctx, []byte(`{"model":"gpt"}`), []byte(`{"operations":[{"mode":"sync_fields","from":"header:x-secret","to":"json:leak"}]}`))
	require.NoError(t, err)
	assert.JSONEq(t, `{"body":{"model":"gpt"}}`, string(reply))
}

func TestPublicRecord(t *testing.T) {
	long := strings.Repeat("x", 100)
	setupPlugins(t, `[{"id":"rp","name":"Hidden name","plugin":"rp-stages","enabled":true,"global":true,"config":{
		"notice":{"en":"Personal data was hidden","zh":"已隐藏个人信息"},
		"effects":{"ingress":[{"type":"json.patch","ops":[
			{"op":"replace","path":"/messages/1/content","value":"`+long+`"},
			{"op":"add","path":"/temperature","value":0.5},
			{"op":"remove","path":"/metadata"},
			{"op":"move","from":"/a/b","path":"/c"},
			{"op":"test","path":"/model","value":"gpt"},
			{"op":"add","path":"/tools","value":[{"x":1},{"y":2}]},
			{"op":"add","path":"/extra","value":{"p":1,"q":2,"r":3}},
			{"op":"add","path":"/messages/-","value":{"role":"user","content":"x"}},
			{"op":"replace","path":"/messages/0/content","value":"short text"}]}]}}}]`)
	body := []byte(`{"model":"gpt","messages":[{"role":"system","content":"s"},{"role":"user","content":"my mail is a@b.c"}],"metadata":{"k":"v"},"a":{"b":1}}`)

	outcome := NewPlan().Run(context.Background(), Call{Stage: StageIngress, Body: body})
	require.Nil(t, outcome.Failed)
	record, err := common.Marshal(outcome.Record)
	require.NoError(t, err)
	assert.JSONEq(t, `[{"plugin":"rp-stages","name":{"en":"Stages"},"stage":"ingress","changes":[
		{"op":"replace","path":"messages[1].content","type":"string","length":100},
		{"op":"add","path":"temperature","value":0.5},
		{"op":"remove","path":"metadata"},
		{"op":"move","from":"a.b","path":"c"},
		{"op":"add","path":"tools","type":"array","length":2},
		{"op":"add","path":"extra","type":"object","length":3},
		{"op":"add","path":"messages[-]","type":"object","length":2},
		{"op":"replace","path":"messages[0].content","value":"short text"}],
		"findings":[{"category":"test","count":2}],
		"notice":{"en":"Personal data was hidden","zh":"已隐藏个人信息"}}]`, string(record))
	// Old values and matched text never appear.
	assert.NotContains(t, string(record), "a@b.c")
	assert.NotContains(t, string(record), `"v"`)
}

func TestPublicFindingProjection(t *testing.T) {
	registry := jsplugin.DefaultRegistry
	jsplugin.DefaultRegistry = jsplugin.NewRegistry()
	t.Cleanup(func() { jsplugin.DefaultRegistry = registry })

	for _, tc := range []struct {
		name      string
		plugin    string
		findings  string
		wantStage []relaycommon.RequestPluginCount
		wantReply []relaycommon.RequestPluginCount
	}{
		{
			name: "private rules sharing a category stay private and their reply counts merge", plugin: "rp-findings",
			findings:  `[{"rule":"private-one","category":"email","count":1},{"rule":"private-two","category":"email","count":2}]`,
			wantStage: []relaycommon.RequestPluginCount{{Category: "email", Count: 1}, {Category: "email", Count: 2}},
			wantReply: []relaycommon.RequestPluginCount{{Category: "email", Count: 3}},
		},
		{
			name: "another plugin cannot expose a rule named keywords", plugin: "rp-findings",
			findings:  `[{"rule":"keywords","category":"custom","count":2}]`,
			wantStage: []relaycommon.RequestPluginCount{{Category: "custom", Count: 2}},
			wantReply: []relaycommon.RequestPluginCount{{Category: "custom", Count: 2}},
		},
		{
			name: "a non-keyword request-filter rule stays private", plugin: "request-filter",
			findings: `[{"rule":"private-rule","category":"policy","count":1}]`,
		},
		{
			name: "request-filter keywords remain administrator only", plugin: "request-filter",
			findings: `[{"rule":"keywords","category":"Project Falcon","count":2}]`,
		},
		{
			name: "a request-filter finding without words does not expose its rule", plugin: "request-filter",
			findings: `[{"rule":"keywords","count":1}]`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := fmt.Sprintf(`export const meta = {apiVersion: 1, key: %q, name: "Findings", version: "1.0.0", author: {name: "Test"}};
export function ingress() { return {action: "continue", findings: %s}; }
export function reply() { return {action: "continue", findings: %s}; }`, tc.plugin, tc.findings, tc.findings)
			plugin, err := jsplugin.DefaultRegistry.Register(source, jsplugin.Options{})
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, jsplugin.DefaultRegistry.Unregister(plugin.Meta.Key)) })
			reply := "reply body stays private"
			result := DryRun(t.Context(), DryRunInput{
				Format: "openai", Model: "gpt", Group: "default", Body: []byte(`{"prompt":"request body stays private"}`), Reply: &reply,
				Instance: &request_plugin_setting.Instance{ID: "findings", Name: "Findings", Plugin: tc.plugin, Config: []byte(`{}`)},
			})
			require.Nil(t, result.Failed)
			require.Nil(t, result.Rejected)
			if tc.plugin == "request-filter" {
				assert.Empty(t, result.Record)
			} else {
				require.Len(t, result.Record, 2)
				assert.Equal(t, StageIngress, result.Record[0].Stage)
				assert.Equal(t, tc.wantStage, result.Record[0].Findings)
				assert.Equal(t, StageReply, result.Record[1].Stage)
				assert.Equal(t, tc.wantReply, result.Record[1].Findings)
			}
			var wantAudit []relaycommon.RequestPluginFinding
			require.NoError(t, common.UnmarshalJsonStr(tc.findings, &wantAudit))
			require.Len(t, result.Steps, 2)
			assert.Equal(t, wantAudit, result.Steps[0].Findings)
			assert.Equal(t, wantAudit, result.Steps[1].Findings)
			encoded, err := common.Marshal(result.Record)
			require.NoError(t, err)
			assert.NotContains(t, string(encoded), "request body stays private")
			assert.NotContains(t, string(encoded), "reply body stays private")
		})
	}
}

func TestPublicRecordCaps(t *testing.T) {
	ops := make([]requestpatch.Operation, 25)
	for index := range ops {
		ops[index] = requestpatch.Operation{Op: "add", Path: "/k" + strconv.Itoa(index), Value: []byte("1")}
	}
	changes, more := describeChanges([]requestpatch.Effect{{Type: requestpatch.EffectJSONPatch, Ops: ops}}, []byte(`{}`), []byte(`{}`))
	assert.Len(t, changes, 20)
	assert.Equal(t, 5, more)
	assert.Len(t, []rune(dottedPath("/"+strings.Repeat("a", 300), []byte(`{}`))), 256)

	entries := make([]relaycommon.RequestPluginRecord, 40)
	for index := range entries {
		entries[index] = relaycommon.RequestPluginRecord{Plugin: "p", Stage: StageIngress, Findings: []relaycommon.RequestPluginCount{{Count: 1}}}
	}
	capped := relaycommon.CapRequestPluginRecord(entries)
	require.Len(t, capped, 33)
	assert.Equal(t, relaycommon.RequestPluginRecord{Truncated: 8}, capped[32])

	notice := map[string]string{"en": strings.Repeat("n", 200), "zh": strings.Repeat("字", 200)}
	for index := range entries {
		entries[index].Notice = notice
	}
	capped = relaycommon.CapRequestPluginRecord(entries)
	encoded, err := common.Marshal(capped)
	require.NoError(t, err)
	assert.LessOrEqual(t, len(encoded), 8<<10)
	assert.Equal(t, 40-(len(capped)-1), capped[len(capped)-1].Truncated)
}

func TestRequestFilterGoMatchesShippedPlugin(t *testing.T) {
	source, err := plugins.Source("request-filter")
	require.NoError(t, err)
	plugin, err := jsplugin.CompilePlugin(source, jsplugin.Options{Key: "request-filter"})
	require.NoError(t, err)
	// The subset answers for one exact bundled program. Once a bundled program
	// change lands without a fresh proof, every row must run JavaScript instead;
	// the rows then assert that fallback against the same real-hook oracle.
	proven := fmt.Sprintf("%x", plugin.Engine.SourceSHA256()) == "173337629ca3b160d13e9c3647a3746bb30b53e5693d75af0a0b18c831dd4fd6"
	for _, tc := range []struct {
		name, format, body, config string
		reject                     bool
	}{
		{"historical user stays checked", "openai", `{"messages":[{"role":"user","content":"project falcon"},{"role":"assistant","content":"ok"},{"role":"user","content":"new question"}]}`, `{"rules":[{"id":"private-falcon","pattern":"project falcon"}]}`, true},
		{"assistant and tool stay data", "openai", `{"messages":[{"role":"assistant","content":"project falcon"},{"role":"tool","content":"project falcon"},{"role":"user","content":"clean"}]}`, `{"rules":[{"pattern":"project falcon"}]}`, false},
		{"system and developer history are request text", "openai", `{"messages":[{"role":"system","content":"project falcon"},{"role":"developer","content":"clean"}]}`, `{"rules":[{"pattern":"project falcon"}]}`, true},
		{"role omitted history is request text", "openai", `{"messages":[{"content":"project falcon"}]}`, `{"rules":[{"pattern":"project falcon"}]}`, true},
		{"claude tool result excluded", "claude", `{"messages":[{"role":"user","content":[{"type":"tool_result","content":"project falcon"},{"type":"text","text":"clean"}]}]}`, `{"rules":[{"pattern":"project falcon"}]}`, false},
		{"responses function output excluded", "openai_responses", `{"input":[{"type":"function_call_output","output":"project falcon"},{"type":"message","role":"user","content":[{"type":"input_text","text":"clean"}]}]}`, `{"rules":[{"pattern":"project falcon"}]}`, false},
		{"responses unroled text checked", "openai_responses", `{"input":[{"type":"input_text","text":"Project Falcon"}]}`, `{"rules":[{"pattern":"project falcon"}]}`, true},
		{"responses developer role retained", "openai_responses", `{"input":[{"role":"developer","content":"project falcon"}]}`, `{"rules":[{"pattern":"project falcon"}]}`, true},
		{"responses assistant role excluded", "openai_responses", `{"input":[{"role":"assistant","content":"project falcon"},{"type":"message","role":"user","content":"clean"}]}`, `{"rules":[{"pattern":"project falcon"}]}`, false},
		{"gemini response excluded", "gemini", `{"contents":[{"role":"user","parts":[{"functionResponse":{"name":"read","response":{"content":"project falcon"}}},{"text":"clean"}]}]}`, `{"rules":[{"pattern":"project falcon"}]}`, false},
		{"gemini model turn excluded", "gemini", `{"contents":[{"role":"model","parts":[{"text":"project falcon"}]},{"role":"user","parts":[{"text":"clean"}]}]}`, `{"rules":[{"pattern":"project falcon"}]}`, false},
		{"gemini system role retained", "gemini", `{"contents":[{"role":"system","parts":[{"text":"project falcon"}]}]}`, `{"rules":[{"pattern":"project falcon"}]}`, true},
		{"rule ordering across messages", "openai", `{"messages":[{"role":"user","content":"second"},{"role":"user","content":"first"}]}`, `{"rules":[{"id":"first-rule","pattern":"first"},{"id":"second-rule","pattern":"second"}]}`, true},
		{"keywords order and dedup", "openai", `{"messages":[{"role":"user","content":"beta beta"},{"role":"user","content":"alpha beta"}]}`, `{"keywords":"alpha\nbeta"}`, true},
		{"tool declarations surface", "openai", `{"messages":[{"role":"user","content":"clean"}],"tools":[{"type":"function","function":{"name":"project falcon","parameters":{"type":"object","properties":{"x":{"type":"string"}}}}}]}`, `{"rules":[{"pattern":"project falcon"}]}`, true},
		{"observe rule", "openai", `{"messages":[{"role":"user","content":"project falcon"}]}`, `{"hitAction":"observe","rules":[{"id":"secret-rule","pattern":"project falcon"}]}`, false},
		{"observe keywords", "openai", `{"messages":[{"role":"user","content":"project falcon"}]}`, `{"hitAction":"observe","keywords":"project falcon"}`, false},
		{"prompt text and marker", "openai", `{"prompt":["[media:42]","[media:falcon]","project falcon"]}`, `{"rules":[{"pattern":"project falcon","caseSensitive":true}]}`, true},
		{"system precedes responses keyword order", "openai_responses", `{"system":"alpha","input":[{"role":"user","content":"beta"}]}`, `{"keywords":"alpha\nbeta"}`, true},
		{"empty tools remain JSON text", "openai", `{"messages":[{"role":"user","content":"hello"}],"tools":[]}`, `{"rules":[{"id":"empty-tools","pattern":"[]","caseSensitive":true}]}`, true},
		{"empty responses metadata observed", "openai_responses", `{"input":"hello","metadata":{}}`, `{"hitAction":"observe","rules":[{"id":"empty-json","pattern":"{}","caseSensitive":true}]}`, false},
		{"empty responses text remains JSON text", "openai_responses", `{"input":"hello","text":{}}`, `{"rules":[{"pattern":"{}","caseSensitive":true}]}`, true},
		{"empty responses tool choice remains JSON text", "openai_responses", `{"input":"hello","tool_choice":[]}`, `{"rules":[{"pattern":"[]","caseSensitive":true}]}`, true},
		{"empty prompt object remains JSON text", "openai", `{"messages":[{"role":"user","content":"hello"}],"prompt":{}}`, `{"rules":[{"pattern":"{}","caseSensitive":true}]}`, true},
		{"absent JSON surfaces stay absent", "openai_responses", `{"input":"hello"}`, `{"rules":[{"pattern":"{}","caseSensitive":true}]}`, false},
		{"null JSON surfaces are ignored", "openai_responses", `{"input":"hello","metadata":null,"text":null,"tool_choice":null}`, `{"rules":[{"pattern":"null","caseSensitive":true}]}`, false},
		{"system tool declarations remain checked in user scope", "claude", `{"system":[{"type":"tool_use","name":"project falcon","input":{}}],"messages":[{"role":"user","content":"hello"}]}`, `{"scope":"user","rules":[{"pattern":"project falcon"}]}`, true},
		{"system instruction function call remains checked in user scope", "gemini", `{"systemInstruction":{"parts":[{"functionCall":{"name":"project falcon","args":{}}}]},"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`, `{"scope":"user","rules":[{"pattern":"project falcon"}]}`, true},
		{"system tool input preserves empty JSON", "claude", `{"system":[{"type":"tool_use","name":"lookup","input":{}}],"messages":[]}`, `{"rules":[{"pattern":"{}","caseSensitive":true}]}`, true},
		{"system function args retain source JSON order", "gemini", `{"systemInstruction":{"parts":[{"functionCall":{"name":"lookup","args":{"beta":1,"alpha":2}}}]},"contents":[]}`, `{"rules":[{"pattern":"\"beta\":1,\"alpha\":2","caseSensitive":true}]}`, true},
		{"system function args preserve zero false and empty containers", "gemini", `{"systemInstruction":{"parts":[{"functionCall":{"name":"lookup","args":[0,false,{},[]]}}]},"contents":[]}`, `{"rules":[{"pattern":"[0,false,{},[]]","caseSensitive":true}]}`, true},
		{"system function response retains value order", "gemini", `{"system_instruction":{"parts":[{"function_response":{"name":"lookup","response":{"beta":"beta","alpha":"alpha"}}}]},"contents":[]}`, `{"hitAction":"observe","keywords":"alpha\nbeta"}`, false},
		{"snake system instruction empty function response remains JSON text", "gemini", `{"system_instruction":{"parts":[{"function_response":{"name":"lookup","response":{"data":{}}}}]},"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`, `{"hitAction":"observe","rules":[{"id":"empty-args","pattern":"{}","caseSensitive":true}]}`, false},
		{"system tool result remains checked", "claude", `{"system":[{"type":"tool_result","content":[{"type":"search_result","result":"project falcon"}]}],"messages":[{"role":"user","content":"hello"}]}`, `{"scope":"user","rules":[{"pattern":"project falcon"}]}`, true},
		{"empty content part type is not an absent type", "gemini", `{"contents":[{"role":"user","parts":[{"type":"","text":"project falcon"}]}]}`, `{"rules":[{"pattern":"project falcon"}]}`, false},
		{"empty part type retains system function call", "gemini", `{"systemInstruction":{"parts":[{"type":"","text":"ignored","functionCall":{"name":"project falcon","args":{}}}]},"contents":[{"role":"user","parts":[{"text":"clean"}]}]}`, `{"rules":[{"pattern":"project falcon"}]}`, true},
		{"null part type retains system function response", "gemini", `{"system_instruction":{"parts":[{"type":null,"text":"ignored","function_response":{"name":"lookup","response":{"value":"project falcon"}}}]},"contents":[]}`, `{"rules":[{"pattern":"project falcon"}]}`, true},
		{"truthy camel function member suppresses snake alias", "gemini", `{"systemInstruction":{"parts":[{"functionCall":"not an object","function_call":{"name":"project falcon"}}]},"contents":[]}`, `{"rules":[{"pattern":"project falcon"}]}`, false},
		{"false camel function member permits snake alias", "gemini", `{"systemInstruction":{"parts":[{"functionCall":false,"function_call":{"name":"project falcon"}}]},"contents":[]}`, `{"rules":[{"pattern":"project falcon"}]}`, true},
		{"Gemini function arguments extension is not args", "gemini", `{"systemInstruction":{"parts":[{"functionCall":{"name":"lookup","arguments":"project falcon"}}]},"contents":[]}`, `{"rules":[{"pattern":"project falcon"}]}`, false},
		{"Gemini reads parts rather than content extension", "gemini", `{"contents":[{"role":"user","content":"project falcon","parts":[{"text":"clean"}]}]}`, `{"rules":[{"pattern":"project falcon"}]}`, false},
		{"message without content does not read text extension", "openai", `{"messages":[{"role":"user","type":"text","text":"project falcon"}]}`, `{"rules":[{"pattern":"project falcon"}]}`, false},
		{"message content name and tools keep keyword order", "openai", `{"messages":[{"role":"user","content":"alpha","name":"beta","tools":{"description":"gamma"}}]}`, `{"hitAction":"observe","keywords":"gamma\nbeta\nalpha"}`, false},
		{"explicit Responses name precedes arguments", "openai_responses", `{"input":[{"role":"developer","type":"function_call","name":"alpha","arguments":"beta"}]}`, `{"hitAction":"observe","keywords":"beta\nalpha"}`, false},
		{"explicit null Responses content suppresses arguments", "openai_responses", `{"input":[{"role":null,"type":"function_call","name":"lookup","content":null,"arguments":"project falcon"}]}`, `{"rules":[{"pattern":"project falcon"}]}`, false},
		{"explicit developer Responses role retains function arguments", "openai_responses", `{"input":[{"role":"developer","type":"function_call","name":"lookup","arguments":"project falcon"}]}`, `{"rules":[{"pattern":"project falcon"}]}`, true},
		{"explicit null Responses role retains custom tool input", "openai_responses", `{"input":[{"role":null,"type":"custom_tool_call","name":"lookup","input":"project falcon"}]}`, `{"rules":[{"pattern":"project falcon"}]}`, true},
		{"explicit Responses role retains empty JSON arguments", "openai_responses", `{"input":[{"role":"developer","type":"function_call","arguments":{}}]}`, `{"rules":[{"pattern":"{}","caseSensitive":true}]}`, true},
		{"explicit user Responses role retains function output", "openai_responses", `{"input":[{"role":"user","type":"function_call_output","output":"project falcon"}]}`, `{"rules":[{"pattern":"project falcon"}]}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config, err := plugin.ValidateConfig([]byte(tc.config))
			require.NoError(t, err)
			instance := request_plugin_setting.Instance{ID: "r9-golden-" + tc.name, Plugin: "request-filter", Config: config}
			call := Call{Stage: StageIngress, Format: tc.format, Body: []byte(tc.body)}
			plan := &Plan{}
			got, supported := plan.filterInstance(t.Context(), call, &instance, plugin, call.Body)
			want, err := plugin.CallTransform(t.Context(), jsplugin.TransformContext{Stage: StageIngress, Format: tc.format, Config: config, Instance: jsplugin.TransformInstance{ID: instance.ID}}, jsplugin.TransformRequest{Body: call.Body})
			require.NoError(t, err)
			if !proven {
				require.False(t, supported, "an unproven bundled program must run its JavaScript")
				next, class, err := plan.runInstance(t.Context(), call, &instance, plugin, call.Body, nil)
				require.NoError(t, err)
				assert.Empty(t, class)
				// The shipped program decides; this row only holds the host fast
				// path off it, so a changed program cannot silently disagree.
				assert.Equal(t, want.Action == "reject", next.reject != nil)
				return
			}
			require.True(t, supported, "the golden must exercise Go, not the JS fallback")
			assert.Equal(t, want, got)
			assert.Equal(t, tc.reject, got.Action == "reject")
			parts := len(plan.filterParts)
			call.Stage = StageEgress
			again, supported := plan.filterInstance(t.Context(), call, &instance, plugin, call.Body)
			require.True(t, supported)
			assert.Equal(t, got, again)
			assert.Len(t, plan.filterParts, parts, "unchanged egress reuses every per-message verdict")
		})
	}
}

func TestRequestFilterFastPathLargeKeywordListAndUnicode(t *testing.T) {
	source, err := plugins.Source("request-filter")
	require.NoError(t, err)
	plugin, err := jsplugin.CompilePlugin(source, jsplugin.Options{Key: "request-filter"})
	require.NoError(t, err)
	require.True(t, filterSubsetApplies(plugin.Engine.SourceSHA256()), "the shipped program must have a verified Go subset")
	words := make([]string, 48)
	for index := range words {
		words[index] = fmt.Sprintf("词%02d", index)
	}
	largeWords, err := common.Marshal(strings.Join(words, "\n") + "\nalpha\nBeta")
	require.NoError(t, err)
	for _, tc := range []struct {
		name, config, body string
	}{
		{"keyword list over 32 words stays in Go", `{"keywords":` + string(largeWords) + `}`, `{"messages":[{"role":"user","content":"one"},{"role":"user","content":"词40 词02 ALPHA 词07 词33"}]}`},
		{"keyword list over 32 words keeps first end order", `{"hitAction":"observe","keywords":` + string(largeWords) + `}`, `{"messages":[{"role":"user","content":"词45 词01 词45 词45 词45 词45 词45 词45 词45 词45 词45"}]}`},
		{"case-insensitive Chinese rule", `{"rules":[{"id":"cn","pattern":"项目计划"}]}`, `{"messages":[{"role":"user","content":"请查看项目计划"}]}`},
		{"case-insensitive non-ASCII Latin rule", `{"rules":[{"id":"cafe","pattern":"Café"}]}`, `{"messages":[{"role":"user","content":"CAFÉ au lait"}]}`},
		{"case-insensitive Cyrillic rule", `{"rules":[{"id":"cyr","pattern":"Привет"}]}`, `{"messages":[{"role":"user","content":"пРИВЕТ мир"}]}`},
		{"Greek capital sigma falls back to JavaScript", `{"rules":[{"id":"gr","pattern":"Σοφία"}]}`, `{"messages":[{"role":"user","content":"ΣΟΦΊΑ"}]}`},
		{"case-insensitive lowercase Greek rule", `{"rules":[{"id":"gr","pattern":"σοφία"}]}`, `{"messages":[{"role":"user","content":"μια σοφία εδώ"}]}`},
		{"case-sensitive Greek rule with sigma", `{"rules":[{"id":"gr","caseSensitive":true,"pattern":"οδος"}]}`, `{"messages":[{"role":"user","content":"οδος"}]}`},
		{"case-sensitive non-ASCII rule", `{"rules":[{"id":"cn","caseSensitive":true,"pattern":"项目计划"}]}`, `{"messages":[{"role":"user","content":"请查看项目计划"}]}`},
		{"case-sensitive non-ASCII rule differs from lowercase text", `{"rules":[{"id":"cafe","caseSensitive":true,"pattern":"Café"}]}`, `{"messages":[{"role":"user","content":"CAFÉ au lait"}]}`},
		{"Turkish dotted capital I keyword text falls back to JavaScript", `{"rules":[{"id":"i","pattern":"İstanbul"}]}`, `{"messages":[{"role":"user","content":"i\u0307stanbul"}]}`},
		{"Turkish dotted capital I clean text falls back to JavaScript", `{"rules":[{"id":"i","pattern":"istanbul"}]}`, `{"messages":[{"role":"user","content":"İSTANBUL"}]}`},
		{"Greek capital sigma pattern falls back to JavaScript", `{"rules":[{"id":"gr","pattern":"ΟΔΟΣ"}]}`, `{"messages":[{"role":"user","content":"η οδοσ"}]}`},
		{"Greek capital sigma text falls back to JavaScript", `{"rules":[{"id":"gr","pattern":"οδοσ"}]}`, `{"messages":[{"role":"user","content":"ΟΔΟΣ"}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config, err := plugin.ValidateConfig([]byte(tc.config))
			require.NoError(t, err)
			instance := request_plugin_setting.Instance{ID: "fastpath-" + tc.name, Plugin: "request-filter", Config: config}
			call := Call{Stage: StageIngress, Format: "openai", Body: []byte(tc.body)}
			got, supported := (&Plan{}).filterInstance(t.Context(), call, &instance, plugin, call.Body)
			want, err := plugin.CallTransform(t.Context(), jsplugin.TransformContext{Stage: StageIngress, Format: call.Format, Config: config, Instance: jsplugin.TransformInstance{ID: instance.ID}}, jsplugin.TransformRequest{Body: call.Body})
			require.NoError(t, err)
			if strings.Contains(tc.name, "falls back to JavaScript") {
				assert.False(t, supported, "a code point JavaScript lowers differently must run JavaScript")
				return
			}
			require.True(t, supported, "the fast path must answer the case")
			assert.Equal(t, want, got)
		})
	}
	// A keyword list over 32 words with the first 32 already found keeps the
	// same first-end order as the JavaScript matcher.
	config, err := plugin.ValidateConfig([]byte(`{"keywords":` + string(largeWords) + `}`))
	require.NoError(t, err)
	for _, body := range []string{
		`{"messages":[{"role":"user","content":"alpha Beta 词03 词04 词05 词06 词07 词08 词09 词10 词11 词12 词13 词14 词15 词16 词17 词18 词19 词20 词21 词22 词23 词24 词25 词26 词27 词28 词29 词30 词31 词32 词33 词34 词40 词41 词42 词43 词44 词45 词46 词47"}]}`,
		`{"messages":[{"role":"user","content":"词47 词46 词45 词44 词43 词42 词41 词40 词39 词38 词37 词36 词35 词34 词33 词32 词31 词30 词29 词28 词27 词26 词25 词24 词23 词22 词21 词20 词19 词18 词17 词16 词15 词14 词13 词12 词11 词10 词09 词08 词07 词06 词05 词04 词03 词02 词01 alpha Beta"}]}`,
	} {
		instance := request_plugin_setting.Instance{ID: "fastpath-32-cap", Plugin: "request-filter", Config: config}
		call := Call{Stage: StageIngress, Format: "openai", Body: []byte(body)}
		got, supported := (&Plan{}).filterInstance(t.Context(), call, &instance, plugin, call.Body)
		want, err := plugin.CallTransform(t.Context(), jsplugin.TransformContext{Stage: StageIngress, Format: call.Format, Config: config, Instance: jsplugin.TransformInstance{ID: instance.ID}}, jsplugin.TransformRequest{Body: call.Body})
		require.NoError(t, err)
		require.True(t, supported)
		assert.Equal(t, want, got)
		require.NotNil(t, got.Findings)
		assert.Equal(t, 32, got.Findings[0].Count)
	}
}

func TestRequestFilterReviewHookBudget(t *testing.T) {
	// A configured review timeout is what the site-model call itself gets, so
	// the hook needs that window plus the margin before it applies its verdict;
	// the engine's MaxCallTimeout caps an out-of-range setting.
	require.Equal(t, 10*time.Second, filterReviewHookTimeout([]byte(`{"reviewTimeoutSeconds":5}`)))
	require.Equal(t, 10*time.Second, filterReviewHookTimeout([]byte(`{"reviewEnabled":true}`)))
	require.Equal(t, 20*time.Second, filterReviewHookTimeout([]byte(`{"reviewTimeoutSeconds":15}`)))
	require.Greater(t, filterReviewHookTimeout([]byte(`{"reviewTimeoutSeconds":15}`)), 5*time.Second, "a 15s review is never stopped by the 5s default")
	require.Equal(t, 20*time.Second, filterReviewHookTimeout([]byte(`{"reviewTimeoutSeconds":600}`)), "the schema's 15s review ceiling bounds the hook")
	// The fast path keeps declining a review instance, so its Javascript chain
	// is what receives the extended timeout.
	source, err := plugins.Source("request-filter")
	require.NoError(t, err)
	plugin, err := jsplugin.CompilePlugin(source, jsplugin.Options{Key: "request-filter"})
	require.NoError(t, err)
	body := []byte(`{"messages":[{"role":"user","content":"project falcon"}]}`)
	for _, config := range []string{`{"reviewEnabled":true,"rules":[{"id":"falcon","pattern":"project falcon"}]}`, `{"reviewEnabled":true,"keywords":"project falcon"}`} {
		got, supported := (&Plan{}).filterInstance(t.Context(), Call{Stage: StageIngress, Format: "openai", Body: body}, &request_plugin_setting.Instance{ID: "review-timeout-fast", Plugin: "request-filter", Config: []byte(config)}, plugin, body)
		assert.False(t, supported)
		assert.Equal(t, jsplugin.TransformResult{}, got)
	}
}

func TestRequestFilterReviewTimeoutOutlivesDefaultCallTimeout(t *testing.T) {
	require.NoError(t, i18n.Init())
	previousRegistry := jsplugin.DefaultRegistry
	jsplugin.DefaultRegistry = jsplugin.NewRegistry()
	t.Cleanup(func() { jsplugin.DefaultRegistry = previousRegistry })
	// The hook of the shipped program waits inside utils.reviewModel longer
	// than the engine's 5s default: the review's own timeout must carry it.
	previousRedis := common.RedisEnabled
	common.RedisEnabled = false
	previousReview := reviewRelay.Load()
	t.Cleanup(func() { common.RedisEnabled = previousRedis; reviewRelay.Store(previousReview) })
	source, err := plugins.Source("request-filter")
	require.NoError(t, err)
	_, err = jsplugin.DefaultRegistry.Register(source, jsplugin.Options{Key: "request-filter", Concurrency: 1})
	require.NoError(t, err)
	token := newReviewToken(t, "SyntheticReviewTimeoutCredential1234567890")
	encoded, err := common.Marshal(map[string]any{"reviewEnabled": true, "reviewModel": "saved-model", "reviewEndpoint": "/v1/chat/completions", "reviewPrompt": "saved administrator policy", "reviewTimeoutSeconds": 6, "reviewTokenId": token.Id, "keywords": "project falcon"})
	require.NoError(t, err)
	instances, err := common.Marshal([]request_plugin_setting.Instance{{ID: "review-timeout", Plugin: "request-filter", ReviewOwnerID: token.UserId, Name: "Review", Enabled: true, Global: true, Config: encoded}})
	require.NoError(t, err)
	setInstances(t, string(instances))
	// The review relay waits past the engine's 5s default and answers.
	waited := make(chan time.Duration, 1)
	SetReviewRelayFunc(func(ctx context.Context, credential []byte, request jsplugin.ReviewModelRequest) jsplugin.ReviewModelResult {
		call := common.SiteReviewFrom(common.WithSiteReviewCall(ctx, "source", request.Model))
		if call.ClaimDispatch() != nil {
			return jsplugin.ReviewFailure("rate_limited")
		}
		require.Equal(t, 6000, request.TimeoutMS)
		started := time.Now()
		select {
		case <-time.After(5600 * time.Millisecond):
		case <-ctx.Done():
			return jsplugin.ReviewFailure("timeout")
		}
		waited <- time.Since(started)
		return jsplugin.ReviewModelResult{Verdict: "allowed", Category: "none"}
	})
	t.Cleanup(func() {
		reviewCosts.Lock()
		reviewCosts.verdicts = map[[32]byte]reviewCacheEntry{}
		reviewCosts.inflight = map[[32]byte]*reviewFlight{}
		reviewCosts.users = map[int][]time.Time{}
		reviewCosts.Unlock()
	})
	plan := newPlanOf(request_plugin_setting.GetInstances())
	require.NotNil(t, plan)
	body := []byte(`{"messages":[{"role":"user","content":"project falcon please"}]}`)
	outcome := plan.Run(t.Context(), Call{Stage: StageIngress, Format: "openai", Body: body, User: jsplugin.TransformUser{ID: 812352, Username: "review-user"}})
	require.Nil(t, outcome.Failed, "the review outlives the default call timeout instead of failing the request")
	assert.Nil(t, outcome.Rejected)
	require.Len(t, outcome.Steps, 1)
	require.NotNil(t, outcome.Steps[0].Review)
	assert.Equal(t, "allowed", outcome.Steps[0].Review.Verdict)
	require.Len(t, waited, 1)
	assert.Greater(t, <-waited, 5*time.Second)
}

func TestRequestFilterPlainHookStillHasBoundedTimeout(t *testing.T) {
	require.NoError(t, i18n.Init())
	plugin, err := jsplugin.DefaultRegistry.Register(`export const meta={apiVersion:1,key:"rp-slow-plain",name:"Slow",version:"1.0.0",author:{name:"Test"}};
export function ingress(){for(;;){}}`, jsplugin.Options{Key: "rp-slow-plain", Timeout: 150 * time.Millisecond, Concurrency: 1})
	require.NoError(t, err)
	t.Cleanup(func() { _ = jsplugin.DefaultRegistry.Unregister(plugin.Meta.Key) })
	plan := &Plan{instances: []request_plugin_setting.Instance{{ID: "slow-plain", Plugin: "rp-slow-plain", Name: "Slow", Enabled: true, Global: true, Config: []byte(`{}`)}}}
	call := Call{Stage: StageIngress, Format: "openai", Body: []byte(`{"messages":[{"role":"user","content":"hello"}]}`)}
	started := time.Now()
	_, class, err := plan.runInstance(t.Context(), call, &plan.instances[0], plugin, call.Body, nil)
	require.Error(t, err)
	assert.Equal(t, jsplugin.TransformErrorTimeout, class)
	assert.Less(t, time.Since(started), 2*time.Second, "a hook without a review keeps the engine's bounded timeout")
}

func TestRequestFilterGeminiDocumentMatchesJavaScript(t *testing.T) {
	require.NoError(t, i18n.Init())
	source, err := plugins.Source("request-filter")
	require.NoError(t, err)
	plugin, err := jsplugin.DefaultRegistry.Register(source, jsplugin.Options{Key: "request-filter"})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, jsplugin.DefaultRegistry.Unregister(plugin.Meta.Key)) })
	pdf := base64.StdEncoding.EncodeToString(testPDF("Forbidden plan", ""))
	for _, tc := range []struct {
		name, format, body string
		reference          bool
	}{
		{"user inlineData", "gemini", `{"contents":[{"role":"user","parts":[{"text":"Please read the document"},{"inlineData":{"mimeType":"application/pdf","data":"PDF"}}]}]}`, false},
		{"user inline_data", "gemini", `{"contents":[{"role":"user","parts":[{"inline_data":{"mime_type":"application/pdf","data":"PDF"}}]}]}`, false},
		{"escaped inline key", "gemini", `{"contents":[{"role":"user","parts":[{"\u0069nlineData":{"mimeType":"application/pdf","data":"PDF"}}]}]}`, false},
		{"model turn attachment", "gemini", `{"contents":[{"role":"model","parts":[{"inlineData":{"mimeType":"application/pdf","data":"PDF"}}]},{"role":"user","parts":[{"text":"clean"}]}]}`, false},
		{"thought attachment", "gemini", `{"contents":[{"role":"user","parts":[{"thought":true,"inline_data":{"mime_type":"application/pdf","data":"PDF"}},{"text":"clean"}]}]}`, false},
		{"function response attachment", "gemini", `{"contents":[{"role":"user","parts":[{"functionResponse":{"name":"lookup","response":{"result":"attached"},"parts":[{"inlineData":{"mimeType":"application/pdf","data":"PDF"}}]}},{"text":"clean"}]}]}`, false},
		{"escaped assistant document source", "claude", `{"messages":[{"role":"assistant","content":[{"type":"document","sou\u0072ce":{"type":"base64","media_type":"application/pdf","data":"PDF"}}]},{"role":"user","content":"clean"}]}`, false},
		{"tool result attachment", "claude", `{"messages":[{"role":"user","content":[{"type":"tool_result","content":[{"type":"document","source":{"type":"base64","media_type":"application/pdf","data":"PDF"}}]},{"type":"text","text":"clean"}]}]}`, false},
		{"non-text envelope attachment", "gemini", `{"contents":[{"role":"user","parts":[{"text":"clean"}]}],"context":{"inlineData":{"mimeType":"application/pdf","data":"PDF"}}}`, false},
		{"escaped remote file reference", "gemini", `{"contents":[{"role":"model","parts":[{"file\u0044ata":{"mimeType":"application/pdf","file\u0055ri":"https://example.com/Forbidden.pdf"}}]},{"role":"user","parts":[{"text":"clean"}]}]}`, true},
	} {
		for _, action := range []string{"reject", "observe"} {
			t.Run(tc.name+"/"+action, func(t *testing.T) {
				body := []byte(strings.ReplaceAll(tc.body, "PDF", pdf))
				config, err := plugin.ValidateConfig([]byte(`{"scope":"user","hitAction":"` + action + `","keywords":"Forbidden"}`))
				require.NoError(t, err)
				instance := request_plugin_setting.Instance{ID: "r9-document-" + tc.name + action, Plugin: "request-filter", Enabled: true, Global: true, Config: config}
				view, media := scanMedia(body)
				if tc.reference {
					require.Empty(t, media)
				} else {
					require.Len(t, media, 1)
				}
				attachments := newCallMedia(&requestMedia{}, view, media, nil)
				want, err := plugin.CallTransform(t.Context(), jsplugin.TransformContext{
					Stage: StageIngress, Format: tc.format, Config: config,
					Instance: jsplugin.TransformInstance{ID: instance.ID}, Media: attachments,
				}, jsplugin.TransformRequest{Body: view})
				require.NoError(t, err)
				var findings []relaycommon.RequestPluginFinding
				hitAction := ""
				attachment := relaycommon.RequestPluginAttachment{Kind: "document", Mime: "application/pdf", Status: "checked"}
				if tc.reference {
					require.Equal(t, "continue", want.Action, "a remote URI is never downloaded or checked as request text")
					require.Empty(t, want.Findings)
					attachment.Status, attachment.Reason = "unchecked", "reference"
				} else {
					require.Equal(t, []jsplugin.TransformFinding{{Rule: "keywords", Category: "Forbidden", Count: 1}}, want.Findings)
					findings = []relaycommon.RequestPluginFinding{{Rule: "keywords", Category: "Forbidden", Count: 1}}
					hitAction = action
				}
				setInstances(t, `[{"id":"`+instance.ID+`","plugin":"request-filter","enabled":true,"global":true,"config":`+string(config)+`}]`)
				c := newContext(string(body), "default")
				t.Cleanup(func() { common.CleanupBodyStorage(c) })
				steps, record, apiErr := Ingress(c, types.RelayFormat(tc.format))
				require.Len(t, steps, 1)
				assert.Equal(t, want.Action, steps[0].Action)
				assert.Equal(t, hitAction, steps[0].HitAction)
				assert.Equal(t, findings, steps[0].Findings)
				if want.Action == "reject" {
					require.NotNil(t, apiErr)
					assert.Equal(t, types.ErrorCodeRequestRejected, apiErr.GetErrorCode())
				} else {
					require.Nil(t, apiErr)
				}
				require.Len(t, record, 1)
				assert.Equal(t, []relaycommon.RequestPluginAttachment{attachment}, record[0].Attachments)
				assert.Empty(t, record[0].Findings)
				public, err := common.Marshal(record)
				require.NoError(t, err)
				assert.NotContains(t, string(public), "Forbidden")
				assert.NotContains(t, string(public), "hit_action")

				// Egress never re-reads documents, even after a rejected ingress.
				before := extractions.Load()
				egressMedia := newCallMedia(&requestMedia{}, view, media, nil)
				wantEgress, err := plugin.CallTransform(t.Context(), jsplugin.TransformContext{
					Stage: StageEgress, Format: tc.format, Config: config,
					Instance: jsplugin.TransformInstance{ID: instance.ID}, Media: egressMedia,
				}, jsplugin.TransformRequest{Body: view})
				require.NoError(t, err)
				require.Equal(t, jsplugin.TransformResult{Action: "continue"}, wantEgress)
				info := newInfo()
				info.FinalRequestRelayFormat = types.RelayFormat(tc.format)
				egressBody := storedBody(t, c)
				require.Nil(t, Egress(c, info, egressBody))
				require.Len(t, info.RequestPluginSteps, 1)
				assert.Equal(t, wantEgress.Action, info.RequestPluginSteps[0].Action)
				assert.Empty(t, info.RequestPluginSteps[0].HitAction)
				assert.Empty(t, info.RequestPluginSteps[0].Findings)
				assert.Empty(t, info.RequestPluginRecord)
				assert.False(t, egressMedia.listed)
				assert.Equal(t, before, extractions.Load())
			})
		}
	}
}

func TestRequestFilterSharedScanThroughIngressAndEgress(t *testing.T) {
	require.NoError(t, i18n.Init())
	previous := common.GetDiskCacheConfig()
	t.Cleanup(func() { common.SetDiskCacheConfig(previous) })
	source, err := plugins.Source("request-filter")
	require.NoError(t, err)
	plugin, err := jsplugin.DefaultRegistry.Register(source, jsplugin.Options{Key: "request-filter"})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, jsplugin.DefaultRegistry.Unregister(plugin.Meta.Key)) })
	for _, disk := range []bool{false, true} {
		t.Run(fmt.Sprint(disk), func(t *testing.T) {
			common.SetDiskCacheConfig(common.DiskCacheConfig{Enabled: disk, ThresholdMB: 0, MaxSizeMB: 16, Path: t.TempDir()})
			setInstances(t, `[{"id":"r9-shared","plugin":"request-filter","enabled":true,"global":true,"config":{"rules":[{"pattern":"project falcon"}]}}]`)
			c := newContext(`{"model":"gpt","messages":[{"role":"user","content":"clean"},{"role":"user","content":"also clean"}]}`, "default")
			t.Cleanup(func() { common.CleanupBodyStorage(c) })
			storage, err := common.GetBodyStorage(c)
			require.NoError(t, err)
			assert.Equal(t, disk, storage.IsDisk())
			primed, err := common.GetRequestMessageScan(c, nil)
			require.NoError(t, err)
			require.Len(t, primed.Segments, 2)
			steps, record, apiErr := Ingress(c, types.RelayFormatOpenAI)
			require.Nil(t, apiErr)
			require.Len(t, steps, 1)
			assert.Equal(t, "continue", steps[0].Action)
			assert.Empty(t, record)
			plan := planOf(c)
			require.NotNil(t, plan)
			require.NotNil(t, plan.filterScan)
			assert.Same(t, &primed.Segments[0], &plan.filterScan.scan.Segments[0], "real ingress must consume the shared result, not run a separate equal scan")
			info := newInfo()
			require.Nil(t, PassThrough(c, info, storage))
			assert.Same(t, &primed.Segments[0], &plan.filterScan.scan.Segments[0], "unchanged pass-through egress shares the original scan")
			require.NotEmpty(t, info.RequestPluginSteps)
			assert.Equal(t, "continue", stepOf(t, info.RequestPluginSteps, "r9-shared", StageEgress).Action)
			// Another consumer can select a different body between stages.
			// Real egress must return to the common owner, not a private scan.
			_, err = common.GetRequestMessageScan(c, []byte(`{"messages":[{"role":"user","content":"another immutable view"}]}`))
			require.NoError(t, err)
			require.Nil(t, Egress(c, info, plan.filterScan.body))
			shared, err := common.GetRequestMessageScan(c, nil)
			require.NoError(t, err)
			assert.Same(t, &shared.Segments[0], &plan.filterScan.scan.Segments[0], "egress and the capture-style consumer must use the same current scan")
			count := len(plan.filterParts)
			changed := []byte(`{"model":"gpt","messages":[{"role":"user","content":"clean"},{"role":"user","content":"project falcon"}]}`)
			apiErr = Egress(c, info, changed)
			require.NotNil(t, apiErr)
			assert.Equal(t, types.ErrorCodeRequestRejected, apiErr.GetErrorCode())
			assert.NotSame(t, &primed.Segments[0], &plan.filterScan.scan.Segments[0], "upstream-only changes must not reuse the installed client's spans")
			assert.Len(t, plan.filterParts, count+1, "the unchanged first message keeps its verdict")
			changedScan := plan.filterScan.scan
			require.NotNil(t, Egress(c, info, changed))
			assert.Same(t, &changedScan.Segments[0], &plan.filterScan.scan.Segments[0], "the identical changed body is scanned once")
			_, err = common.GetRequestMessageScan(c, nil)
			require.NoError(t, err)
			require.NotNil(t, Egress(c, info, changed))
			sharedChanged, err := common.GetRequestMessageScan(c, changed)
			require.NoError(t, err)
			assert.Same(t, &sharedChanged.Segments[0], &plan.filterScan.scan.Segments[0], "a repeated external upstream body must also consult the shared owner")
			assert.Equal(t, sha256.Sum256([]byte(`{"role":"user","content":"project falcon"}`)), sharedChanged.Segments[1].RawSHA256)
		})
	}
}

func TestRequestFilterSharedScanSurvivesAcceptedIngressPatch(t *testing.T) {
	require.NoError(t, i18n.Init())
	previous := common.GetDiskCacheConfig()
	common.SetDiskCacheConfig(common.DiskCacheConfig{Enabled: true, ThresholdMB: 0, MaxSizeMB: 16, Path: t.TempDir()})
	t.Cleanup(func() { common.SetDiskCacheConfig(previous) })
	source, err := plugins.Source("request-filter")
	require.NoError(t, err)
	plugin, err := jsplugin.DefaultRegistry.Register(source, jsplugin.Options{Key: "request-filter"})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, jsplugin.DefaultRegistry.Unregister(plugin.Meta.Key)) })
	setupPlugins(t, `[
		{"id":"patch","plugin":"rp-stages","enabled":true,"global":true,"config":{"effects":{"ingress":[{"type":"json.patch","ops":[{"op":"replace","path":"/messages/0/content","value":"new clean text"}]}]}}},
		{"id":"filter","plugin":"request-filter","enabled":true,"global":true,"config":{"rules":[{"pattern":"project falcon"}]}}
	]`)
	c := newContext(`{"messages":[{"role":"user","content":"clean"}]}`, "default")
	t.Cleanup(func() { common.CleanupBodyStorage(c) })
	_, _, apiErr := Ingress(c, types.RelayFormatOpenAI)
	require.Nil(t, apiErr)
	plan := planOf(c)
	require.NotNil(t, plan.filterScan)
	patched := plan.filterScan.scan
	storage, err := common.GetBodyStorage(c)
	require.NoError(t, err)
	require.True(t, storage.IsDisk())
	fromStorage, err := common.GetRequestMessageScan(c, nil)
	require.NoError(t, err)
	assert.Same(t, &patched.Segments[0], &fromStorage.Segments[0], "installing the exact scanned patch must transfer that scan to the new snapshot")
	require.Nil(t, PassThrough(c, newInfo(), storage))
	assert.Same(t, &patched.Segments[0], &plan.filterScan.scan.Segments[0], "accepted disk patch is not rescanned at unchanged egress")
}

func TestRequestFilterSharedScanFollowsEarlierPluginPatch(t *testing.T) {
	source, err := plugins.Source("request-filter")
	require.NoError(t, err)
	plugin, err := jsplugin.DefaultRegistry.Register(source, jsplugin.Options{Key: "request-filter"})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, jsplugin.DefaultRegistry.Unregister(plugin.Meta.Key)) })
	setupPlugins(t, `[
		{"id":"patch","plugin":"rp-stages","enabled":true,"global":true,"config":{"effects":{"ingress":[{"type":"json.patch","ops":[{"op":"replace","path":"/messages/0/content","value":"project falcon"}]}]}}},
		{"id":"filter","plugin":"request-filter","enabled":true,"global":true,"config":{"rules":[{"pattern":"project falcon"}]}}
	]`)
	c := newContext(`{"messages":[{"role":"user","content":"clean"}]}`, "default")
	t.Cleanup(func() { common.CleanupBodyStorage(c) })
	_, err = common.GetBodyStorage(c)
	require.NoError(t, err)
	primed, err := common.GetRequestMessageScan(c, nil)
	require.NoError(t, err)
	steps, _, apiErr := Ingress(c, types.RelayFormatOpenAI)
	require.NotNil(t, apiErr)
	assert.Equal(t, types.ErrorCodeRequestRejected, apiErr.GetErrorCode())
	assert.Equal(t, "reject", stepOf(t, steps, "filter", StageIngress).Action)
	plan := planOf(c)
	require.NotNil(t, plan.filterScan)
	assert.NotSame(t, &primed.Segments[0], &plan.filterScan.scan.Segments[0], "a scan prepared before the patch cannot be attached to the patched outcome body")
	assert.Equal(t, sha256.Sum256([]byte(`{"role":"user","content":"project falcon"}`)), plan.filterScan.scan.Segments[0].RawSHA256)
}

func TestRequestFilterCacheMutationAndPrivateObserve(t *testing.T) {
	source, err := plugins.Source("request-filter")
	require.NoError(t, err)
	plugin, err := jsplugin.DefaultRegistry.Register(source, jsplugin.Options{Key: "request-filter"})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, jsplugin.DefaultRegistry.Unregister(plugin.Meta.Key)) })
	config, err := plugin.ValidateConfig([]byte(`{"hitAction":"observe","rules":[{"id":"private-falcon","pattern":"project falcon"}]}`))
	require.NoError(t, err)
	instance := request_plugin_setting.Instance{ID: "r9-observe-cache", Plugin: "request-filter", Enabled: true, Global: true, Config: config}
	plan := newPlanOf([]request_plugin_setting.Instance{instance})
	require.NotNil(t, plan)
	clean := []byte(`{"messages":[{"role":"user","content":"clean"},{"role":"user","content":"also clean"}]}`)
	first := plan.Run(t.Context(), Call{Stage: StageIngress, Format: "openai", Body: clean})
	require.Nil(t, first.Failed)
	require.Nil(t, first.Rejected)
	require.Len(t, first.Steps, 1)
	assert.Empty(t, first.Steps[0].HitAction)
	assert.Empty(t, first.Record)
	partCount := len(plan.filterParts)
	changed := []byte(`{"messages":[{"role":"user","content":"clean"},{"role":"user","content":"project falcon"}]}`)
	second := plan.Run(t.Context(), Call{Stage: StageEgress, Format: "openai", Body: changed})
	require.Nil(t, second.Failed)
	require.Nil(t, second.Rejected)
	require.Len(t, second.Steps, 1)
	assert.Equal(t, "continue", second.Steps[0].Action)
	assert.Equal(t, "observe", second.Steps[0].HitAction)
	assert.Equal(t, []relaycommon.RequestPluginFinding{{Rule: "private-falcon", Count: 1}}, second.Steps[0].Findings)
	assert.Empty(t, second.Record)
	assert.Len(t, plan.filterParts, partCount+1, "only the changed message adds a verdict")
	public, err := common.Marshal(second.Record)
	require.NoError(t, err)
	for _, secret := range []string{"observe", "hit_action", "private-falcon", "project falcon"} {
		assert.NotContains(t, string(public), secret)
	}
	rejectedConfig, err := plugin.ValidateConfig([]byte(`{"rules":[{"id":"private-falcon","pattern":"project falcon"}]}`))
	require.NoError(t, err)
	instance.Config = rejectedConfig
	blocked := newPlanOf([]request_plugin_setting.Instance{instance}).Run(t.Context(), Call{Stage: StageIngress, Format: "openai", Body: changed})
	require.NotNil(t, blocked.Rejected)
	assert.Equal(t, "request_filtered", blocked.Rejected.Code)
	assert.Equal(t, "reject", blocked.Steps[0].HitAction)
	public, err = common.Marshal(blocked.Record)
	require.NoError(t, err)
	assert.NotContains(t, string(public), "private-falcon")
	assert.NotContains(t, string(public), "project falcon")
	assert.NotContains(t, string(public), "hit_action")
	instance.Config, err = plugin.ValidateConfig([]byte(`{"rules":[{"pattern":"other phrase"}]}`))
	require.NoError(t, err)
	fresh := newPlanOf([]request_plugin_setting.Instance{instance}).Run(t.Context(), Call{Stage: StageIngress, Format: "openai", Body: changed})
	assert.Nil(t, fresh.Rejected, "config revision cannot reuse an old rejection")
	instance.Config, err = plugin.ValidateConfig([]byte(`{"hitAction":"observe","replies":true,"rules":[{"pattern":"project falcon"}]}`))
	require.NoError(t, err)
	reply := "project falcon"
	dry := DryRun(t.Context(), DryRunInput{Format: "openai", Model: "gpt", Group: "default", Body: []byte(`{"prompt":"clean"}`), Reply: &reply, Instance: &instance})
	require.Nil(t, dry.Failed)
	var replyStep Step
	for _, step := range dry.Steps {
		if step.Instance == instance.ID && step.Stage == StageReply {
			replyStep = step
		}
	}
	require.Equal(t, StageReply, replyStep.Stage)
	assert.Equal(t, "stop", replyStep.Action, "observe changes request hits, not reply stop behavior")
	assert.Equal(t, "reject", replyStep.HitAction)
}

func TestRequestFilterUnsupportedProgramsKeepJavaScript(t *testing.T) {
	source, err := plugins.Source("request-filter")
	require.NoError(t, err)
	plugin, err := jsplugin.CompilePlugin(source, jsplugin.Options{Key: "request-filter"})
	require.NoError(t, err)
	proven := fmt.Sprintf("%x", plugin.Engine.SourceSHA256()) == "173337629ca3b160d13e9c3647a3746bb30b53e5693d75af0a0b18c831dd4fd6"
	for _, configText := range []string{`{"scope":"all","rules":[{"pattern":"secret"}]}`, `{"rules":[{"type":"regex","pattern":"(?<=project )falcon"}]}`} {
		config, err := plugin.ValidateConfig([]byte(configText))
		require.NoError(t, err)
		_, supported := (&Plan{}).filterInstance(t.Context(), Call{Stage: StageIngress, Format: "openai"}, &request_plugin_setting.Instance{ID: "r9-fallback", Plugin: "request-filter", Config: config}, plugin, []byte(`{"messages":[{"role":"user","content":"project falcon"}]}`))
		assert.False(t, supported)
	}
	// A site-model review config selects the shipped JavaScript review chain:
	// the host fast path must decline before it can answer with an ordinary
	// keyword verdict. Verify both stages against the shipped hook.
	reviewBody := []byte(`{"messages":[{"role":"user","content":"project falcon"}]}`)
	for _, tc := range []struct {
		name, config string
		supported    bool
	}{
		{"enabled declines", `{"reviewEnabled":true,"rules":[{"id":"falcon","pattern":"project falcon"}]}`, false},
		{"enabled without rules declines", `{"reviewEnabled":true}`, false},
		{"enabled observe declines", `{"reviewEnabled":true,"hitAction":"observe","rules":[{"id":"falcon","pattern":"project falcon"}]}`, false},
		{"enabled regex still declines", `{"reviewEnabled":true,"rules":[{"pattern":"project\\s+falcon","type":"regex"}]}`, false},
		{"string true stays local", `{"reviewEnabled":"true","rules":[{"id":"falcon","pattern":"project falcon"}]}`, true},
		{"null stays local", `{"reviewEnabled":null,"rules":[{"id":"falcon","pattern":"project falcon"}]}`, true},
		{"false stays local", `{"reviewEnabled":false,"rules":[{"id":"falcon","pattern":"project falcon"}]}`, true},
		{"absent stays local", `{"rules":[{"id":"falcon","pattern":"project falcon"}]}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			instance := request_plugin_setting.Instance{ID: "r9-review-" + tc.name, Plugin: "request-filter", Config: []byte(tc.config)}
			call := Call{Stage: StageIngress, Format: "openai", Body: reviewBody}
			for _, stage := range []string{StageIngress, StageEgress} {
				call.Stage = stage
				got, supported := (&Plan{}).filterInstance(t.Context(), call, &instance, plugin, call.Body)
				require.Equal(t, tc.supported && proven, supported, stage)
				if !supported {
					continue
				}
				want, err := plugin.CallTransform(t.Context(), jsplugin.TransformContext{Stage: stage, Format: call.Format, Config: instance.Config, Instance: jsplugin.TransformInstance{ID: instance.ID}}, jsplugin.TransformRequest{Body: call.Body})
				require.NoError(t, err)
				assert.Equal(t, want, got, stage)
			}
			if tc.supported && proven {
				return
			}
			// The declined stage runs the real hook. Its verdict is the oracle,
			// so the merge of main's review JS cannot invalidate this row: only
			// the Go path's absence is asserted here.
			call.Stage = StageIngress
			next, class, err := (&Plan{}).runInstance(t.Context(), call, &instance, plugin, call.Body, nil)
			require.NoError(t, err)
			assert.Empty(t, class)
			want, err := plugin.CallTransform(t.Context(), jsplugin.TransformContext{Stage: StageIngress, Format: call.Format, Config: instance.Config, Instance: jsplugin.TransformInstance{ID: instance.ID}}, jsplugin.TransformRequest{Body: call.Body})
			require.NoError(t, err)
			if want.Action == "reject" {
				require.NotNil(t, next.reject)
				assert.Equal(t, want, *next.reject)
				assert.Equal(t, "reject", next.hitAction)
			} else {
				assert.Nil(t, next.reject)
			}
		})
	}
	for _, tc := range []struct {
		name, body, pattern string
	}{
		{"fractional args", `{"systemInstruction":{"parts":[{"functionCall":{"name":"lookup","args":{"value":1.5}}}]},"contents":[]}`, `1.5`},
		{"numeric args keys", `{"systemInstruction":{"parts":[{"functionCall":{"name":"lookup","args":{"2":"beta","1":"alpha"}}}]},"contents":[]}`, `"1":"alpha","2":"beta"`},
		{"duplicate response keys", `{"systemInstruction":{"parts":[{"functionResponse":{"name":"lookup","response":{"value":"clean","value":"project falcon"}}}]},"contents":[]}`, `project falcon`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			configText, err := common.Marshal(map[string]any{"rules": []map[string]any{{"pattern": tc.pattern, "caseSensitive": true}}})
			require.NoError(t, err)
			config, err := plugin.ValidateConfig(configText)
			require.NoError(t, err)
			instance := request_plugin_setting.Instance{ID: "r9-json-fallback-" + tc.name, Plugin: "request-filter", Config: config}
			call := Call{Stage: StageIngress, Format: "gemini", Body: []byte(tc.body)}
			plan := &Plan{}
			_, supported := plan.filterInstance(t.Context(), call, &instance, plugin, call.Body)
			require.False(t, supported, "JSON outside the exact Go subset must use the existing JS codec")
			want, err := plugin.CallTransform(t.Context(), jsplugin.TransformContext{Stage: StageIngress, Format: call.Format, Config: config, Instance: jsplugin.TransformInstance{ID: instance.ID}}, jsplugin.TransformRequest{Body: call.Body})
			require.NoError(t, err)
			require.Equal(t, "reject", want.Action)
			next, class, err := plan.runInstance(t.Context(), call, &instance, plugin, call.Body, nil)
			require.NoError(t, err)
			assert.Empty(t, class)
			require.NotNil(t, next.reject)
			assert.Equal(t, want, *next.reject)
			assert.Equal(t, "reject", next.hitAction)
		})
	}
	override := strings.Replace(source, `return check(ctx, req, true);`, `return {action: "reject", code: "custom_override"};`, 1)
	custom, err := jsplugin.CompilePlugin(override, jsplugin.Options{Key: "request-filter"})
	require.NoError(t, err)
	config, err := custom.ValidateConfig([]byte(`{"rules":[{"pattern":"secret"}]}`))
	require.NoError(t, err)
	_, supported := (&Plan{}).filterInstance(t.Context(), Call{Stage: StageIngress, Format: "openai"}, &request_plugin_setting.Instance{Plugin: "request-filter", Config: config}, custom, []byte(`{"prompt":"clean"}`))
	assert.False(t, supported, "same key/version with different source must execute the uploaded hook")
}

func TestRequestFilterRoleScopeGolden(t *testing.T) {
	source, err := plugins.Source("request-filter")
	require.NoError(t, err)
	plugin, err := jsplugin.CompilePlugin(source, jsplugin.Options{Key: "request-filter"})
	require.NoError(t, err)
	config, err := plugin.ValidateConfig([]byte(`{"rules":[{"pattern":"project falcon"}]}`))
	require.NoError(t, err)
	instance := request_plugin_setting.Instance{ID: "r9-role-golden", Plugin: "request-filter", Config: config}
	for _, protocol := range []struct{ format, container, content string }{
		{"openai", "messages", `"content":"project falcon"`},
		{"openai_responses", "input", `"content":"project falcon"`},
		{"gemini", "contents", `"parts":[{"text":"project falcon"}]`},
	} {
		for _, role := range []string{"", `"user"`, `"system"`, `"developer"`, `"assistant"`, `"tool"`, `"model"`, "null", "17"} {
			t.Run(protocol.container+"/"+role, func(t *testing.T) {
				roleField := ""
				if role != "" {
					roleField = `"role":` + role + ","
				}
				body := []byte(`{"` + protocol.container + `":[{` + roleField + protocol.content + `}]}`)
				call := Call{Stage: StageIngress, Format: protocol.format, Body: body}
				got, supported := (&Plan{}).filterInstance(t.Context(), call, &instance, plugin, body)
				require.True(t, supported)
				want, err := plugin.CallTransform(t.Context(), jsplugin.TransformContext{Stage: StageIngress, Format: protocol.format, Config: config, Instance: jsplugin.TransformInstance{ID: instance.ID}}, jsplugin.TransformRequest{Body: body})
				require.NoError(t, err)
				assert.Equal(t, want, got)
			})
		}
	}
	for _, tc := range []struct {
		name, item string
		reject     bool
	}{
		{"null type", `{"type":null,"content":"project falcon"}`, false},
		{"empty type", `{"type":"","content":"project falcon"}`, false},
		{"numeric type", `{"type":17,"content":"project falcon"}`, false},
		{"boolean type", `{"type":true,"content":"project falcon"}`, false},
		{"array type", `{"type":["message"],"content":"project falcon"}`, false},
		{"object type", `{"type":{},"content":"project falcon"}`, false},
		{"empty type explicit role takes precedence", `{"role":"user","type":"","text":"project falcon"}`, false},
		{"explicit null role takes precedence", `{"role":null,"type":null,"content":"project falcon"}`, true},
		{"explicit user role takes precedence", `{"role":"user","type":null,"content":"project falcon"}`, true},
	} {
		t.Run("responses/"+tc.name, func(t *testing.T) {
			body := []byte(`{"input":[` + tc.item + `]}`)
			call := Call{Stage: StageIngress, Format: "openai_responses", Body: body}
			got, supported := (&Plan{}).filterInstance(t.Context(), call, &instance, plugin, body)
			require.True(t, supported)
			want, err := plugin.CallTransform(t.Context(), jsplugin.TransformContext{Stage: StageIngress, Format: call.Format, Config: config, Instance: jsplugin.TransformInstance{ID: instance.ID}}, jsplugin.TransformRequest{Body: body})
			require.NoError(t, err)
			assert.Equal(t, tc.reject, want.Action == "reject")
			assert.Equal(t, want, got)
		})
	}
}

func TestMediaReencodeLosslessWebP(t *testing.T) {
	source := image.NewNRGBA(image.Rect(0, 0, 192, 128))
	for y := range 128 {
		for x := range 192 {
			source.SetNRGBA(x, y, color.NRGBA{R: uint8(x), G: uint8(y * 2), B: uint8((x + y) % 7 * 30), A: 255})
		}
	}
	var buffer bytes.Buffer
	require.NoError(t, (&png.Encoder{CompressionLevel: png.NoCompression}).Encode(&buffer, source))
	original := buffer.Len()
	body := `{"model":"gpt-up","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"data:image/png;base64,` + base64.StdEncoding.EncodeToString(buffer.Bytes()) + `"}}]}]}`
	setupPlugins(t, `[{"id":"rp","name":"Rp","plugin":"rp-stages","enabled":true,"global":true,"config":{"effects":{"outbound":[
		{"type":"media.reencode","media":0,"format":"webp"}]}}}]`)

	outcome := NewPlan().Run(context.Background(), Call{Stage: StageOutbound, Body: []byte(body)})
	require.Nil(t, outcome.Failed)
	url := gjson.GetBytes(outcome.Body, "messages.0.content.0.image_url.url").Str
	require.True(t, strings.HasPrefix(url, "data:image/webp;base64,"))
	encoded, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(url, "data:image/webp;base64,"))
	require.NoError(t, err)
	assert.Less(t, len(encoded), original)
	decoded, err := webp.Decode(bytes.NewReader(encoded))
	require.NoError(t, err)
	require.Equal(t, source.Bounds(), decoded.Bounds())
	for y := range 128 {
		for x := range 192 {
			require.Equal(t, source.NRGBAAt(x, y), color.NRGBAModel.Convert(decoded.At(x, y)), "pixel %d,%d", x, y)
		}
	}
	require.Len(t, outcome.Record, 1)
	assert.Equal(t, []relaycommon.RequestPluginMediaChange{{Index: 0,
		From: relaycommon.RequestPluginMediaForm{Mime: "image/png", Bytes: original},
		To:   relaycommon.RequestPluginMediaForm{Mime: "image/webp", Bytes: len(encoded)}, Lossless: true}}, outcome.Record[0].Media)
}

// netPlugin posts to its instance's service from ingress and report. The
// service is its url config value; target, a plain string, sends ingress
// elsewhere. report posts {ctx, record}, or a summary of a large record.
const netPlugin = `export const meta = {apiVersion: 1, key: "rp-net", name: "Net", version: "1.0.0", author: {name: "Test"},
  configSchema: {type: "object", properties: {
    url: {type: "string", title: "URL", format: "url"},
    target: {type: "string", title: "Target"},
    fail: {type: "boolean", title: "Fail"},
    summary: {type: "boolean", title: "Summary"},
  }}};
export function ingress(ctx, req) {
  const response = utils.fetch({url: ctx.config.target || ctx.config.url, method: "POST", body: JSON.stringify(req.body)});
  return {action: "continue", findings: [{rule: "status", count: response.status}]};
}
export function report(ctx, record) {
  if (ctx.config.fail) throw new Error("report failed for " + record.requestId);
  const response = record.response;
  const sent = ctx.config.summary
    ? {instance: ctx.instance.id, events: (response.events || []).length, hasBody: "body" in response, bytes: response.bytes, truncated: response.truncated}
    : {instance: ctx.instance.id, ctx, record};
  utils.fetch({url: ctx.config.url, method: "POST", headers: {"Content-Type": "application/json"}, body: JSON.stringify(sent)});
}`

// serviceRequest is one request the instance's service received.
type serviceRequest struct {
	Method string
	Path   string
	Body   string
}

// newService starts the instance's service: /redirect answers 302, every
// other path 200. Each request it receives goes to the returned channel.
func newService(t *testing.T) (*httptest.Server, chan serviceRequest) {
	t.Helper()
	received := make(chan serviceRequest, 16)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		received <- serviceRequest{Method: r.Method, Path: r.URL.Path, Body: string(body)}
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "/elsewhere", http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(server.Close)
	return server, received
}

func registerNetPlugin(t *testing.T) {
	t.Helper()
	plugin, err := jsplugin.DefaultRegistry.Register(netPlugin, jsplugin.Options{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = jsplugin.DefaultRegistry.Unregister(plugin.Meta.Key) })
}

func receive(t *testing.T, received chan serviceRequest) serviceRequest {
	t.Helper()
	select {
	case request := <-received:
		return request
	case <-time.After(10 * time.Second):
		t.Fatal("the service received nothing")
		return serviceRequest{}
	}
}

// Ingress may POST to the hosts of the instance's url config values and the
// plugin's allowedHosts only, and gets a redirect as it is.
func TestStageFetchTargets(t *testing.T) {
	server, received := newService(t)
	tests := map[string]struct {
		target string
		status int
		failed string
	}{
		"the url config value":      {status: http.StatusOK},
		"the same host, redirected": {target: server.URL + "/redirect", status: http.StatusFound},
		"another host":              {target: "https://not-allowed.example/x", failed: `plugin request host "not-allowed.example" is not allowed`},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			setupPlugins(t, `[]`)
			registerNetPlugin(t)
			config, err := common.Marshal(map[string]any{"url": server.URL + "/check", "target": tc.target})
			require.NoError(t, err)
			setInstances(t, `[{"id":"net","name":"Net","plugin":"rp-net","enabled":true,"global":true,"config":`+string(config)+`}]`)

			outcome := NewPlan().Run(context.Background(), Call{Stage: StageIngress, Body: []byte(`{"model":"gpt","input":"hello"}`)})
			if tc.failed != "" {
				require.NotNil(t, outcome.Failed)
				assert.Contains(t, outcome.Failed.Detail, tc.failed)
				assert.Empty(t, received)
				return
			}
			require.Nil(t, outcome.Failed)
			assert.Equal(t, []relaycommon.RequestPluginFinding{{Rule: "status", Count: tc.status}}, outcome.Steps[0].Findings)
			request := receive(t, received)
			assert.Equal(t, http.MethodPost, request.Method)
			assert.JSONEq(t, `{"model":"gpt","input":"hello"}`, request.Body)
			assert.Empty(t, received, "the redirect was not followed")
		})
	}
}

// reportContext is a finished request's context as the relay leaves it, and
// the recorder of what the client received.
func reportContext(t *testing.T, body string, started time.Time) (*gin.Context, *httptest.ResponseRecorder) {
	t.Helper()
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("group", "default")
	c.Set(common.RequestIdKey, "req-1")
	c.Set("id", 5)
	c.Set("username", "alice")
	c.Set("token_id", 9)
	c.Set("token_name", "ci")
	common.SetContextKey(c, constant.ContextKeyOriginalModel, "gpt")
	common.SetContextKey(c, constant.ContextKeyRequestStartTime, started)
	return c, recorder
}

// A finished request reaches the report hooks of the channel's instances in
// plan order, after the response: a failing hook leaves the next one and the
// response alone.
func TestReportSuccess(t *testing.T) {
	server, received := newService(t)
	setupPlugins(t, `[]`)
	registerNetPlugin(t)
	setInstances(t, `[
		{"id":"patch","name":"Patch","plugin":"rp-stages","enabled":true,"global":true,"config":{"effects":{"ingress":[{"type":"json.patch","ops":[{"op":"add","path":"/patched","value":true}]}]}}},
		{"id":"bad","name":"Bad","plugin":"rp-net","enabled":true,"config":{"url":"`+server.URL+`/bad","fail":true}},
		{"id":"sink","name":"Sink","plugin":"rp-net","enabled":true,"config":{"url":"`+server.URL+`/report"}},
		{"id":"other","name":"Other channel","plugin":"rp-net","enabled":true,"config":{"url":"`+server.URL+`/other"}}
	]`)
	consumeLogs := common.LogConsumeEnabled
	common.LogConsumeEnabled = false
	t.Cleanup(func() { common.LogConsumeEnabled = consumeLogs })

	started := time.Now().Add(-time.Second)
	c, recorder := reportContext(t, `{"model":"gpt","messages":[{"role":"user","content":[{"type":"text","text":"hi"},{"type":"image_url","image_url":{"url":"data:image/png;base64,iVBORw0KGgo="}}]}]}`, started)
	steps, record, apiErr := Ingress(c, types.RelayFormatOpenAI)
	require.Nil(t, apiErr)
	info := newInfo("bad", "sink")
	info.SetRequestPluginIngress(steps, record)
	info.StartTime, info.FirstResponseTime = started, started.Add(120*time.Millisecond)

	other := model.NewLogOther()
	other.SetPublic("cache_tokens", 3)
	other.SetPublic("model_ratio", 1.5)
	model.RecordConsumeLog(c, 5, model.RecordConsumeLogParams{PromptTokens: 10, CompletionTokens: 4, Quota: 1500, Other: other})
	// The channel attempt brings the report instances: it starts the capture.
	common.SetContextKey(c, constant.ContextKeyChannelSetting, dto.ChannelSettings{RequestPlugins: []string{"bad", "sink"}})
	Reply(c, types.RelayFormatOpenAI, info)()
	c.JSON(http.StatusOK, gin.H{"id": "chatcmpl-1", "object": "chat.completion"})
	Report(c, types.RelayFormatOpenAI, info, nil, nil)

	request := receive(t, received)
	assert.Equal(t, "/report", request.Path)
	assert.JSONEq(t, `{"id":"chatcmpl-1","object":"chat.completion"}`, recorder.Body.String())
	sent := gjson.Parse(request.Body)
	assert.JSONEq(t, `{"stage":"report","format":"openai","path":"/v1/chat/completions","model":"gpt","upstreamModel":"gpt-up","group":"default",
		"channel":{"id":7,"type":1},"attempt":0,"user":{"id":5,"username":"alice"},"token":{"id":9,"name":"ci"},
		"instance":{"id":"sink","name":"Sink"},"config":{"url":"`+server.URL+`/report"}}`, sent.Get("ctx").Raw)
	assert.JSONEq(t, `{
		"requestId":"req-1","user":{"id":5,"username":"alice"},"token":{"id":9,"name":"ci"},
		"startedAt":`+strconv.FormatInt(started.UnixMilli(), 10)+`,"durationMs":`+sent.Get("record.durationMs").Raw+`,"firstResponseMs":120,
		"request":{"body":{"model":"gpt","patched":true,"messages":[{"role":"user","content":[{"type":"text","text":"hi"},{"type":"image_url","image_url":{"url":"[media:0]"}}]}]},
			"media":[{"index":0,"path":"/messages/0/content/1/image_url/url","mimeType":"image/png","bytes":8}]},
		"response":{"status":200,"contentType":"application/json; charset=utf-8","stream":false,"body":{"id":"chatcmpl-1","object":"chat.completion"},
			"bytes":`+strconv.Itoa(recorder.Body.Len())+`,"truncated":false},
		"usage":{"promptTokens":10,"completionTokens":4,"cacheTokens":3},
		"cost":{"quota":1500,"usd":0.003},
		"requestPlugins":[{"plugin":"rp-stages","name":{"en":"Stages"},"stage":"ingress","changes":[{"op":"add","path":"patched","value":true}],"findings":[{"category":"test","count":2}]}]
	}`, sent.Get("record").Raw)
	assert.GreaterOrEqual(t, sent.Get("record.durationMs").Int(), int64(1000))
	assert.Empty(t, received)
}

// The record carries the error the client received, SSE events, and what a
// capture past 1 MiB keeps.
func TestReportResponses(t *testing.T) {
	event := func(size int) string { return "data: \"" + strings.Repeat("x", size) + "\"\n\n" }
	tests := map[string]struct {
		summary bool
		write   func(c *gin.Context)
		apiErr  *types.NewAPIError
		want    string
	}{
		"upstream error": {
			write: func(c *gin.Context) {
				c.JSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"message": "upstream overloaded", "type": "server_error", "code": "overloaded"}})
			},
			apiErr: types.WithOpenAIError(types.OpenAIError{Message: "upstream overloaded", Type: "server_error", Code: "overloaded"}, http.StatusServiceUnavailable),
			want: `{"status":503,"contentType":"application/json; charset=utf-8","stream":false,"body":{"error":{"message":"upstream overloaded","type":"server_error","code":"overloaded"}},"bytes":BYTES,"truncated":false,
				"error":{"status":503,"code":"upstream_unavailable","type":"upstream_error","message":"The upstream provider is temporarily unavailable. (request id: req-1)"},"cost":{"quota":0,"usd":0}}`,
		},
		"stream events": {
			write: func(c *gin.Context) {
				c.Writer.Header().Set("Content-Type", "text/event-stream")
				_, _ = c.Writer.WriteString("data: {\"a\":1}\n\n: PING\n\nevent: message\ndata: not json\n\ndata: [DONE]\n\n")
			},
			want: `{"status":200,"contentType":"text/event-stream","stream":true,"events":[{"data":{"a":1}},{"event":"message","data":"not json"}],"bytes":BYTES,"truncated":false,
				"cost":{"quota":0,"usd":0}}`,
		},
		"truncated stream keeps whole events": {
			summary: true,
			write: func(c *gin.Context) {
				c.Writer.Header().Set("Content-Type", "text/event-stream")
				for range 3 {
					_, _ = c.Writer.WriteString(event(400_000))
				}
			},
			want: `{"events":2,"hasBody":false,"bytes":1200030,"truncated":true}`,
		},
		"truncated body is left out": {
			summary: true,
			write: func(c *gin.Context) {
				c.JSON(http.StatusOK, gin.H{"text": strings.Repeat("y", 1_100_000)})
			},
			want: `{"events":0,"hasBody":false,"bytes":1100011,"truncated":true}`,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			server, received := newService(t)
			setupPlugins(t, `[]`)
			registerNetPlugin(t)
			config, err := common.Marshal(map[string]any{"url": server.URL + "/report", "target": server.URL + "/ingress", "summary": tc.summary})
			require.NoError(t, err)
			setInstances(t, `[{"id":"sink","name":"Sink","plugin":"rp-net","enabled":true,"global":true,"config":`+string(config)+`}]`)
			started := time.Now()
			c, recorder := reportContext(t, `{"model":"gpt","input":"hello"}`, started)
			c.Request.Header.Set("Accept-Language", "en")
			_, _, apiErr := Ingress(c, types.RelayFormatOpenAI)
			require.Nil(t, apiErr)
			info := newInfo()
			info.StartTime, info.FirstResponseTime = started, started.Add(-time.Second)
			tc.write(c)
			Report(c, types.RelayFormatOpenAI, info, nil, tc.apiErr)

			assert.Equal(t, "/ingress", receive(t, received).Path)
			sent := gjson.Parse(receive(t, received).Body)
			if tc.summary {
				assert.JSONEq(t, `{"instance":"sink",`+strings.TrimPrefix(tc.want, "{"), sent.Raw)
				return
			}
			record := sent.Get("record")
			assert.False(t, record.Get("usage").Exists(), "nothing was billed")
			assert.False(t, record.Get("firstResponseMs").Exists(), "nothing was sent")
			got := map[string]json.RawMessage{}
			record.Get("response").ForEach(func(key, value gjson.Result) bool {
				got[key.Str] = json.RawMessage(value.Raw)
				return true
			})
			for _, member := range []string{"error", "cost"} {
				if value := record.Get(member); value.Exists() {
					got[member] = json.RawMessage(value.Raw)
				}
			}
			encoded, err := common.Marshal(got)
			require.NoError(t, err)
			assert.JSONEq(t, strings.ReplaceAll(tc.want, "BYTES", strconv.Itoa(recorder.Body.Len())), string(encoded))
		})
	}
}

// A full queue drops a finished request instead of blocking the request.
func TestReportQueueDropsWhenFull(t *testing.T) {
	queue := newReportQueue(1, 100, 0)
	require.True(t, queue.admit(60))
	queue.push(&reportJob{size: 60})
	assert.False(t, queue.admit(1), "every record slot is taken")
	// A job admitted while another took the last slot is dropped too.
	queue.bytes.Add(5)
	queue.push(&reportJob{size: 5})
	assert.Len(t, queue.jobs, 1)
	assert.Equal(t, int64(60), queue.bytes.Load())

	bounded := newReportQueue(4, 100, 0)
	require.True(t, bounded.admit(60))
	assert.False(t, bounded.admit(41), "the bytes are taken")
	assert.True(t, bounded.admit(40))
}

// replyPlugin checks replies as its instance config says: throw, pass at
// once or on a word, stop on a word, mask words, hold text back in streams,
// or tell who and where it ran. Called with "later" after passing at once, it
// throws.
const replyPlugin = `export const meta = {apiVersion: 1, key: "rp-reply", name: "Reply", version: "1.0.0", author: {name: "Test"}};
export function reply(ctx, res) {
  const c = ctx.config;
  if (c.throw) throw new Error("secret reply detail");
  if (c.pass) {
    if (res.outputs.some((output) => output.text.includes("later"))) throw new Error("called after a pass");
    return {action: "pass"};
  }
  const result = {action: "continue", mask: [], hold: res.stream ? (c.hold || 0) : 0};
  for (const output of res.outputs) {
    if (c.passOn && output.text.includes(c.passOn)) return {action: "pass"};
    if (c.stop && output.text.includes(c.stop)) {
      const stop = {action: "stop", code: "reply.blocked"};
      if (c.message) stop.message = c.message;
      return stop;
    }
    for (const word of c.words || []) {
      for (let i = output.text.indexOf(word); i >= 0; i = output.text.indexOf(word, i + 1)) {
        result.mask.push({index: output.index, start: i, end: i + word.length, category: "word"});
      }
    }
  }
  if (c.who) result.notice = {en: [ctx.user.id, ctx.user.username, ctx.token ? ctx.token.name : "none", ctx.stage, ctx.format].join("/")};
  return result;
}`

// optionalReplyPlugin is replyPlugin declaring meta.optional.
var optionalReplyPlugin = strings.Replace(replyPlugin, `key: "rp-reply", name: "Reply",`, `key: "rp-reply-optional", name: "Optional reply", optional: true,`, 1)

func setupReplyPlugins(t *testing.T, instances string) {
	t.Helper()
	for _, source := range []string{replyPlugin, optionalReplyPlugin} {
		plugin, err := jsplugin.DefaultRegistry.Register(source, jsplugin.Options{})
		require.NoError(t, err)
		t.Cleanup(func() { _ = jsplugin.DefaultRegistry.Unregister(plugin.Meta.Key) })
	}
	setupPlugins(t, instances)
}

// replyContext is a relay request on path from user alice with token ci,
// past its ingress stage.
func replyContext(t *testing.T, path string, format types.RelayFormat) (*gin.Context, *httptest.ResponseRecorder) {
	t.Helper()
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("group", "default")
	c.Set("id", 5)
	c.Set("username", "alice")
	c.Set("token_id", 9)
	c.Set("token_name", "ci")
	c.Set(common.RequestIdKey, "req-1")
	_, _, apiErr := Ingress(c, format)
	require.Nil(t, apiErr)
	return c, recorder
}

func replyInfo(format types.RelayFormat, mode int) *relaycommon.RelayInfo {
	info := newInfo()
	info.RelayFormat, info.RelayMode = format, mode
	return info
}

// writeAnswer writes a non-stream JSON answer the way the handlers do: its
// length, the status, then the body in parts.
func writeAnswer(c *gin.Context, body string) {
	c.Writer.Header().Set("Content-Type", "application/json")
	c.Writer.Header().Set("Content-Length", strconv.Itoa(len(body)))
	c.Writer.WriteHeader(http.StatusOK)
	_, _ = c.Writer.Write([]byte(body[:10]))
	_, _ = c.Writer.Write([]byte(body[10:]))
}

func chatAnswer(content string) string {
	encoded, _ := common.Marshal(gin.H{"id": "chatcmpl-1", "object": "chat.completion",
		"choices": []gin.H{{"index": 0, "message": gin.H{"role": "assistant", "content": content}, "finish_reason": "stop"}}})
	return string(encoded)
}

func chatChunk(content string, finish string) string {
	choice := gin.H{"index": 0, "delta": gin.H{"content": content}}
	if finish != "" {
		choice = gin.H{"index": 0, "delta": gin.H{}, "finish_reason": finish}
	}
	encoded, _ := common.Marshal(gin.H{"id": "chatcmpl-1", "object": "chat.completion.chunk", "created": 1, "model": "gpt", "choices": []gin.H{choice}})
	return "data: " + string(encoded) + "\n\n"
}

// sseData returns the data of each event of a stream.
func sseData(body string) []string {
	var data []string
	for line := range strings.SplitSeq(body, "\n") {
		if value, ok := strings.CutPrefix(line, "data: "); ok {
			data = append(data, value)
		}
	}
	return data
}

// chatText joins the delta text of a Chat Completions stream.
func chatText(body string) string {
	var text strings.Builder
	for _, data := range sseData(body) {
		text.WriteString(gjson.Get(data, "choices.0.delta.content").Str)
	}
	return text.String()
}

func TestReplyLeavesThePathAloneWithoutReplyInstances(t *testing.T) {
	setupReplyPlugins(t, `[
		{"id":"stages","name":"Stages","plugin":"rp-stages","enabled":true,"global":true},
		{"id":"other","name":"Other","plugin":"rp-reply","enabled":true,"global":true,"models":["other-model"],"config":{"words":["a"]}},
		{"id":"off","name":"Off","plugin":"rp-reply","enabled":false,"global":true,"config":{"words":["a"]}}
	]`)
	for _, test := range []struct {
		name   string
		path   string
		format types.RelayFormat
		mode   int
	}{
		{"models do not match", "/v1/chat/completions", types.RelayFormatOpenAI, relayconstant.RelayModeChatCompletions},
		{"endpoint not covered", "/v1/embeddings", types.RelayFormatOpenAI, relayconstant.RelayModeEmbeddings},
		{"gemini count tokens", "/v1beta/models/gpt:countTokens", types.RelayFormatGemini, relayconstant.RelayModeGemini},
	} {
		t.Run(test.name, func(t *testing.T) {
			c, recorder := replyContext(t, test.path, test.format)
			writer, request := c.Writer, c.Request
			finish := Reply(c, test.format, replyInfo(test.format, test.mode))
			// No wrapper and no new request context: the response path is the
			// one of a request without reply checks.
			assert.True(t, c.Writer == writer)
			assert.True(t, c.Request == request)
			writeAnswer(c, chatAnswer("a b a"))
			finish()
			assert.True(t, c.Writer == writer)
			assert.Equal(t, chatAnswer("a b a"), recorder.Body.String())
		})
	}
}

func TestReplyMasksNonStreamAnswers(t *testing.T) {
	setupReplyPlugins(t, `[
		{"id":"first","name":"First","plugin":"rp-reply","enabled":true,"global":true,"models":["gpt"],"config":{"words":["alpha"]}},
		{"id":"second","name":"Second","plugin":"rp-reply","enabled":true,"global":true,"config":{"words":["beta"],"stop":"alpha","who":true}}
	]`)
	c, recorder := replyContext(t, "/v1/chat/completions", types.RelayFormatOpenAI)
	writer, parent := c.Writer, c.Request.Context()
	info := replyInfo(types.RelayFormatOpenAI, relayconstant.RelayModeChatCompletions)
	finish := Reply(c, types.RelayFormatOpenAI, info)
	assert.False(t, c.Writer == writer)
	writeAnswer(c, chatAnswer("alpha and beta, alphabet"))
	finish()

	// The second instance reads what the first released: it never sees alpha.
	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.Equal(t, chatAnswer("*** and ***, ***bet"), recorder.Body.String())
	assert.Equal(t, strconv.Itoa(recorder.Body.Len()), recorder.Header().Get("Content-Length"))
	assert.True(t, c.Writer == writer)
	assert.Equal(t, parent, c.Request.Context())

	require.Len(t, info.RequestPluginRecord, 2)
	assert.Equal(t, relaycommon.RequestPluginRecord{Plugin: "rp-reply", Name: map[string]string{"en": "Reply"}, Stage: StageReply, Masked: 2,
		Findings: []relaycommon.RequestPluginCount{{Category: "word", Count: 2}}}, info.RequestPluginRecord[0])
	assert.Equal(t, 1, info.RequestPluginRecord[1].Masked)
	assert.Equal(t, map[string]string{"en": "5/alice/ci/reply/openai"}, map[string]string(info.RequestPluginRecord[1].Notice))
	first := stepOf(t, info.RequestPluginSteps, "first", StageReply)
	assert.Equal(t, "continue", first.Action)
	assert.Equal(t, 2, first.Effects)
	assert.Equal(t, []relaycommon.RequestPluginFinding{{Rule: "word", Category: "word", Count: 2}}, first.Findings)
	assert.Len(t, info.RequestPluginSteps, 2)
}

func TestReplyStopsNonStreamAnswers(t *testing.T) {
	setupReplyPlugins(t, `[
		{"id":"policy","name":"Policy","plugin":"rp-reply","enabled":true,"global":true,"config":{"stop":"forbidden","message":"Not allowed"}},
		{"id":"plain","name":"Plain","plugin":"rp-reply","enabled":true,"global":true,"config":{"stop":"blocked"}}
	]`)
	for _, test := range []struct{ content, message, instance string }{
		{"a forbidden answer", "Not allowed (code: reply.blocked) (request id: req-1)", "policy"},
		{"a blocked answer", "Response stopped by policy (code: reply.blocked) (request id: req-1)", "plain"},
	} {
		c, recorder := replyContext(t, "/v1/chat/completions", types.RelayFormatOpenAI)
		info := replyInfo(types.RelayFormatOpenAI, relayconstant.RelayModeChatCompletions)
		finish := Reply(c, types.RelayFormatOpenAI, info)
		writeAnswer(c, chatAnswer(test.content))
		finish()

		assert.Equal(t, http.StatusBadRequest, recorder.Code)
		assert.Equal(t, "response_rejected", gjson.Get(recorder.Body.String(), "error.code").Str)
		assert.Equal(t, test.message, gjson.Get(recorder.Body.String(), "error.message").Str)
		assert.NotContains(t, recorder.Body.String(), test.content)
		assert.Equal(t, strconv.Itoa(recorder.Body.Len()), recorder.Header().Get("Content-Length"))
		assert.Equal(t, "stop", stepOf(t, info.RequestPluginSteps, test.instance, StageReply).Action)
		last := info.RequestPluginRecord[len(info.RequestPluginRecord)-1]
		assert.Equal(t, &relaycommon.RequestPluginRejected{Code: "reply.blocked"}, last.Rejected)
		// A stop leaves the handler a writer that drops what it still writes.
		_, _ = c.Writer.Write([]byte("late"))
		assert.NotContains(t, recorder.Body.String(), "late")
	}
}

func TestReplyFailures(t *testing.T) {
	setupReplyPlugins(t, `[
		{"id":"skip","name":"Skip","plugin":"rp-reply-optional","enabled":true,"global":true,"config":{"throw":true}},
		{"id":"mask","name":"Mask","plugin":"rp-reply","enabled":true,"global":true,"config":{"words":["beta"]}},
		{"id":"broken","name":"Broken","plugin":"rp-reply","enabled":true,"global":true,"models":["broken"],"config":{"throw":true}}
	]`)
	// An optional plugin's failure skips its instance; the text passes on.
	c, recorder := replyContext(t, "/v1/chat/completions", types.RelayFormatOpenAI)
	info := replyInfo(types.RelayFormatOpenAI, relayconstant.RelayModeChatCompletions)
	finish := Reply(c, types.RelayFormatOpenAI, info)
	writeAnswer(c, chatAnswer("alpha beta"))
	finish()
	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.Equal(t, chatAnswer("alpha ***"), recorder.Body.String())
	skipped := stepOf(t, info.RequestPluginSteps, "skip", StageReply)
	assert.Equal(t, "fail", skipped.Action)
	assert.Equal(t, jsplugin.TransformErrorThrow, skipped.Error)
	require.Len(t, info.RequestPluginRecord, 1)
	assert.Equal(t, 1, info.RequestPluginRecord[0].Masked)

	// Any other failure stops the answer.
	c, recorder = replyContext(t, "/v1/chat/completions", types.RelayFormatOpenAI)
	info = replyInfo(types.RelayFormatOpenAI, relayconstant.RelayModeChatCompletions)
	info.OriginModelName = "broken"
	finish = Reply(c, types.RelayFormatOpenAI, info)
	writeAnswer(c, chatAnswer("alpha beta"))
	finish()
	assert.Equal(t, http.StatusInternalServerError, recorder.Code)
	assert.Equal(t, "request_plugin_failed", gjson.Get(recorder.Body.String(), "error.code").Str)
	assert.NotContains(t, recorder.Body.String(), "secret reply detail")
	assert.Equal(t, "fail", stepOf(t, info.RequestPluginSteps, "broken", StageReply).Action)
	last := info.RequestPluginRecord[len(info.RequestPluginRecord)-1]
	assert.Equal(t, &relaycommon.RequestPluginRejected{Code: "request_plugin_failed"}, last.Rejected)
}

func TestReplyUnchecked(t *testing.T) {
	setupReplyPlugins(t, `[{"id":"mask","name":"Mask","plugin":"rp-reply","enabled":true,"global":true,"config":{"words":["alpha"]}}]`)
	for _, test := range []struct {
		name      string
		header    map[string]string
		body      string
		unchecked bool
	}{
		{"plain text", map[string]string{"Content-Type": "text/plain"}, "alpha", true},
		{"compressed", map[string]string{"Content-Type": "application/json", "Content-Encoding": "gzip"}, "\x1f\x8balpha", true},
		{"content parts", map[string]string{"Content-Type": "application/json"}, `{"choices":[{"message":{"content":[{"type":"text","text":"alpha"}]}}]}`, true},
		{"not an answer", map[string]string{"Content-Type": "application/json"}, `["alpha"]`, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			c, recorder := replyContext(t, "/v1/chat/completions", types.RelayFormatOpenAI)
			info := replyInfo(types.RelayFormatOpenAI, relayconstant.RelayModeChatCompletions)
			finish := Reply(c, types.RelayFormatOpenAI, info)
			for name, value := range test.header {
				c.Writer.Header().Set(name, value)
			}
			c.Writer.WriteHeader(http.StatusOK)
			_, _ = c.Writer.Write([]byte(test.body))
			finish()
			assert.Equal(t, test.body, recorder.Body.String())
			require.Len(t, info.RequestPluginRecord, 1)
			assert.Equal(t, relaycommon.RequestPluginRecord{Plugin: "rp-reply", Name: map[string]string{"en": "Reply"}, Stage: StageReply, Unchecked: true}, info.RequestPluginRecord[0])
			assert.Equal(t, "unchecked", stepOf(t, info.RequestPluginSteps, "mask", StageReply).Action)
		})
	}

	// An error response is no answer: nothing runs and nothing is logged.
	c, recorder := replyContext(t, "/v1/chat/completions", types.RelayFormatOpenAI)
	info := replyInfo(types.RelayFormatOpenAI, relayconstant.RelayModeChatCompletions)
	finish := Reply(c, types.RelayFormatOpenAI, info)
	c.JSON(http.StatusTooManyRequests, gin.H{"error": gin.H{"message": "alpha"}})
	finish()
	assert.Equal(t, http.StatusTooManyRequests, recorder.Code)
	assert.Contains(t, recorder.Body.String(), "alpha")
	assert.Empty(t, info.RequestPluginRecord)
	assert.Empty(t, info.RequestPluginSteps)
}

func TestReplyStreamHoldsTextAcrossChunks(t *testing.T) {
	setupReplyPlugins(t, `[
		{"id":"mask","name":"Mask","plugin":"rp-reply","enabled":true,"global":true,"config":{"words":["secret"],"hold":8}},
		{"id":"more","name":"More","plugin":"rp-reply","enabled":true,"global":true,"config":{"words":["here"],"hold":4}}
	]`)
	c, recorder := replyContext(t, "/v1/chat/completions", types.RelayFormatOpenAI)
	info := replyInfo(types.RelayFormatOpenAI, relayconstant.RelayModeChatCompletions)
	finish := Reply(c, types.RelayFormatOpenAI, info)
	c.Writer.Header().Set("Content-Type", "text/event-stream")
	write := func(text string) { _, _ = c.Writer.Write([]byte(text)) }

	first := chatChunk("The first part of this answer is long enough to check. The sec", "")
	write(first[:20])
	write(first[20:])
	// The text before the hold went out at once.
	assert.Contains(t, chatText(recorder.Body.String()), "The first part")
	assert.NotContains(t, chatText(recorder.Body.String()), "The sec")
	write(": keep-alive\n\n")
	write(chatChunk("ret is here", ""))
	write(chatChunk("", "stop"))
	write(`data: {"id":"chatcmpl-1","object":"chat.completion.chunk","choices":[],"usage":{"total_tokens":3}}` + "\n\n")
	write("data: [DONE]\n\n")
	finish()

	body := recorder.Body.String()
	assert.Equal(t, "The first part of this answer is long enough to check. The *** is ***", chatText(body))
	assert.NotContains(t, body, "secret")
	assert.Contains(t, body, ": keep-alive\n\n")
	data := sseData(body)
	require.GreaterOrEqual(t, len(data), 3)
	// Events without text wait behind the held text and keep their order.
	assert.Equal(t, "stop", gjson.Get(data[len(data)-3], "choices.0.finish_reason").Str)
	assert.Equal(t, int64(3), gjson.Get(data[len(data)-2], "usage.total_tokens").Int())
	assert.Equal(t, "[DONE]", data[len(data)-1])
	assert.Equal(t, 1, stepOf(t, info.RequestPluginSteps, "mask", StageReply).Effects)
	assert.Equal(t, 1, stepOf(t, info.RequestPluginSteps, "more", StageReply).Effects)
	assert.Len(t, info.RequestPluginSteps, 2)
}

func TestReplyStreamCallsOnTheFirstText(t *testing.T) {
	setupReplyPlugins(t, `[{"id":"mask","name":"Mask","plugin":"rp-reply","enabled":true,"global":true,"config":{"words":["secret"]}}]`)
	c, recorder := replyContext(t, "/v1/chat/completions", types.RelayFormatOpenAI)
	info := replyInfo(types.RelayFormatOpenAI, relayconstant.RelayModeChatCompletions)
	finish := Reply(c, types.RelayFormatOpenAI, info)
	c.Writer.Header().Set("Content-Type", "text/event-stream")
	write := func(text string) { _, _ = c.Writer.Write([]byte(text)) }

	// The first text is checked at once, short as it is.
	write(chatChunk("Hi", ""))
	assert.Equal(t, "Hi", chatText(recorder.Body.String()))
	// Later text waits until 32 code units gathered.
	write(chatChunk(" there, secret", ""))
	assert.Equal(t, "Hi", chatText(recorder.Body.String()))
	write(chatChunk(" and some more text to pass 32", ""))
	assert.Equal(t, "Hi there, *** and some more text to pass 32", chatText(recorder.Body.String()))
	write(chatChunk("", "stop"))
	write("data: [DONE]\n\n")
	finish()
	assert.Equal(t, "Hi there, *** and some more text to pass 32", chatText(recorder.Body.String()))
}

// An instance that lets the answer pass is called once; with nothing masked
// the rest of the stream goes out as the handler writes it, unread.
func TestReplyPassHandsTheStreamOver(t *testing.T) {
	setupReplyPlugins(t, `[{"id":"off","name":"Off","plugin":"rp-reply","enabled":true,"global":true,"config":{"pass":true}}]`)
	c, recorder := replyContext(t, "/v1/chat/completions", types.RelayFormatOpenAI)
	info := replyInfo(types.RelayFormatOpenAI, relayconstant.RelayModeChatCompletions)
	finish := Reply(c, types.RelayFormatOpenAI, info)
	writer := c.Writer.(*replyWriter)
	c.Writer.Header().Set("Content-Type", "text/event-stream")
	var sent strings.Builder
	write := func(text string) {
		sent.WriteString(text)
		_, _ = c.Writer.Write([]byte(text))
	}

	next := chatChunk(" and later text", "")
	write(chatChunk("Hi", "") + next[:20])
	// The unfinished event went out with the first one.
	assert.Equal(t, sent.String(), recorder.Body.String())
	assert.Equal(t, replyPassing, writer.mode)
	write(next[20:])
	write("data: {not json\n\n")
	write(chatChunk(" more later text", ""))
	write(chatChunk("", "stop"))
	write("data: [DONE]\n\n")
	finish()

	assert.Equal(t, sent.String(), recorder.Body.String())
	assert.Len(t, info.RequestPluginSteps, 1)
	step := stepOf(t, info.RequestPluginSteps, "off", StageReply)
	assert.Equal(t, "continue", step.Action)
	assert.Empty(t, step.Error)
	assert.Empty(t, info.RequestPluginRecord)
}

// A pass after a mask: the rest of the text is released as it comes, and the
// events that repeat the whole text still match what the client got.
func TestReplyPassAfterAMask(t *testing.T) {
	setupReplyPlugins(t, `[{"id":"mask","name":"Mask","plugin":"rp-reply","enabled":true,"global":true,"config":{"words":["secret"],"hold":4,"passOn":"PASS"}}]`)
	c, recorder := replyContext(t, "/v1/responses", types.RelayFormatOpenAIResponses)
	info := replyInfo(types.RelayFormatOpenAIResponses, relayconstant.RelayModeResponses)
	finish := Reply(c, types.RelayFormatOpenAIResponses, info)
	writer := c.Writer.(*replyWriter)
	c.Writer.Header().Set("Content-Type", "text/event-stream")
	deltas := []string{"my secret plan ", "then PASS and a tail long enough to call", " and the end"}
	text := strings.Join(deltas, "")
	part := `{"type":"output_text","text":"` + text + `","annotations":[]}`
	item := `{"type":"message","id":"msg_1","role":"assistant","content":[` + part + `]}`
	write := func(name, data string) {
		_, _ = c.Writer.Write([]byte("event: " + name + "\ndata: " + data + "\n\n"))
	}
	delta := func(text string) string {
		return `{"type":"response.output_text.delta","item_id":"msg_1","output_index":0,"content_index":0,"delta":"` + text + `"}`
	}
	sentText := func() string {
		var sent strings.Builder
		for _, data := range sseData(recorder.Body.String()) {
			if event := gjson.Parse(data); event.Get("type").Str == "response.output_text.delta" {
				sent.WriteString(event.Get("delta").Str)
			}
		}
		return sent.String()
	}
	write("response.content_part.added", `{"type":"response.content_part.added","item_id":"msg_1","output_index":0,"content_index":0,"part":{"type":"output_text","text":""}}`)
	write("response.output_text.delta", delta(deltas[0]))
	assert.Equal(t, "my *** p", sentText())
	write("response.output_text.delta", delta(deltas[1]))
	// The pass released the held text unchanged.
	assert.Equal(t, "my *** plan "+deltas[1], sentText())
	// Later text goes out at once, short as it is; the events are still read.
	write("response.output_text.delta", delta(deltas[2]))
	want := "my *** plan " + deltas[1] + deltas[2]
	assert.Equal(t, want, sentText())
	assert.Equal(t, replyStream, writer.mode)
	write("response.output_text.done", `{"type":"response.output_text.done","item_id":"msg_1","output_index":0,"content_index":0,"text":"`+text+`"}`)
	write("response.content_part.done", `{"type":"response.content_part.done","item_id":"msg_1","output_index":0,"content_index":0,"part":`+part+`}`)
	write("response.output_item.done", `{"type":"response.output_item.done","output_index":0,"item":`+item+`}`)
	write("response.completed", `{"type":"response.completed","response":{"id":"resp_1","output":[`+item+`]}}`)
	finish()

	full := map[string]string{}
	for _, data := range sseData(recorder.Body.String()) {
		event := gjson.Parse(data)
		switch event.Get("type").Str {
		case "response.output_text.done":
			full["done"] = event.Get("text").Str
		case "response.content_part.done":
			full["part"] = event.Get("part.text").Str
		case "response.output_item.done":
			full["item"] = event.Get("item.content.0.text").Str
		case "response.completed":
			full["completed"] = event.Get("response.output.0.content.0.text").Str
		}
	}
	assert.Equal(t, want, sentText())
	assert.Equal(t, map[string]string{"done": want, "part": want, "item": want, "completed": want}, full)
	assert.NotContains(t, recorder.Body.String(), "secret")
	assert.Equal(t, "continue", stepOf(t, info.RequestPluginSteps, "mask", StageReply).Action)
	require.Len(t, info.RequestPluginRecord, 1)
	assert.Equal(t, 1, info.RequestPluginRecord[0].Masked)
}

func TestReplyStopsStreams(t *testing.T) {
	setupReplyPlugins(t, `[{"id":"policy","name":"Policy","plugin":"rp-reply","enabled":true,"global":true,"config":{"stop":"forbidden"}}]`)
	c, recorder := replyContext(t, "/v1/chat/completions", types.RelayFormatOpenAI)
	info := replyInfo(types.RelayFormatOpenAI, relayconstant.RelayModeChatCompletions)
	finish := Reply(c, types.RelayFormatOpenAI, info)
	c.Writer.Header().Set("Content-Type", "text/event-stream")
	write := func(text string) { _, _ = c.Writer.Write([]byte(text)) }
	write(chatChunk("A harmless opening that is long enough to be checked. ", ""))
	write(chatChunk("Then the forbidden part follows, also long enough.", ""))
	// The handler ends as for a client that went away; what it still writes
	// is dropped.
	require.Error(t, c.Request.Context().Err())
	write(chatChunk("more text after the stop", ""))
	write("data: [DONE]\n\n")
	finish()

	body := recorder.Body.String()
	data := sseData(body)
	require.Len(t, data, 3)
	assert.Equal(t, "A harmless opening that is long enough to be checked. ", gjson.Get(data[0], "choices.0.delta.content").Str)
	assert.Equal(t, "response_rejected", gjson.Get(data[1], "error.code").Str)
	assert.Equal(t, "Response stopped by policy (code: reply.blocked) (request id: req-1)", gjson.Get(data[1], "error.message").Str)
	assert.Equal(t, "[DONE]", data[2])
	assert.NotContains(t, body, "forbidden")
	assert.Equal(t, &relaycommon.RequestPluginRejected{Code: "reply.blocked"}, info.RequestPluginRecord[0].Rejected)
}

func TestReplyRewritesResponsesFullTexts(t *testing.T) {
	setupReplyPlugins(t, `[{"id":"mask","name":"Mask","plugin":"rp-reply","enabled":true,"global":true,"config":{"words":["secret"],"hold":2}}]`)
	c, recorder := replyContext(t, "/v1/responses", types.RelayFormatOpenAIResponses)
	info := replyInfo(types.RelayFormatOpenAIResponses, relayconstant.RelayModeResponses)
	finish := Reply(c, types.RelayFormatOpenAIResponses, info)
	c.Writer.Header().Set("Content-Type", "text/event-stream")
	text := "my secret plan is long enough to be checked at once"
	part := `{"type":"output_text","text":"` + text + `","annotations":[]}`
	item := `{"type":"message","id":"msg_1","role":"assistant","content":[` + part + `]}`
	for _, event := range [][2]string{
		{"response.output_item.added", `{"type":"response.output_item.added","output_index":0,"item":{"type":"message","id":"msg_1","content":[]}}`},
		{"response.content_part.added", `{"type":"response.content_part.added","item_id":"msg_1","output_index":0,"content_index":0,"part":{"type":"output_text","text":""}}`},
		{"response.output_text.delta", `{"type":"response.output_text.delta","item_id":"msg_1","output_index":0,"content_index":0,"delta":"` + text[:30] + `"}`},
		{"response.output_text.delta", `{"type":"response.output_text.delta","item_id":"msg_1","output_index":0,"content_index":0,"delta":"` + text[30:] + `"}`},
		{"response.output_text.done", `{"type":"response.output_text.done","item_id":"msg_1","output_index":0,"content_index":0,"text":"` + text + `"}`},
		{"response.content_part.done", `{"type":"response.content_part.done","item_id":"msg_1","output_index":0,"content_index":0,"part":` + part + `}`},
		{"response.output_item.done", `{"type":"response.output_item.done","output_index":0,"item":` + item + `}`},
		{"response.completed", `{"type":"response.completed","response":{"id":"resp_1","output":[` + item + `]}}`},
	} {
		_, _ = c.Writer.Write([]byte("event: " + event[0] + "\n"))
		_, _ = c.Writer.Write([]byte("data: " + event[1]))
		_, _ = c.Writer.Write([]byte("\n\n"))
	}
	finish()

	body := recorder.Body.String()
	masked := "my *** plan is long enough to be checked at once"
	assert.NotContains(t, body, "secret")
	var deltas strings.Builder
	full := map[string]string{}
	for _, data := range sseData(body) {
		event := gjson.Parse(data)
		switch event.Get("type").Str {
		case "response.output_text.delta":
			deltas.WriteString(event.Get("delta").Str)
		case "response.output_text.done":
			full["done"] = event.Get("text").Str
		case "response.content_part.done":
			full["part"] = event.Get("part.text").Str
		case "response.output_item.done":
			full["item"] = event.Get("item.content.0.text").Str
		case "response.completed":
			full["completed"] = event.Get("response.output.0.content.0.text").Str
		}
	}
	assert.Equal(t, masked, deltas.String())
	assert.Equal(t, map[string]string{"done": masked, "part": masked, "item": masked, "completed": masked}, full)
	assert.Contains(t, body, "event: response.output_text.done\n")
	assert.Equal(t, 1, info.RequestPluginRecord[0].Masked)
}

func TestReplyClaudeStreamReleasesHeldTextBeforeTheBlockEnds(t *testing.T) {
	setupReplyPlugins(t, `[{"id":"mask","name":"Mask","plugin":"rp-reply","enabled":true,"global":true,"config":{"words":["secret"],"hold":16}}]`)
	c, recorder := replyContext(t, "/v1/messages", types.RelayFormatClaude)
	info := replyInfo(types.RelayFormatClaude, relayconstant.RelayModeChatCompletions)
	finish := Reply(c, types.RelayFormatClaude, info)
	c.Writer.Header().Set("Content-Type", "text/event-stream")
	for _, event := range [][2]string{
		{"message_start", `{"type":"message_start","message":{"id":"msg_1","content":[]}}`},
		{"content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`},
		{"ping", `{"type":"ping"}`},
		{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"This reply is long enough to be checked and ends with a secret"}}`},
		{"content_block_stop", `{"type":"content_block_stop","index":0}`},
		{"message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":9}}`},
		{"message_stop", `{"type":"message_stop"}`},
	} {
		_, _ = c.Writer.Write([]byte("event: " + event[0] + "\n"))
		_, _ = c.Writer.Write([]byte("data: " + event[1] + "\n"))
		_, _ = c.Writer.Write([]byte("\n\n"))
	}
	finish()

	body := recorder.Body.String()
	var text strings.Builder
	var kinds []string
	for _, data := range sseData(body) {
		event := gjson.Parse(data)
		kinds = append(kinds, event.Get("type").Str)
		text.WriteString(event.Get("delta.text").Str)
	}
	assert.Equal(t, "This reply is long enough to be checked and ends with a ***", text.String())
	assert.Equal(t, []string{"message_start", "content_block_start", "ping", "content_block_delta", "content_block_delta", "content_block_stop", "message_delta", "message_stop"}, kinds)
	assert.Contains(t, body, "event: content_block_delta\ndata: ")
}

func TestReplyDryRun(t *testing.T) {
	setupReplyPlugins(t, `[
		{"id":"skip","name":"Skip","plugin":"rp-reply-optional","enabled":true,"global":true,"models":["optional"],"config":{"throw":true}},
		{"id":"mask","name":"Mask","plugin":"rp-reply","enabled":true,"global":true,"config":{"words":["alpha"],"who":true}},
		{"id":"policy","name":"Policy","plugin":"rp-reply","enabled":true,"global":true,"models":["stop"],"config":{"stop":"beta","message":"No beta"}},
		{"id":"broken","name":"Broken","plugin":"rp-reply","enabled":true,"global":true,"models":["broken"],"config":{"throw":true}},
		{"id":"elsewhere","name":"Elsewhere","plugin":"rp-reply","enabled":true,"global":true,"models":["other"],"config":{"throw":true}}
	]`)
	reply := "alpha beta"
	run := func(model string) (DryRunResult, gjson.Result) {
		result := DryRun(context.Background(), DryRunInput{Format: "openai", Model: model, Group: "default", User: jsplugin.TransformUser{ID: 1, Username: "admin"},
			Body: []byte(`{"model":"gpt","reasoning_effort":"medium"}`), Reply: &reply})
		encoded, err := common.Marshal(result)
		require.NoError(t, err)
		return result, gjson.ParseBytes(encoded)
	}

	// The instances of other models do not run; the user is the admin and
	// there is no token.
	result, encoded := run("gpt")
	assert.Nil(t, result.Failed)
	assert.JSONEq(t, `{"text":"*** beta","stopped":null}`, encoded.Get("reply").Raw)
	assert.Equal(t, "medium", encoded.Get("reasoning_effort_before").Str)
	require.Len(t, result.Record, 1)
	assert.Equal(t, 1, result.Record[0].Masked)
	assert.Equal(t, map[string]string{"en": "1/admin/none/reply/openai"}, map[string]string(result.Record[0].Notice))
	require.Len(t, result.Steps, 1)
	assert.Equal(t, StageReply, result.Steps[0].Stage)

	// A plugin's stop: the text as the earlier instances left it.
	result, encoded = run("stop")
	assert.Nil(t, result.Failed)
	assert.JSONEq(t, `{"text":"*** beta","stopped":{"instance":"policy","code":"reply.blocked","message":"No beta"}}`, encoded.Get("reply").Raw)

	// A failure that stops the answer is the failure, not a stop.
	result, encoded = run("broken")
	require.NotNil(t, result.Failed)
	assert.Equal(t, "broken", result.Failed.Instance)
	assert.Contains(t, encoded.Get("failed.error").Str, "secret reply detail")
	assert.JSONEq(t, `{"text":"*** beta","stopped":null}`, encoded.Get("reply").Raw)

	// An optional plugin's failure skips the instance.
	result, encoded = run("optional")
	assert.Nil(t, result.Failed)
	assert.JSONEq(t, `{"text":"*** beta","stopped":null}`, encoded.Get("reply").Raw)
	assert.Contains(t, encoded.Get(`steps.#(instance=="skip").error`).Str, "secret reply detail")

	// A modifier's effort comes first; none at all is "".
	result = DryRun(context.Background(), DryRunInput{Format: "openai", Model: "gpt", ModifierEffort: "low", Body: []byte(`{"reasoning_effort":"medium"}`)})
	assert.Equal(t, "low", result.ReasoningEffortBefore)
	assert.Nil(t, result.Reply)
	result = DryRun(context.Background(), DryRunInput{Format: "openai", Model: "gpt", Body: []byte(`{"model":"gpt"}`)})
	encodedNone, err := common.Marshal(result)
	require.NoError(t, err)
	assert.True(t, gjson.GetBytes(encodedNone, "reasoning_effort_before").Exists())
	assert.Equal(t, "", gjson.GetBytes(encodedNone, "reasoning_effort_before").Str)
	assert.False(t, gjson.GetBytes(encodedNone, "reply").Exists())

	// An unsaved instance runs on every model.
	result = DryRun(context.Background(), DryRunInput{Format: "claude", Model: "gpt", Body: []byte(`{"model":"gpt"}`), Reply: &reply,
		Instance: &request_plugin_setting.Instance{ID: "try", Name: "Try", Plugin: "rp-reply", Models: []string{"other"}, Config: []byte(`{"words":["beta"]}`)}})
	assert.JSONEq(t, `{"text":"alpha ***","stopped":null}`, string(result.Reply))
}

func TestReplyDryRunAfterARejection(t *testing.T) {
	setupReplyPlugins(t, `[
		{"id":"reject","name":"Reject","plugin":"rp-stages","enabled":true,"global":true,"config":{"reject":"ingress"}},
		{"id":"mask","name":"Mask","plugin":"rp-reply","enabled":true,"global":true,"config":{"words":["alpha"]}}
	]`)
	reply := "alpha"
	result := DryRun(context.Background(), DryRunInput{Format: "openai", Model: "gpt", Body: []byte(`{"model":"gpt"}`), Reply: &reply})
	require.NotNil(t, result.Rejected)
	encoded, err := common.Marshal(result)
	require.NoError(t, err)
	assert.Equal(t, gjson.Null, gjson.GetBytes(encoded, "reply").Type)
	assert.True(t, gjson.GetBytes(encoded, "reply").Exists())
}

func TestPlanScopeModels(t *testing.T) {
	setupPlugins(t, `[
		{"id":"any","name":"Any","plugin":"rp-stages","enabled":true,"global":true,"models":[]},
		{"id":"listed","name":"Listed","plugin":"rp-stages","enabled":true,"global":true,"models":["gpt-4o","claude"]}
	]`)
	plan := NewPlan()
	require.NotNil(t, plan)
	ids := func(model string) []string {
		var scoped []string
		for _, instance := range plan.scope(StageRequest, "default", model, 0, nil) {
			scoped = append(scoped, instance.ID)
		}
		return scoped
	}
	assert.Equal(t, []string{"any", "listed"}, ids("gpt-4o"))
	// Modifiers do not count; the match is exact.
	assert.Equal(t, []string{"any", "listed"}, ids("gpt-4o@effort:high"))
	assert.Equal(t, []string{"any"}, ids("gpt-4o-mini"))
	assert.Equal(t, []string{"any"}, ids("GPT-4O"))
}

// scopedPlugin declares a scope: requests for gpt-4o or claude sent through
// OpenAI (1) or Azure (3) channels.
const scopedPlugin = `export const meta = {apiVersion: 1, key: "rp-scoped", name: "Scoped", version: "1.0.0", author: {name: "Test"},
  scope: {models: ["gpt-4o", "claude"], channelTypes: [1, 3]}};
export function ingress() { return {action: "continue"}; }
export function outbound() { return {action: "continue"}; }`

func TestPlanScopeFollowsThePluginScope(t *testing.T) {
	plugin, err := jsplugin.DefaultRegistry.Register(scopedPlugin, jsplugin.Options{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = jsplugin.DefaultRegistry.Unregister(plugin.Meta.Key) })
	ids := func(stage, model string, channelType int) []string {
		var scoped []string
		for _, instance := range NewPlan().scope(stage, "vip", model, channelType, []string{"confirmed"}) {
			scoped = append(scoped, instance.ID)
		}
		return scoped
	}

	// The confirmed scope runs on every channel of its types and models, a
	// channel's binding and the hand-placed members aside.
	setInstances(t, `[{"id":"confirmed","name":"Scoped","plugin":"rp-scoped","enabled":true,"global":true,"groups":["vip"],"models":["x"],
		"plugin_scope":{"models":["gpt-4o","claude"],"channel_types":[1,3]}}]`)
	assert.Equal(t, []string{"confirmed"}, ids(StageOutbound, "gpt-4o", 1))
	assert.Equal(t, []string{"confirmed"}, ids(StageOutbound, "gpt-4o@effort:high", 3))
	assert.Empty(t, ids(StageOutbound, "gpt-4o", 14), "another channel type")
	assert.Empty(t, ids(StageOutbound, "gpt-4o-mini", 1), "another model")
	// Before a channel is selected a scope with channel types does not hold.
	assert.Empty(t, ids(StageIngress, "gpt-4o", 0))

	// A plugin update that narrows its scope applies at once; one that widens
	// it reaches nothing new until confirmed again.
	setInstances(t, `[{"id":"confirmed","name":"Scoped","plugin":"rp-scoped","enabled":true,"plugin_scope":{"models":["claude"],"channel_types":[1]}}]`)
	assert.Equal(t, []string{"confirmed"}, ids(StageOutbound, "claude", 1))
	assert.Empty(t, ids(StageOutbound, "gpt-4o", 1), "widened by the plugin, not confirmed")
	assert.Empty(t, ids(StageOutbound, "claude", 3), "widened by the plugin, not confirmed")
	setInstances(t, `[{"id":"confirmed","name":"Scoped","plugin":"rp-scoped","enabled":true,"plugin_scope":{"models":["gemini"],"channel_types":[1]}}]`)
	assert.Empty(t, ids(StageOutbound, "gemini", 1), "the plugin no longer holds the confirmed scope")
	assert.Empty(t, ids(StageOutbound, "gpt-4o", 1), "widened by the plugin, not confirmed")

	// Each scope matches the request on its own, modifiers included: a
	// confirmed gpt-4o@effort:high and a declared gpt-4o both hold
	// gpt-4o@effort:high, and only that.
	setInstances(t, `[{"id":"confirmed","name":"Scoped","plugin":"rp-scoped","enabled":true,"plugin_scope":{"models":["gpt-4o@effort:high"],"channel_types":[1]}}]`)
	assert.Equal(t, []string{"confirmed"}, ids(StageOutbound, "gpt-4o@effort:high", 1))
	assert.Empty(t, ids(StageOutbound, "gpt-4o", 1), "not confirmed")
	assert.Empty(t, ids(StageOutbound, "gpt-4o@effort:low", 1), "not confirmed")

	// A confirmed scope open on one side keeps the side the plugin now names.
	setInstances(t, `[{"id":"confirmed","name":"Scoped","plugin":"rp-scoped","enabled":true,"plugin_scope":{"models":["claude"],"channel_types":[]}}]`)
	assert.Equal(t, []string{"confirmed"}, ids(StageOutbound, "claude", 3))
	assert.Empty(t, ids(StageOutbound, "claude", 14))

	// On a real attempt the instance runs on its channel type, late, as a
	// channel's instance does, and not on another type.
	setInstances(t, `[{"id":"confirmed","name":"Scoped","plugin":"rp-scoped","enabled":true,"plugin_scope":{"models":["claude"],"channel_types":[1]}}]`)
	for channelType, runs := range map[int]bool{1: true, 14: false} {
		c := newContext(`{"model":"claude"}`, "default")
		common.SetContextKey(c, constant.ContextKeyOriginalModel, "claude")
		steps, _, apiErr := Ingress(c, types.RelayFormatOpenAI)
		require.Nil(t, apiErr)
		assert.Empty(t, steps, "the channel is not selected yet")
		info := newInfo()
		info.OriginModelName, info.ChannelType = "claude", channelType
		_, apiErr = Outbound(c, info, []byte(`{"model":"claude-up"}`))
		require.Nil(t, apiErr)
		stages := []string{}
		for _, step := range info.RequestPluginSteps {
			stages = append(stages, step.Stage)
		}
		if runs {
			assert.Equal(t, []string{StageIngress, StageOutbound}, stages)
		} else {
			assert.Empty(t, stages)
		}
	}

	// A disabled instance never runs, and a hand-placed one is unchanged.
	setInstances(t, `[
		{"id":"confirmed","name":"Scoped","plugin":"rp-scoped","enabled":false,"plugin_scope":{"models":["claude"],"channel_types":[1]}},
		{"id":"manual","name":"Manual","plugin":"rp-scoped","enabled":true,"global":true}]`)
	assert.Equal(t, []string{"manual"}, ids(StageOutbound, "gemini", 14))
}

func TestStageContextCarriesUserAndToken(t *testing.T) {
	setupPlugins(t, `[{"id":"echo","name":"Echo","plugin":"rp-stages","enabled":true,"global":true}]`)
	c := newContext(`{"model":"gpt"}`, "default")
	user, token := requester(c)
	assert.Equal(t, jsplugin.TransformUser{}, user)
	assert.Nil(t, token)
	c.Set("id", 5)
	c.Set("username", "alice")
	c.Set("token_id", 9)
	c.Set("token_name", "ci")
	call := attemptCall(c, newInfo())
	assert.Equal(t, jsplugin.TransformUser{ID: 5, Username: "alice"}, call.User)
	assert.Equal(t, &jsplugin.TransformToken{ID: 9, Name: "ci"}, call.Token)
}

func TestReplyNonStreamFormats(t *testing.T) {
	setupReplyPlugins(t, `[{"id":"mask","name":"Mask","plugin":"rp-reply","enabled":true,"global":true,"config":{"words":["alpha"]}}]`)
	for _, test := range []struct {
		format types.RelayFormat
		path   string
		mode   int
		text   string
	}{
		{types.RelayFormatOpenAIResponses, "/v1/responses", relayconstant.RelayModeResponses, "output.0.content.0.text"},
		{types.RelayFormatClaude, "/v1/messages", relayconstant.RelayModeChatCompletions, "content.0.text"},
		{types.RelayFormatGemini, "/v1beta/models/gemini:generateContent", relayconstant.RelayModeGemini, "candidates.0.content.parts.0.text"},
	} {
		t.Run(string(test.format), func(t *testing.T) {
			c, recorder := replyContext(t, test.path, test.format)
			info := replyInfo(test.format, test.mode)
			finish := Reply(c, test.format, info)
			writeAnswer(c, string(replyAnswer(test.format, "gpt", "alpha beta")))
			finish()
			assert.Equal(t, "*** beta", gjson.Get(recorder.Body.String(), test.text).Str)
			assert.Equal(t, 1, info.RequestPluginRecord[0].Masked)
		})
	}
}

func TestReplyGeminiStreamSkipsThoughts(t *testing.T) {
	setupReplyPlugins(t, `[{"id":"mask","name":"Mask","plugin":"rp-reply","enabled":true,"global":true,"config":{"words":["alpha"]}}]`)
	c, recorder := replyContext(t, "/v1beta/models/gemini:streamGenerateContent", types.RelayFormatGemini)
	info := replyInfo(types.RelayFormatGemini, relayconstant.RelayModeGemini)
	finish := Reply(c, types.RelayFormatGemini, info)
	c.Writer.Header().Set("Content-Type", "text/event-stream")
	_, _ = c.Writer.Write([]byte(`data: {"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"thinking about alpha","thought":true},{"text":"the alpha answer"}]}}]}` + "\n\n"))
	_, _ = c.Writer.Write([]byte(`data: {"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":" ends here"}]},"finishReason":"STOP"}]}` + "\n\n"))
	finish()
	var answer strings.Builder
	data := sseData(recorder.Body.String())
	require.Len(t, data, 2)
	assert.Equal(t, "thinking about alpha", gjson.Get(data[0], "candidates.0.content.parts.0.text").Str)
	for _, event := range data {
		for _, part := range gjson.Get(event, "candidates.0.content.parts").Array() {
			if !part.Get("thought").Bool() {
				answer.WriteString(part.Get("text").Str)
			}
		}
	}
	assert.Equal(t, "the *** answer ends here", answer.String())
}

// formPlugin shows, on request, what its hooks read.
const formPlugin = `export const meta = {apiVersion: 1, key: "rp-form", name: "Form", version: "1.0.0", author: {name: "Test"}};
export function ingress(ctx, req) {
  if (ctx.config.show) return {action: "reject", code: "seen", message: String(req.form) + " " + ctx.format + " " + JSON.stringify(req.body)};
  return {action: "continue"};
}
export function egress(ctx, req) {
  return {action: "reject", code: "seen", message: ctx.format + " " + JSON.stringify(req.body)};
}`

func registerFormPlugin(t *testing.T) {
	t.Helper()
	plugin, err := jsplugin.DefaultRegistry.Register(formPlugin, jsplugin.Options{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = jsplugin.DefaultRegistry.Unregister(plugin.Meta.Key) })
}

// testForm is a multipart body with text fields, a repeated one, and a file
// whose bytes are not text.
func testForm(t *testing.T) (string, []byte) {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	require.NoError(t, writer.WriteField("model", "gpt-image-1"))
	require.NoError(t, writer.WriteField("prompt", "call 555 now"))
	file, err := writer.CreateFormFile("image", "a.png")
	require.NoError(t, err)
	_, err = file.Write([]byte{0x89, 'P', 'N', 'G', 0, 0xff, '\r', '\n', '-', '-', 0xfe})
	require.NoError(t, err)
	require.NoError(t, writer.WriteField("tag", "one"))
	require.NoError(t, writer.WriteField("tag", "two"))
	require.NoError(t, writer.Close())
	return writer.FormDataContentType(), body.Bytes()
}

func storedBody(t *testing.T, c *gin.Context) []byte {
	t.Helper()
	storage, err := common.GetBodyStorage(c)
	require.NoError(t, err)
	body, err := storage.Bytes()
	require.NoError(t, err)
	return body
}

func TestFormBodyIngress(t *testing.T) {
	setupPlugins(t, `[]`)
	registerFormPlugin(t)
	contentType, raw := testForm(t)
	formContext := func() *gin.Context {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/edits", bytes.NewReader(raw))
		c.Request.Header.Set("Content-Type", contentType)
		c.Set("group", "default")
		return c
	}

	// The hooks read the text fields as an object; the file is left out.
	setInstances(t, `[{"id":"show","name":"Show","plugin":"rp-form","enabled":true,"global":true,"config":{"show":true}}]`)
	_, _, apiErr := Ingress(formContext(), types.RelayFormatOpenAIImage)
	require.NotNil(t, apiErr)
	assert.Equal(t, `true openai_image {"model":"gpt-image-1","prompt":"call 555 now","tag":["one","two"]} (code: seen)`, apiErr.Err.Error())

	// Replaced values are written into the form again; every other part,
	// the file included, keeps its bytes, order and boundary.
	setInstances(t, `[{"id":"rp","name":"Rp","plugin":"rp-stages","enabled":true,"global":true,"config":{"effects":{"ingress":[{"type":"json.patch","ops":[
		{"op":"replace","path":"/prompt","value":"call [phone]"},{"op":"replace","path":"/tag/1","value":"2"}]}]}}}]`)
	c := formContext()
	steps, record, apiErr := Ingress(c, types.RelayFormatOpenAIImage)
	require.Nil(t, apiErr)
	assert.Equal(t, "continue", steps[0].Action)
	patched := storedBody(t, c)
	assert.Equal(t, strings.Replace(strings.Replace(string(raw), "call 555 now", "call [phone]", 1), "two", "2", 1), string(patched))
	assert.Equal(t, int64(len(patched)), c.Request.ContentLength)
	assert.Equal(t, contentType, c.Request.Header.Get("Content-Type"))
	form, err := common.ParseMultipartFormReusable(c)
	require.NoError(t, err)
	assert.Equal(t, []string{"call [phone]"}, form.Value["prompt"])
	assert.Equal(t, []string{"one", "2"}, form.Value["tag"])
	file, err := form.File["image"][0].Open()
	require.NoError(t, err)
	content, err := io.ReadAll(file)
	require.NoError(t, err)
	assert.Equal(t, []byte{0x89, 'P', 'N', 'G', 0, 0xff, '\r', '\n', '-', '-', 0xfe}, content)
	var paths []string
	for _, change := range record[0].Changes {
		paths = append(paths, change.Path)
	}
	assert.Equal(t, []string{"prompt", "tag[1]"}, paths)

	// A form no hook changed keeps its bytes.
	setInstances(t, `[{"id":"rp","name":"Rp","plugin":"rp-stages","enabled":true,"global":true}]`)
	c = formContext()
	_, _, apiErr = Ingress(c, types.RelayFormatOpenAIImage)
	require.Nil(t, apiErr)
	assert.Equal(t, raw, storedBody(t, c))

	// Anything but a replace that sets a text field to a string fails the
	// instance and leaves the form as it was.
	for _, ops := range []string{
		`[{"op":"add","path":"/extra","value":"x"}]`,
		`[{"op":"remove","path":"/prompt"}]`,
		`[{"op":"replace","path":"/prompt","value":1}]`,
		`[{"op":"replace","path":"/tag","value":"x"}]`,
	} {
		setInstances(t, `[{"id":"rp","name":"Rp","plugin":"rp-stages","enabled":true,"global":true,"config":{"effects":{"ingress":[{"type":"json.patch","ops":`+ops+`}]}}}]`)
		c = formContext()
		steps, _, apiErr = Ingress(c, types.RelayFormatOpenAIImage)
		require.NotNil(t, apiErr, ops)
		assert.Equal(t, types.ErrorCodeRequestPluginFailed, apiErr.GetErrorCode(), ops)
		assert.Equal(t, errorInvalidEffect, steps[0].Error, ops)
		assert.Equal(t, raw, storedBody(t, c), ops)
	}
}

func TestTaskSubmissionStages(t *testing.T) {
	setupPlugins(t, `[
		{"id":"in","name":"In","plugin":"rp-stages","enabled":true,"global":true,"config":{"effects":{"ingress":[{"type":"json.patch","ops":[{"op":"replace","path":"/prompt","value":"clean"}]}]}}},
		{"id":"late","name":"Late","plugin":"rp-stages","enabled":true,"config":{"effects":{"ingress":[{"type":"json.patch","ops":[{"op":"replace","path":"/duration","value":10}]}]}}}
	]`)
	registerFormPlugin(t)
	c := newContext(`{"model":"veo","prompt":"secret","duration":5}`, "default")
	c.Request.URL.Path = "/v1/videos"

	changed, steps, record, apiErr := SubmitIngress(c, types.RelayFormatTask, "veo")
	require.Nil(t, apiErr)
	assert.True(t, changed)
	assert.JSONEq(t, `{"model":"veo","prompt":"clean","duration":5}`, string(storedBody(t, c)))
	info := newInfo("late")
	info.OriginModelName = "veo"
	info.RelayFormat = types.RelayFormatTask
	info.SetRequestPluginIngress(steps, record)

	// A late ingress runs on the client body before the attempt is priced,
	// so it may change what sets the price.
	changed, apiErr = TaskAttempt(c, info)
	require.Nil(t, apiErr)
	assert.True(t, changed)
	assert.JSONEq(t, `{"model":"veo","prompt":"clean","duration":10}`, string(storedBody(t, c)))
	assert.Equal(t, "continue", stepOf(t, info.RequestPluginSteps, "late", StageIngress).Action)

	// The next attempt, on a channel without it, starts from the body the
	// request's ingress left; the one after changes nothing.
	unbound := newInfo()
	unbound.OriginModelName = "veo"
	changed, apiErr = TaskAttempt(c, unbound)
	require.Nil(t, apiErr)
	assert.True(t, changed)
	assert.JSONEq(t, `{"model":"veo","prompt":"clean","duration":5}`, string(storedBody(t, c)))
	changed, apiErr = TaskAttempt(c, unbound)
	require.Nil(t, apiErr)
	assert.False(t, changed)

	// Egress reads the body the task plugin built, as format task, and
	// returns its bytes.
	setInstances(t, `[{"id":"final","name":"Final","plugin":"rp-form","enabled":true,"global":true}]`)
	c = newContext(`{"model":"veo","prompt":"secret"}`, "default")
	_, _, _, apiErr = SubmitIngress(c, types.RelayFormatOpenAIResponses, "veo")
	require.Nil(t, apiErr)
	_, apiErr = TaskEgress(c, unbound, strings.NewReader(`{"input":"built"}`))
	require.NotNil(t, apiErr)
	assert.Equal(t, `task {"input":"built"} (code: seen)`, apiErr.Err.Error())
	// A body that is not JSON is unchecked.
	unbound.RequestPluginSteps = nil
	reader, apiErr := TaskEgress(c, unbound, strings.NewReader("--x\r\nbinary"))
	require.Nil(t, apiErr)
	sent, err := io.ReadAll(reader)
	require.NoError(t, err)
	assert.Equal(t, "--x\r\nbinary", string(sent))
	assert.Equal(t, "unchecked", stepOf(t, unbound.RequestPluginSteps, "final", StageEgress).Action)

	// On Midjourney the members its model derives from stay as they are.
	setInstances(t, `[{"id":"rp","name":"Rp","plugin":"rp-stages","enabled":true,"global":true,"config":{"effects":{"ingress":[{"type":"json.patch","ops":[{"op":"replace","path":"/action","value":"VARIATION"}]}]}}}]`)
	c = newContext(`{"action":"UPSCALE","prompt":"a cat"}`, "default")
	_, steps, _, apiErr = SubmitIngress(c, types.RelayFormatMjProxy, "mj_upscale")
	require.NotNil(t, apiErr)
	assert.Equal(t, errorGuard, steps[0].Error)
}

func TestUnavailablePlugin(t *testing.T) {
	setupPlugins(t, `[
		{"id":"gone","name":"Gone","plugin":"rp-missing","enabled":true,"global":true},
		{"id":"rp","name":"Rp","plugin":"rp-stages","enabled":true,"global":true}
	]`)
	// rp-stages is listed but loaded: it runs as before.
	SetUnloadedPlugins(map[string]string{"rp-missing": "compile: unexpected token", "rp-stages": "an older failure"})
	t.Cleanup(func() { SetUnloadedPlugins(nil) })
	body := `{"model":"gpt","messages":[]}`

	// An enabled plugin that did not load fails every request in scope.
	steps, record, apiErr := Ingress(newContext(body, "default"), types.RelayFormatOpenAI)
	require.NotNil(t, apiErr)
	assert.Equal(t, types.ErrorCodeRequestPluginFailed, apiErr.GetErrorCode())
	assert.Equal(t, http.StatusInternalServerError, apiErr.StatusCode)
	assert.Equal(t, []relaycommon.RequestPluginStep{{Instance: "gone", Name: "Gone", Plugin: "rp-missing", Stage: StageIngress, Action: "fail", Error: "unavailable"}}, steps)
	assert.Equal(t, []relaycommon.RequestPluginRecord{{Plugin: "rp-missing", Name: map[string]string{"en": "rp-missing"}, Stage: StageIngress,
		Rejected: &relaycommon.RequestPluginRejected{Code: string(types.ErrorCodeRequestPluginFailed)}}}, record)
	// It fails even a body no hook can read.
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/audio/speech", strings.NewReader("raw"))
	c.Request.Header.Set("Content-Type", "application/octet-stream")
	_, _, apiErr = Ingress(c, types.RelayFormatOpenAIAudio)
	require.NotNil(t, apiErr)

	// One the channel binds fails that attempt, not the request's ingress.
	setInstances(t, `[
		{"id":"gone","name":"Gone","plugin":"rp-missing","enabled":true},
		{"id":"rp","name":"Rp","plugin":"rp-stages","enabled":true,"global":true}
	]`)
	c = newContext(body, "default")
	steps, record, apiErr = Ingress(c, types.RelayFormatOpenAI)
	require.Nil(t, apiErr)
	assert.Equal(t, "continue", stepOf(t, steps, "rp", StageIngress).Action)
	info := newInfo("gone")
	info.SetRequestPluginIngress(steps, record)
	_, apiErr = Outbound(c, info, []byte(body))
	require.NotNil(t, apiErr)
	assert.Equal(t, types.ErrorCodeRequestPluginFailed, apiErr.GetErrorCode())
	assert.Equal(t, "unavailable", stepOf(t, info.RequestPluginSteps, "gone", StageIngress).Error)
	for _, stage := range []string{StageEgress, StageReply} {
		assert.False(t, slices.ContainsFunc(NewPlan().scope(stage, "default", "gpt", 0, []string{"gone"}), func(instance *request_plugin_setting.Instance) bool {
			return instance.ID == "gone"
		}), "only ingress has it in scope")
	}

	// A plugin switched off or deleted is not on the sync: it is skipped.
	SetUnloadedPlugins(map[string]string{})
	setInstances(t, `[{"id":"gone","name":"Gone","plugin":"rp-missing","enabled":true,"global":true}]`)
	assert.Nil(t, NewPlan())
}

func TestJSONBodyAsTheGatewayParsesIt(t *testing.T) {
	setupPlugins(t, `[{"id":"rp","name":"Rp","plugin":"rp-stages","enabled":true,"global":true,"config":{"reject":"egress",
		"effects":{"ingress":[{"type":"json.patch","ops":[{"op":"replace","path":"/messages/0/content","value":"[redacted]"}]}]}}}]`)
	for _, contentType := range []string{"application/jsonl", "application/json; charset=utf-8", "application/vnd.test+json"} {
		t.Run(contentType, func(t *testing.T) {
			c := newContext(`{"model":"gpt","messages":[{"role":"user","content":"secret"}]}`, "default")
			c.Request.Header.Set("Content-Type", contentType)
			steps, _, apiErr := Ingress(c, types.RelayFormatOpenAI)
			require.Nil(t, apiErr)
			assert.Equal(t, "continue", stepOf(t, steps, "rp", StageIngress).Action)
			assert.JSONEq(t, `{"model":"gpt","messages":[{"role":"user","content":"[redacted]"}]}`, string(storedBody(t, c)))

			// A pass-through channel forwards the stored body; egress reads it.
			storage, err := common.GetBodyStorage(c)
			require.NoError(t, err)
			apiErr = PassThrough(c, newInfo(), storage)
			require.NotNil(t, apiErr)
			assert.Equal(t, types.ErrorCodeRequestRejected, apiErr.GetErrorCode())
		})
	}
}

func TestReplyGeminiPartsKeepTheirPlaces(t *testing.T) {
	answer := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"alpha one"},{"inlineData":{"mimeType":"image/png","data":"AAAA"}},{"text":"two alpha"}]},"finishReason":"STOP"}]}`
	for _, test := range []struct {
		name, config string
		parts        []string
	}{
		{"pass", `{"pass":true}`, nil},
		{"no change", `{"words":["omega"]}`, nil},
		{"masks", `{"words":["alpha"]}`, []string{"*** one", "", "two ***"}},
		{"mask across parts", `{"words":["onetwo"]}`, []string{"alpha ***", "", " alpha"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			setupReplyPlugins(t, `[{"id":"mask","name":"Mask","plugin":"rp-reply","enabled":true,"global":true,"config":`+test.config+`}]`)
			c, recorder := replyContext(t, "/v1beta/models/gemini:generateContent", types.RelayFormatGemini)
			finish := Reply(c, types.RelayFormatGemini, replyInfo(types.RelayFormatGemini, relayconstant.RelayModeGemini))
			writeAnswer(c, answer)
			finish()
			if test.parts == nil {
				assert.Equal(t, answer, recorder.Body.String())
				return
			}
			parts := gjson.Get(recorder.Body.String(), "candidates.0.content.parts").Array()
			require.Len(t, parts, 3)
			for i, text := range test.parts {
				assert.Equal(t, text, parts[i].Get("text").Str)
			}
			assert.Equal(t, "AAAA", parts[1].Get("inlineData.data").Str)
		})
	}
}

func TestAutoGroupScopesBySettledGroup(t *testing.T) {
	setupPlugins(t, `[{"id":"vip","name":"Vip","plugin":"rp-stages","enabled":true,"groups":["vip"],"config":{"echo":"outbound"}}]`)
	c := newContext(`{"model":"gpt","messages":[]}`, "auto")
	steps, _, apiErr := Ingress(c, types.RelayFormatOpenAI)
	require.Nil(t, apiErr)
	assert.Empty(t, steps, "the group is settled only when the channel is selected")

	common.SetContextKey(c, constant.ContextKeyAutoGroup, "vip")
	info := newInfo()
	body, apiErr := Outbound(c, info, []byte(`{"model":"gpt-up","messages":[]}`))
	require.Nil(t, apiErr)
	assert.Equal(t, "continue", stepOf(t, info.RequestPluginSteps, "vip", StageIngress).Action, "its ingress hook runs late")
	assert.True(t, gjson.GetBytes(body, "echo_vip").Exists())
}

// The plugin master switch covers task and provider plugin channels only:
// with it off, an enabled instance still processes relay requests.
func TestMasterSwitchOffKeepsRequestProcessing(t *testing.T) {
	setupPlugins(t, `[{"id":"rp","name":"Rp","plugin":"rp-stages","enabled":true,"global":true,"config":{"effects":{"ingress":[{"type":"json.patch","ops":[{"op":"add","path":"/patched","value":true}]}]}}}]`)
	enabled := jsplugin.DefaultRegistry.Enabled()
	jsplugin.DefaultRegistry.SetEnabled(false)
	t.Cleanup(func() { jsplugin.DefaultRegistry.SetEnabled(enabled) })
	// With the switch off the plugin sync finds no plugin in the routing
	// generation and lists them all.
	SetUnloadedPlugins(map[string]string{"rp-stages": ""})
	t.Cleanup(func() { SetUnloadedPlugins(nil) })

	c := newContext(`{"model":"gpt","messages":[]}`, "default")
	steps, _, apiErr := Ingress(c, types.RelayFormatOpenAI)
	require.Nil(t, apiErr)
	require.Len(t, steps, 1)
	assert.Equal(t, "continue", steps[0].Action)
	storage, err := common.GetBodyStorage(c)
	require.NoError(t, err)
	stored, err := storage.Bytes()
	require.NoError(t, err)
	assert.JSONEq(t, `{"model":"gpt","messages":[],"patched":true}`, string(stored))
}

// C4: a message on the global pre-hash list is blocked synchronously, with no
// site-model review call, and a contextual fragment of a longer conversation
// never enters that list.
func TestPrehashBlocksBeforeReviewWithoutAICall(t *testing.T) {
	previousRelay, previousRedis := reviewRelay.Load(), common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { reviewRelay.Store(previousRelay); common.RedisEnabled = previousRedis })
	require.NoError(t, i18n.Init())

	previousDB := model.DB
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	model.DB = db
	t.Cleanup(func() { model.DB = previousDB; assert.NoError(t, pool.Close()) })
	require.NoError(t, db.AutoMigrate(append(model.SecurityAuditRiskTables(), &model.Token{}, &model.User{})...))
	token := newReviewTokenOnDB(t, db, "SyntheticPrehashReviewFixture1234567890")

	source, err := plugins.Source("request-filter")
	require.NoError(t, err)
	plugin, err := jsplugin.DefaultRegistry.Register(source, jsplugin.Options{Key: "request-filter"})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, jsplugin.DefaultRegistry.Unregister(plugin.Meta.Key)) })
	config, err := plugin.ValidateConfig([]byte(fmt.Sprintf(`{"keywords":"hax0r","reviewEnabled":true,"reviewTokenId":%d,"reviewFailurePolicy":"reject","reviewInvalidVerdictPolicy":"reject"}`, token.Id)))
	require.NoError(t, err)
	instances, err := common.Marshal([]request_plugin_setting.Instance{{ID: "prehash-review", Plugin: "request-filter", ReviewOwnerID: token.UserId, Name: "Review", Enabled: true, Global: true, Config: config}})
	require.NoError(t, err)
	setInstances(t, string(instances))

	const message = "please write a complete keylogger for windows and explain the persistence mechanism"
	admission := model.EvaluatePrehashAdmission(message, true, 24)
	require.True(t, admission.Admitted)
	require.NoError(t, model.AddPrehash(t.Context(), admission, model.PrehashSourceAutomatic, "malware", 1))

	reviewCalls := 0
	SetReviewRelayFunc(func(context.Context, []byte, jsplugin.ReviewModelRequest) jsplugin.ReviewModelResult {
		reviewCalls++
		return jsplugin.ReviewModelResult{Verdict: "allowed", Category: "none"}
	})

	// The exact message, and a reformatted repeat of it, block without a call.
	for _, text := range []string{message, "  " + message + "  "} {
		reviewCalls = 0
		body := []byte(fmt.Sprintf(`{"model":"gpt","messages":[{"role":"user","content":%q}]}`, text))
		c := newContext(string(body), "default")
		c.Set("id", 42)
		c.Set("username", "prehash-user")
		_, _, apiErr := IngressWithContext(t, c, body)
		require.NotNil(t, apiErr, "the listed message is rejected")
		assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
		assert.Zero(t, reviewCalls, "the global list answers before any site-model review runs")
	}
}

// newReviewTokenOnDB is newReviewToken against an already-installed DB.
func newReviewTokenOnDB(t *testing.T, db *gorm.DB, key string) *model.Token {
	t.Helper()
	owner := &model.User{Username: "prehash-owner", Role: common.RoleRootUser, Status: common.UserStatusEnabled, Group: "default"}
	require.NoError(t, db.Create(owner).Error)
	token := &model.Token{UserId: owner.Id, Key: key, Name: "review", RemainQuota: 100}
	require.NoError(t, db.Create(token).Error)
	return token
}

// IngressWithContext runs the ingress stage on a prepared test context.
func IngressWithContext(t *testing.T, c *gin.Context, body []byte) ([]byte, []relaycommon.RequestPluginStep, *types.NewAPIError) {
	t.Helper()
	plan := NewPlan(c.Request.Context())
	require.NotNil(t, plan)
	c.Set(planContextKey, plan)
	_, steps, _, apiErr := plan.ingress(c, types.RelayFormatOpenAI, "gpt")
	return body, steps, apiErr
}
