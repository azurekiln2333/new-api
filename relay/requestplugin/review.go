package requestplugin

import (
	"context"
	"crypto/sha256"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/setting/request_plugin_setting"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/tidwall/gjson"
)

// ReviewActor is supplied only by trusted server code after authentication or
// an authoritative job-owner lookup. Never bind it from a submitted JSON body.
// UserID is the originating user (not the review-token owner).
type ReviewActor struct {
	UserID          int
	SourceRequestID string
}

// ReviewModel is the guarded Go host entry for on-path and background review.
// It snapshots the saved request-filter instance and accepts selected text only;
// model, policy, credential, endpoint and timeout remain administrator-owned.
// Applications importing controller register its ordinary billed relay at init.
func ReviewModel(ctx context.Context, actor ReviewActor, instanceID, selectedText string) jsplugin.ReviewModelResult {
	if ctx == nil || actor.UserID <= 0 || actor.SourceRequestID == "" || len(actor.SourceRequestID) > 128 || instanceID == "" {
		return jsplugin.ReviewFailure("invalid_request")
	}
	if ctx.Err() != nil {
		return jsplugin.ReviewFailure("timeout")
	}
	if common.IsSiteReview(ctx) {
		return jsplugin.ReviewFailure("unavailable")
	}
	var instance *request_plugin_setting.Instance
	for _, saved := range request_plugin_setting.GetInstances() {
		if saved.ID == instanceID && saved.Plugin == "request-filter" && saved.Enabled {
			copy := saved
			instance = &copy
			break
		}
	}
	if instance == nil || !gjson.GetBytes(instance.Config, "reviewEnabled").Bool() {
		return jsplugin.ReviewFailure("unavailable")
	}
	// Saved instances were normalized at their write boundary. Do not execute
	// validateConfig JavaScript again from a background host call.
	config := instance.Config
	request := jsplugin.ReviewModelRequest{
		Endpoint: gjson.GetBytes(config, "reviewEndpoint").Str, Model: gjson.GetBytes(config, "reviewModel").Str,
		SystemPrompt: gjson.GetBytes(config, "reviewPrompt").Str, Text: selectedText, MaxTokens: 32, Temperature: 0,
		TimeoutMS: int(gjson.GetBytes(config, "reviewTimeoutSeconds").Int()) * 1000,
	}
	if failure := request.Failure(); failure != "" {
		return jsplugin.ReviewFailure(failure)
	}
	ctx, cancel := context.WithTimeout(context.WithValue(ctx, common.RequestIdKey, actor.SourceRequestID), time.Duration(request.TimeoutMS)*time.Millisecond)
	defer cancel()
	plan := &Plan{instances: []request_plugin_setting.Instance{*instance}}
	result, err := plan.reviewModel(ctx, jsplugin.TransformContext{User: jsplugin.TransformUser{ID: actor.UserID}, Instance: jsplugin.TransformInstance{ID: instanceID}}, request)
	if ctx.Err() != nil {
		return jsplugin.ReviewFailure("timeout")
	}
	if err != nil {
		return jsplugin.ReviewFailure("transport")
	}
	return result
}

// ReviewRelayFunc invokes the ordinary authenticated relay with a fresh context.
// The controller registers it without reversing the plugin dependency direction.
type ReviewRelayFunc func(context.Context, []byte, jsplugin.ReviewModelRequest) jsplugin.ReviewModelResult

var reviewRelay atomic.Pointer[ReviewRelayFunc]

func SetReviewRelayFunc(fn ReviewRelayFunc) {
	if fn == nil {
		reviewRelay.Store(nil)
		return
	}
	reviewRelay.Store(&fn)
}

type reviewCacheEntry struct {
	result  jsplugin.ReviewModelResult
	expires time.Time
}

type reviewFlight struct {
	done   chan struct{}
	result jsplugin.ReviewModelResult
}

type reviewCostState struct {
	sync.Mutex
	verdicts map[[32]byte]reviewCacheEntry
	users    map[int][]time.Time
	inflight map[[32]byte]*reviewFlight
}

var reviewCosts = reviewCostState{verdicts: map[[32]byte]reviewCacheEntry{}, users: map[int][]time.Time{}}

