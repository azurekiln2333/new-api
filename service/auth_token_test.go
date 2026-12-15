package service

import (
	"errors"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func useTestSessionSecret(t *testing.T) {
	t.Helper()
	previous := common.SessionSecret
	common.SessionSecret = "test-session-secret-with-sufficient-entropy"
	t.Cleanup(func() { common.SessionSecret = previous })
}

func TestAccountCredentialVerificationContextBindingKeepsLegacyActions(t *testing.T) {
	useTestSessionSecret(t)
	for _, scenario := range []struct {
		name, context string
		wantIDs       []int
		valid         bool
	}{
		{"credential import", `{"action":"import-credentials","ids":[]}`, []int{}, true},
		{"credential export", `{"action":"export-credentials","ids":[]}`, []int{}, true},
		{"native create", `{"action":"create","ids":[]}`, []int{}, true},
		{"sub2api import", `{"action":"import","ids":[]}`, []int{}, true},
		{"sub2api export retains targets", `{"action":"export","ids":[3,1,3]}`, []int{1, 3}, true},
		{"native update retains target", `{"action":"update","ids":[2]}`, []int{2}, true},
		{"credential import cannot name targets", `{"action":"import-credentials","ids":[1]}`, nil, false},
		{"credential export cannot name targets", `{"action":"export-credentials","ids":[1]}`, nil, false},
		{"null IDs", `{"action":"import-credentials","ids":null}`, nil, false},
		{"missing IDs", `{"action":"export-credentials"}`, nil, false},
		{"wrong ID type", `{"action":"import-credentials","ids":"[]"}`, nil, false},
		{"fractional IDs", `{"action":"export-credentials","ids":[1.5]}`, nil, false},
		{"negative IDs", `{"action":"export-credentials","ids":[-1]}`, nil, false},
		{"zero IDs", `{"action":"import-credentials","ids":[0]}`, nil, false},
		{"legacy export still needs targets", `{"action":"export","ids":[]}`, nil, false},
		{"legacy import still rejects targets", `{"action":"import","ids":[1]}`, nil, false},
		{"unknown action", `{"action":"credentials","ids":[]}`, nil, false},
		{"extra source is not proof context", `{"action":"import-credentials","ids":[],"source":"codebuddy2api"}`, nil, false},
		{"unknown field replaces IDs", `{"action":"export-credentials","other":[]}`, nil, false},
		{"case-insensitive action alias is not a proof field", `{"Action":"import-credentials","ids":[]}`, nil, false},
		{"case-insensitive IDs alias is not a proof field", `{"action":"export-credentials","IDs":[]}`, nil, false},
		{"source query IDs are not proof fields", `{"action":"export-credentials","ids":[],"query_ids":[3,1,3]}`, nil, false},
		{"duplicate import IDs cannot be overwritten", `{"action":"import-credentials","ids":[1],"ids":[]}`, nil, false},
		{"duplicate export IDs cannot be overwritten", `{"action":"export-credentials","ids":[1],"i\u0064s":[]}`, nil, false},
		{"duplicate actions cannot replace the bound operation", `{"action":"import-credentials","action":"export-credentials","ids":[]}`, nil, false},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			binding, err := BindVerificationOperation(VerificationOperation{Scope: VerificationScopeAccountManage, Context: []byte(scenario.context)})
			if !scenario.valid {
				assert.ErrorIs(t, err, ErrVerificationContextInvalid)
				assert.Empty(t, binding)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, VerificationScopeAccountManage, binding.Scope)
			assert.NotEmpty(t, binding.ContextHash)
			var context AccountManageContext
			require.NoError(t, common.UnmarshalJsonStr(scenario.context, &context))
			require.NoError(t, context.Normalize())
			assert.Equal(t, scenario.wantIDs, context.IDs)
		})
	}
	first, err := BindVerificationOperation(VerificationOperation{Scope: VerificationScopeAccountManage, Context: []byte(`{"action":"import-credentials","ids":[]}`)})
	require.NoError(t, err)
	reordered, err := BindVerificationOperation(VerificationOperation{Scope: VerificationScopeAccountManage, Context: []byte(`{ "ids" : [], "action" : "import-credentials" }`)})
	require.NoError(t, err)
	assert.Equal(t, first, reordered)
	export, err := BindVerificationOperation(VerificationOperation{Scope: VerificationScopeAccountManage, Context: []byte(`{"action":"export-credentials","ids":[]}`)})
	require.NoError(t, err)
	assert.NotEqual(t, first.ContextHash, export.ContextHash, "a credential import proof does not authorize export")
}

