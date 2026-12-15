package service

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/go-redis/redis/v8"
)

// CNBRegistrar has no local authentication or rate-limit cache. The optional
// port is trusted server configuration for the workspace sender's template.
type CNBRegistrar struct {
	Redis         *redis.Client
	Notifications chan<- model.CNBRegistrationNotice
	WorkspacePort int
}

var cnbRegistrationChanges = make(chan model.CNBRegistrationNotice, 128)

func DefaultCNBRegistrar() *CNBRegistrar {
	return &CNBRegistrar{Redis: common.RDB, Notifications: cnbRegistrationChanges}
}

// CNBRegistrationNotifications is a wake-up stream, not proof of application.
// Consumers also reconcile PendingCNBRegistrations on startup and periodically.
func CNBRegistrationNotifications() <-chan model.CNBRegistrationNotice {
	return cnbRegistrationChanges
}

func (r *CNBRegistrar) notify(notice model.CNBRegistrationNotice) {
	if notice.Endpoint == "" {
		return
	}
	select {
	case r.Notifications <- notice:
	default: // The durable flags survive a full or unconfigured queue.
	}
}

// Match the account secret box's restart-stable configuration. Never use
// process-random defaults, the imported registrationToken, or a client key.
func cnbRegistrationSecret() []byte {
	secret := os.Getenv("CRYPTO_SECRET")
	if secret == "" {
		secret = os.Getenv("SESSION_SECRET")
	}
	return []byte(secret)
}

func cnbVerifier(key []byte, token string) string {
	return common.GenerateHMACWithKey(key, "new-api/cnb/registration/verifier/v1/"+token)
}

// Use one fixed-window decision for both dimensions. Consume the IP budget
// first, even for malformed headers, so one peer cannot allocate unbounded
// token keys. Rejected attempts never refresh an existing expiry.
var cnbRegistrationLimit = redis.NewScript(`
local function take(key, limit)
  local n = redis.call('INCR', key)
  local ttl = redis.call('PTTL', key)
  if ttl < 0 then
    redis.call('EXPIRE', key, 60)
    ttl = 60000
  end
  if n > limit then return math.max(1, math.ceil(ttl / 1000)) end
  return 0
end
local retry = take(KEYS[1], 60)
if retry > 0 or #KEYS == 1 then return retry end
return take(KEYS[2], 30)
`)

// Authenticate runs before any body reads. A positive retry delay represents
// throttling, not a token lookup failure. No Redis authority means no admission.
func (r *CNBRegistrar) Authenticate(ctx context.Context, clientIP string, tokens []string) (model.CNBRegistrationGrant, int, error) {
	var denied model.CNBRegistrationGrant
	ip, err := netip.ParseAddr(clientIP)
	if err != nil || ip.Zone() != "" || r == nil || r.Redis == nil {
		return denied, 0, model.ErrAccountStorage
	}
	clientIP = ip.Unmap().String()
	key := cnbRegistrationSecret()
	defer clear(key)
	if len(key) == 0 {
		return denied, 0, model.ErrAccountStorage
	}
	const prefix = "rateLimit:v2:{cnb-register}:"
	keys := []string{prefix + "ip:" + common.GenerateHMACWithKey(key, "new-api/cnb/limit/ip/"+clientIP)}
	var verifier string
	if len(tokens) == 1 && len(tokens[0]) <= 128 && accountQuotaHeaderValue(tokens[0], false) && !strings.Contains(tokens[0], ",") {
		verifier = cnbVerifier(key, tokens[0])
		keys = append(keys, prefix+"token:"+common.GenerateHMACWithKey(key, "new-api/cnb/limit/token/"+verifier))
	}
	limitCtx, cancel := context.WithTimeout(ctx, time.Second)
	retry, err := cnbRegistrationLimit.Run(limitCtx, r.Redis, keys).Int()
	cancel()
	if err != nil || retry < 0 || retry > 60 {
		return denied, 0, model.ErrAccountStorage
	}
	if retry > 0 || verifier == "" {
		return denied, retry, model.ErrAccountConflict
	}
	grant, err := model.AuthenticateCNBRegistration(ctx, verifier, clientIP)
	return grant, 0, err
}