// allowReviewCall uses a shared rolling window when Redis is configured. It
// fails closed on coordination failure, and never puts text or credentials in
// Redis. Single-node installations use the same rolling-minute semantics.
func allowReviewCall(ctx context.Context, userID int, now time.Time) bool {
	if userID <= 0 {
		return false
	}
	if common.RedisEnabled {
		if common.RDB == nil {
			return false
		}
		const script = `local t=redis.call('TIME'); local now=t[1]*1000+math.floor(t[2]/1000); redis.call('ZREMRANGEBYSCORE',KEYS[1],'-inf',now-60000); if redis.call('ZCARD',KEYS[1])>=30 then return 0 end; redis.call('ZADD',KEYS[1],now,ARGV[1]); redis.call('PEXPIRE',KEYS[1],60000); return 1`
		key := "site-review:actual:{user:" + strconv.Itoa(userID) + "}"
		allowed, err := redis.NewScript(script).Run(ctx, common.RDB, []string{key}, common.NewRequestId()).Int()
		return err == nil && allowed == 1
	}
	reviewCosts.Lock()
	defer reviewCosts.Unlock()
	for id, calls := range reviewCosts.users {
		if len(calls) == 0 || !calls[len(calls)-1].After(now.Add(-time.Minute)) {
			delete(reviewCosts.users, id)
		}
	}
	calls := reviewCosts.users[userID]
	first := 0
	for first < len(calls) && !calls[first].After(now.Add(-time.Minute)) {
		first++
	}
	calls = calls[first:]
	if len(calls) >= 30 || len(reviewCosts.users) >= 10000 && len(calls) == 0 {
		return false
	}
	reviewCosts.users[userID] = append(calls, now)
	return true
}

// Resolve the binding before either cache. The originating user is distinct
// from the administrator who owns the review credential.
func (p *Plan) reviewModel(ctx context.Context, tctx jsplugin.TransformContext, request jsplugin.ReviewModelRequest) (jsplugin.ReviewModelResult, error) {
	if failure := request.Failure(); failure != "" {
		return jsplugin.ReviewFailure(failure), nil
	}
	if ctx.Err() != nil {
		return jsplugin.ReviewFailure("timeout"), nil
	}
	if tctx.User.ID <= 0 {
		return jsplugin.ReviewFailure("invalid_request"), nil
	}
	var instance *request_plugin_setting.Instance
	for i := range p.instances {
		if p.instances[i].ID == tctx.Instance.ID && p.instances[i].Plugin == "request-filter" {
			instance = &p.instances[i]
			break
		}
	}
	if instance == nil || !gjson.GetBytes(instance.Config, "reviewEnabled").Bool() {
		return jsplugin.ReviewFailure("unavailable"), nil
	}
	id, ok := request_plugin_setting.ReviewTokenID(instance.Config)
	if !ok {
		return jsplugin.ReviewFailure("unavailable"), nil
	}
	// A dry run's unsaved instance has no stored binding yet: bind it to the
	// caller for the trial, exactly as saving it would bind the administrator
	// who saved it. Saved instances keep their saved ReviewOwnerID.
	ownerID := instance.ReviewOwnerID
	if ownerID == 0 && p.reviewByCaller {
		ownerID = tctx.User.ID
	}
	token, err := model.GetReviewTokenByID(id, ownerID)
	if err != nil {
		return jsplugin.ReviewFailure("unavailable"), nil
	}
	owner, err := model.GetUserCache(token.UserId)
	if err != nil || owner.Status != common.UserStatusEnabled {
		return jsplugin.ReviewFailure("unavailable"), nil
	}
	if allowed := token.GetIpLimits(); len(allowed) > 0 && !common.IsIpInCIDRList(net.IPv4(127, 0, 0, 1), allowed) {
		return jsplugin.ReviewFailure("unavailable"), nil
	}
	if group := token.Group; group != "" && (!service.GroupInUserUsableGroups(owner.Group, group) || group != "auto" && !ratio_setting.ContainsGroupRatio(group)) {
		return jsplugin.ReviewFailure("unavailable"), nil
	}
	group := token.Group
	if group == "" {
		group = owner.Group
	}
	var groups []string
	if group == "auto" {
		configured, err := token.GetAutoGroups()
		if err != nil {
			return jsplugin.ReviewFailure("unavailable"), nil
		}
		if len(configured) == 0 {
			groups = service.GetUserAutoGroup(owner.Group)
		} else {
			groups = service.FilterUserTokenAutoGroups(owner.Group, configured)
		}
		if len(groups) == 0 {
			return jsplugin.ReviewFailure("unavailable"), nil
		}
	}
	canonical := request.Model
	if token.ModelLimitsEnabled {
		lookup := &gin.Context{}
		lookup.Set("id", token.UserId)
		common.SetContextKey(lookup, constant.ContextKeyUsingGroup, group)
		common.SetContextKey(lookup, constant.ContextKeyUserGroup, owner.Group)
		if group == "auto" {
			common.SetContextKey(lookup, constant.ContextKeyTokenAutoGroups, groups)
		}
		canonical, err = service.ResolveRequestModelIdentity(lookup, request.Model)
		if err != nil || !service.TokenModelLimitAllows(token.GetModelLimitsMap(), canonical, common.GetContextKeyString(lookup, constant.ContextKeyCatalogModel)) {
			return jsplugin.ReviewFailure("unavailable"), nil
		}
	}
	secret := []byte(token.Key)
	defer clear(secret)
	keyHash := sha256.Sum256(secret)
	// Truncation describes how this stage selected the text. It changes neither
	// the selected text nor the review policy sent to the model.
	input := request
	input.Truncated = false
	requestJSON, _ := common.Marshal(input)
	configHash := sha256.Sum256(instance.Config)
	hash := sha256.New()
	_, _ = hash.Write(keyHash[:])
	_, _ = hash.Write(configHash[:])
	identity, _ := common.Marshal([]any{instance.ID, tctx.User.ID, token.UserId, token.Id, owner.Group, group, groups, canonical})
	_, _ = hash.Write(identity)
	_, _ = hash.Write(requestJSON)
	var digest [32]byte
	copy(digest[:], hash.Sum(nil))
	if result, ok := p.reviewResults[digest]; ok {
		result.Reused = true
		return result, nil
	}
	result := dispatchReview(ctx, tctx.User.ID, secret, request, digest)
	if p.reviewResults == nil {
		p.reviewResults = map[[32]byte]jsplugin.ReviewModelResult{}
	}
	p.reviewResults[digest] = result
	return result, nil
}