func TestAccountCredentialVerificationTargetSetsStaySeparate(t *testing.T) {
	useTestSessionSecret(t)
	for _, action := range []string{"update", "delete", "update-credentials", "export"} {
		t.Run(action, func(t *testing.T) {
			unordered, err := common.Marshal(AccountManageContext{Action: action, IDs: []int{3, 1, 3}})
			require.NoError(t, err)
			first, err := BindVerificationOperation(VerificationOperation{Scope: VerificationScopeAccountManage, Context: unordered})
			require.NoError(t, err)
			ordered, err := common.Marshal(AccountManageContext{Action: action, IDs: []int{1, 3}})
			require.NoError(t, err)
			second, err := BindVerificationOperation(VerificationOperation{Scope: VerificationScopeAccountManage, Context: ordered})
			require.NoError(t, err)
			assert.Equal(t, first, second, "legacy target order and repetition do not change the authorized set")
			other, err := common.Marshal(AccountManageContext{Action: action, IDs: []int{1}})
			require.NoError(t, err)
			otherBinding, err := BindVerificationOperation(VerificationOperation{Scope: VerificationScopeAccountManage, Context: other})
			require.NoError(t, err)
			assert.NotEqual(t, first.ContextHash, otherBinding.ContextHash, "a different legacy target set needs a different proof")
			_, err = BindVerificationOperation(VerificationOperation{Scope: VerificationScopeAccountManage, Context: []byte(`{"action":"` + action + `","ids":[]}`)})
			assert.ErrorIs(t, err, ErrVerificationContextInvalid)
		})
	}
	legacy, err := BindVerificationOperation(VerificationOperation{Scope: VerificationScopeAccountManage, Context: []byte(`{"action":"export","ids":[1,3]}`)})
	require.NoError(t, err)
	source, err := BindVerificationOperation(VerificationOperation{Scope: VerificationScopeAccountManage, Context: []byte(`{"action":"export-credentials","ids":[]}`)})
	require.NoError(t, err)
	assert.NotEqual(t, legacy.ContextHash, source.ContextHash, "legacy selected-target export and source-file export are distinct authorizations")
	for _, count := range []int{1000, 1001} {
		ids := make([]int, count)
		for i := range ids {
			ids[i] = 1
		}
		context := AccountManageContext{Action: "export", IDs: ids}
		err := context.Normalize()
		if count == 1001 {
			assert.ErrorIs(t, err, ErrVerificationContextInvalid, "the input limit applies before deduplication")
			continue
		}
		require.NoError(t, err)
		assert.Equal(t, []int{1}, context.IDs)
	}
}

func TestAccessTokenRoundTripAndPurposeIsolation(t *testing.T) {
	setupAuthSessionTestDB(t)
	useTestSessionSecret(t)
	identity := AuthIdentity{UserID: 42, SessionID: "session-1", UserAuthVersion: 3, SessionVersion: 2}

	token, expiresAt, err := IssueAccessToken(identity)
	require.NoError(t, err)
	assert.Positive(t, expiresAt)

	parsed, err := ParseAccessToken(token)
	require.NoError(t, err)
	assert.Equal(t, identity, parsed)

	binding, err := BindVerificationOperation(VerificationOperation{Scope: "channel.key.read", Context: []byte(`{"channel_id":123}`)})
	require.NoError(t, err)
	proof, _, err := IssueSecurityProof(identity, "2fa", binding)
	require.NoError(t, err)
	_, err = ParseAccessToken(proof)
	assert.ErrorIs(t, err, ErrAuthTokenInvalid)
}

func TestAccessTokenRejectsTampering(t *testing.T) {
	useTestSessionSecret(t)
	identity := AuthIdentity{UserID: 42, SessionID: "session-1", UserAuthVersion: 1, SessionVersion: 1}
	token, _, err := IssueAccessToken(identity)
	require.NoError(t, err)

	tamperAt := len(token) - 2
	replacement := "x"
	if token[tamperAt] == 'x' {
		replacement = "y"
	}
	tampered := token[:tamperAt] + replacement + token[tamperAt+1:]
	_, err = ParseAccessToken(tampered)
	assert.ErrorIs(t, err, ErrAuthTokenInvalid)

	_, internal, err := ParseDashboardAccessToken(tampered)
	assert.True(t, internal)
	assert.ErrorIs(t, err, ErrAuthTokenInvalid)
}