// Keep the frozen import and export document untouched. Do not promote a
// credential echoed in valid-looking metadata to a response or audit field.
func cnbRegistrationIdentity(account *model.Account, endpoint string) (string, string, error) {
	credentials, err := account.OpenCredentials()
	if err != nil {
		return "", "", model.ErrAccountStorage
	}
	defer clearAccountCredentialValues(credentials)
	workspace, _, err := accountCNBWorkspace(credentials)
	if err != nil {
		return "", "", model.ErrAccountConflict
	}
	secrets := accountSourceCredentialSecrets(account, credentials)
	if redactAccountText(workspace.Org, secrets) != workspace.Org || redactAccountText(workspace.Repo, secrets) != workspace.Repo {
		return "", "", model.ErrAccountConflict
	}
	if redactAccountText(endpoint, secrets) != endpoint {
		return "", "", model.ErrAccountInvalid
	}
	return workspace.Org, workspace.Repo, nil
}

// RotateToken is an explicit administrator action, not an HTTP callback or
// an implicit side effect of enrollment. Return the generated secret once,
// only after the rotation and its audit have committed. A failed action does
// not restore the consumed proof.
func (r *CNBRegistrar) RotateToken(ctx context.Context, identity AuthIdentity, proof string, id int, expected int64) (string, error) {
	if r == nil || model.DB == nil || ctx.Err() != nil {
		return "", model.ErrAccountStorage
	}
	if id <= 0 || expected < 0 || strings.HasPrefix(identity.SessionID, model.AccessTokenSessionPrefix) {
		return "", model.ErrUserSessionInactive
	}
	key := cnbRegistrationSecret()
	defer clear(key)
	if len(key) == 0 {
		return "", common.ErrSecretBoxUnconfigured
	}
	binding, err := common.Marshal(AccountManageContext{Action: "update-credentials", IDs: []int{id}})
	if err != nil {
		return "", model.ErrAccountInvalid
	}
	authorization, err := ConsumeOperationProof(proof, identity, VerificationOperation{Scope: VerificationScopeAccountManage, Context: binding})
	if err != nil {
		logger.LogWarn(ctx, common.LogText("CNB rotation authorization failed (actor=%d, account=%d)", identity.UserID, id))
		return "", model.ErrUserSessionInactive
	}
	var random [32]byte
	defer clear(random[:])
	if _, err := rand.Read(random[:]); err != nil {
		return "", model.ErrAccountStorage
	}
	token := "CNB_" + base64.RawURLEncoding.EncodeToString(random[:])
	notice, err := model.RotateCNBRegistration(ctx, authorization, id, expected, cnbVerifier(key, token), cnbRegistrationIdentity)
	if err != nil {
		logger.LogWarn(ctx, common.LogText("CNB rotation rejected (actor=%d, account=%d)", identity.UserID, id))
		return "", err
	}
	r.notify(notice)
	if ctx.Err() != nil {
		return "", model.ErrAccountStorage
	}
	return token, nil
}

// Only a complete port suffix may be templated. This validates an origin,
// never dials it. The probe consumer must pin public resolved IPs, verify TLS
// for this host, and disallow redirects and proxy bypass at connection time.
func (r *CNBRegistrar) workspaceOrigin(uri string) (string, error) {
	port := r.WorkspacePort
	if port == 0 {
		port = 9001
	}
	if port < 1 || port > 65535 {
		return "", model.ErrAccountStorage
	}
	if prefix, ok := strings.CutSuffix(strings.TrimSuffix(uri, "/"), "-{{port}}.cnb.run"); ok {
		uri = prefix + "-" + strconv.Itoa(port) + ".cnb.run"
	}
	endpoint, err := NormalizeCNBWorkspaceEndpoint(uri)
	if err != nil || endpoint == "" || !strings.HasPrefix(uri, "https://") {
		return "", model.ErrAccountInvalid
	}
	label := strings.TrimSuffix(strings.TrimPrefix(endpoint, "https://"), ".cnb.run")
	if len(label) > 63 || strings.HasPrefix(label, "-") {
		return "", model.ErrAccountInvalid
	}
	return endpoint, nil
}

func (r *CNBRegistrar) Register(ctx context.Context, grant model.CNBRegistrationGrant, uri string, relay model.CNBRelayReceipt) (model.CNBRegistrationObservation, error) {
	endpoint, err := r.workspaceOrigin(uri)
	if err != nil {
		return model.CNBRegistrationObservation{}, err
	}
	result, changed, err := model.CommitCNBRegistration(ctx, grant, endpoint, relay, cnbRegistrationIdentity)
	if err == nil && changed {
		r.notify(result.CNBRegistrationNotice)
	}
	return result, err
}