func dispatchReview(ctx context.Context, userID int, secret []byte, request jsplugin.ReviewModelRequest, digest [32]byte) jsplugin.ReviewModelResult {
	now := time.Now()
	reviewCosts.Lock()
	cached, found := reviewCosts.verdicts[digest]
	if found && cached.expires.After(now) {
		reviewCosts.Unlock()
		cached.result.Reused = true
		return cached.result
	}
	if flight := reviewCosts.inflight[digest]; flight != nil {
		reviewCosts.Unlock()
		clear(secret)
		select {
		case <-flight.done:
			result := flight.result
			result.Reused = true
			return result
		case <-ctx.Done():
			return jsplugin.ReviewFailure("timeout")
		}
	}
	if len(reviewCosts.inflight) >= 10000 {
		reviewCosts.Unlock()
		return jsplugin.ReviewFailure("rate_limited")
	}
	flight := &reviewFlight{done: make(chan struct{}), result: jsplugin.ReviewFailure("transport")}
	if reviewCosts.inflight == nil {
		reviewCosts.inflight = map[[32]byte]*reviewFlight{}
	}
	reviewCosts.inflight[digest] = flight
	reviewCosts.Unlock()
	defer func() {
		reviewCosts.Lock()
		delete(reviewCosts.inflight, digest)
		close(flight.done)
		reviewCosts.Unlock()
	}()
	fn := reviewRelay.Load()
	if fn == nil {
		flight.result = jsplugin.ReviewFailure("unavailable")
		return flight.result
	}
	// The controller carries admission to the final outbound boundary. Invalid
	// credentials, denied models and local quota failures consume no allowance.
	parent := ctx
	ctx = common.WithSiteReviewAdmission(parent, func() error {
		if !allowReviewCall(parent, userID, time.Now()) {
			return common.ErrSiteReviewRateLimited
		}
		return nil
	})
	result := (*fn)(ctx, secret, request)
	if !result.Valid() {
		result = jsplugin.ReviewFailure("invalid_verdict")
	}
	flight.result = result
	if result.Failure == "" {
		reviewCosts.Lock()
		for key, entry := range reviewCosts.verdicts {
			if !entry.expires.After(now) {
				delete(reviewCosts.verdicts, key)
			}
		}
		if len(reviewCosts.verdicts) < 10000 {
			reviewCosts.verdicts[digest] = reviewCacheEntry{result: result, expires: now.Add(10 * time.Minute)}
		}
		reviewCosts.Unlock()
	}
	return result
}