func TestDashboardAccessTokenClassification(t *testing.T) {
	setupAuthSessionTestDB(t)
	useTestSessionSecret(t)

	identity, internal, err := ParseDashboardAccessToken("opaque.key.with-dots")
	require.NoError(t, err)
	assert.False(t, internal)
	assert.Empty(t, identity)

	external := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"iss": "external-issuer",
		"aud": authTokenAudience,
		"exp": time.Now().Add(time.Minute).Unix(),
	})
	externalRaw, err := external.SignedString([]byte("external-secret"))
	require.NoError(t, err)
	_, internal, err = ParseDashboardAccessToken(externalRaw)
	require.NoError(t, err)
	assert.False(t, internal)

	unknownUse := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"iss":       authTokenIssuer,
		"aud":       authTokenAudience,
		"token_use": "third_party",
		"exp":       time.Now().Add(time.Minute).Unix(),
	})
	unknownUseRaw, err := unknownUse.SignedString([]byte("external-secret"))
	require.NoError(t, err)
	_, internal, err = ParseDashboardAccessToken(unknownUseRaw)
	require.NoError(t, err)
	assert.False(t, internal)

	binding, err := BindVerificationOperation(VerificationOperation{Scope: "channel.key.read", Context: []byte(`{"channel_id":123}`)})
	require.NoError(t, err)
	proof, _, err := IssueSecurityProof(AuthIdentity{
		UserID: 42, SessionID: "session-1", UserAuthVersion: 1, SessionVersion: 1,
	}, "2fa", binding)
	require.NoError(t, err)
	_, internal, err = ParseDashboardAccessToken(proof)
	assert.True(t, internal)
	assert.ErrorIs(t, err, ErrAuthTokenInvalid)

	expiredClaims := authClaims{
		TokenUse:        accessTokenUse,
		SessionID:       "expired-session",
		UserAuthVersion: 1,
		SessionVersion:  1,
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    authTokenIssuer,
			Subject:   "42",
			Audience:  jwt.ClaimStrings{authTokenAudience},
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(-time.Minute)),
			NotBefore: jwt.NewNumericDate(time.Now().Add(-2 * time.Minute)),
			IssuedAt:  jwt.NewNumericDate(time.Now().Add(-2 * time.Minute)),
			ID:        "expired-token",
		},
	}
	expired, err := jwt.NewWithClaims(jwt.SigningMethodHS256, expiredClaims).SignedString(authSigningKey(accessTokenUse))
	require.NoError(t, err)
	_, internal, err = ParseDashboardAccessToken(expired)
	assert.True(t, internal)
	assert.ErrorIs(t, err, ErrAuthTokenExpired)
}

func TestSecurityProofBindsIdentityAndOperation(t *testing.T) {
	setupAuthSessionTestDB(t)
	useTestSessionSecret(t)
	identity := AuthIdentity{UserID: 42, SessionID: "session-1", UserAuthVersion: 3, SessionVersion: 2}
	operation := VerificationOperation{Scope: "channel.key.read", Context: []byte(`{"channel_id":123}`)}
	binding, err := BindVerificationOperation(operation)
	require.NoError(t, err)
	proof, _, err := IssueSecurityProof(identity, "2fa", binding)
	require.NoError(t, err)

	claims, err := verifySecurityProof(proof, identity, binding)
	require.NoError(t, err)
	assert.Equal(t, "2fa", claims.Method)

	wrongScope, err := BindVerificationOperation(VerificationOperation{Scope: "passkey.delete"})
	require.NoError(t, err)
	_, err = verifySecurityProof(proof, identity, wrongScope)
	assert.ErrorIs(t, err, ErrProofScope)

	otherChannel, err := BindVerificationOperation(VerificationOperation{Scope: "channel.key.read", Context: []byte(`{"channel_id":456}`)})
	require.NoError(t, err)
	_, err = verifySecurityProof(proof, identity, otherChannel)
	assert.ErrorIs(t, err, ErrProofContext)

	otherSession := identity
	otherSession.SessionID = "session-2"
	_, err = verifySecurityProof(proof, otherSession, binding)
	assert.True(t, errors.Is(err, ErrAuthTokenInvalid))

	claims, err = parseAuthClaims(proof, securityProofTokenUse, authSigningKey(securityProofTokenUse))
	require.NoError(t, err)
	claims.ExpiresAt = jwt.NewNumericDate(time.Now().Add(-time.Minute))
	expired, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(authSigningKey(securityProofTokenUse))
	require.NoError(t, err)
	_, err = ConsumeOperationProof(expired, identity, operation)
	assert.ErrorIs(t, err, ErrAuthTokenExpired)
}

func TestSecurityProofBindsAccessTokenSession(t *testing.T) {
	setupAuthSessionTestDB(t)
	useTestSessionSecret(t)
	identity := AuthIdentity{UserID: 42, SessionID: model.AccessTokenSessionID(7), UserAuthVersion: 3, SessionVersion: model.AccessTokenSessionVersion}
	binding, err := BindVerificationOperation(VerificationOperation{Scope: VerificationScopeTwoFADisable})
	require.NoError(t, err)
	proof, _, err := IssueSecurityProof(identity, "password", binding)
	require.NoError(t, err)

	claims, err := verifySecurityProof(proof, identity, binding)
	require.NoError(t, err)
	assert.Equal(t, identity.SessionID, claims.SessionID)

	for _, sessionID := range []string{model.AccessTokenSessionID(8), "session-1"} {
		other := identity
		other.SessionID = sessionID
		_, err = verifySecurityProof(proof, other, binding)
		assert.ErrorIs(t, err, ErrAuthTokenInvalid, sessionID)
	}
}
