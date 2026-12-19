package controller

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAccountCNBCanonicalCallbackRotationAndReplayBoundaries(t *testing.T) {
	router, identity, token := accountManagementFixture(t)
	name, platform, kind := "synthetic-cnb", "cnb", "apikey"
	credentials := map[string]common.RawMessage{
		"apiKey":            common.RawMessage(`"synthetic-proxy-key"`),
		"registrationToken": common.RawMessage(`"synthetic-registration-token-1234567890123456"`),
	}
	input := model.AccountInput{Name: &name, Platform: &platform, Type: &kind, Credentials: credentials, Extra: map[string]common.RawMessage{
		"org": common.RawMessage(`"synthetic-org"`), "repo": common.RawMessage(`"synthetic-org/repo"`),
	}}
	account, err := model.CreateAccount(t.Context(), input)
	require.NoError(t, err)
	state, err := account.OpenCNBRegistration()
	require.NoError(t, err)
	assert.Equal(t, "1", state.Revision)
	assert.NotContains(t, account.Credentials, "synthetic-registration-token")
	oldToken := "synthetic-registration-token-1234567890123456"
	rotationProof := accountCNBRotationProof(t, identity, account.Id, state.Revision)
	rotation := accountManagementRequest(t, router, http.MethodPost, "/api/account/cnb/orgs/"+itoa(account.Id)+"/rotate", token, rotationProof, map[string]string{"expected_revision": state.Revision})
	require.Equal(t, http.StatusOK, rotation.Code, rotation.Body.String())
	var rotated struct {
		Data struct {
			RegistrationToken string `json:"registration_token"`
			Revision          string `json:"revision"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(rotation.Body.Bytes(), &rotated))
	assert.NotContains(t, rotation.Body.String(), oldToken)
	stale := accountCNBCallbackRequest(router, oldToken, "https://workspace-9001.cnb.run", "198.51.100.11:4567")
	assert.GreaterOrEqual(t, stale.Code, http.StatusBadRequest)
	current := accountCNBCallbackRequest(router, rotated.Data.RegistrationToken, "https://workspace-9001.cnb.run", "198.51.100.100:4567")
	require.NotEmpty(t, rotated.Data.RegistrationToken)
	assert.Equal(t, "2", rotated.Data.Revision)
	require.Equal(t, http.StatusOK, current.Code, current.Body.String())
	assert.Contains(t, current.Body.String(), `"ok":true`)
	assert.Contains(t, current.Body.String(), `"revision":"3"`)
	assert.NotContains(t, current.Body.String(), rotated.Data.RegistrationToken)
	assert.Contains(t, current.Header().Get("Cache-Control"), "no-store")
	invalid := accountCNBCallbackRequest(router, rotated.Data.RegistrationToken, "https://127.0.0.1-9001.cnb.run/path", "198.51.100.100:4567")
	assert.Equal(t, http.StatusBadRequest, invalid.Code)
	duplicateBody := bytes.NewBufferString(`{"uri":"https://workspace-9001.cnb.run","uri":"https://workspace-9002.cnb.run"}`)
	request := httptest.NewRequest(http.MethodPost, "/api/account/cnb/register", duplicateBody)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-Reg-Token", rotated.Data.RegistrationToken)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	assert.Equal(t, http.StatusBadRequest, response.Code)
	assert.NotContains(t, response.Body.String(), "registration-token")
}

func itoa(value int) string { return strconv.Itoa(value) }

func TestAccountCNBRegisterRejectsMalformedBodiesAndStaleProofs(t *testing.T) {
	router, identity, token := accountManagementFixture(t)
	name, platform, kind := "same-org-one", "cnb", "apikey"
	credentials := map[string]common.RawMessage{"apiKey": common.RawMessage(`"synthetic-key-one"`)}
	_, err := model.CreateAccount(t.Context(), model.AccountInput{Name: &name, Platform: &platform, Type: &kind, Credentials: credentials, ExtraJSON: common.GetPointer(`{"org":"synthetic-org","repo":"synthetic-org/one"}`)})
	require.NoError(t, err)
	name = "same-org-two"
	_, err = model.CreateAccount(t.Context(), model.AccountInput{Name: &name, Platform: &platform, Type: &kind, Credentials: map[string]common.RawMessage{"apiKey": common.RawMessage(`"synthetic-key-two"`)}, ExtraJSON: common.GetPointer(`{"org":"synthetic-org-two","repo":"synthetic-org-two/two"}`)})
	require.NoError(t, err)
	for _, body := range []string{`{"uri":"https://workspace-9001.cnb.run","extra":true}`, `{"uri":"https://workspace-9001.cnb.run","uri":"https://workspace-9002.cnb.run"}`, `{}`, `[]`, `{"uri":"https://workspace-9001.cnb.run"} {}`} {
		request := httptest.NewRequest(http.MethodPost, "/api/account/cnb/register", strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("X-Reg-Token", strings.Repeat("x", 40))
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		assert.Equal(t, http.StatusBadRequest, response.Code)
	}
	for _, uri := range []string{"http://workspace-9001.cnb.run", "https://user@workspace-9001.cnb.run", "https://workspace-9001.cnb.run/", "https://workspace-9001.cnb.run?x=1", "https://workspace-9001.cnb.run#f", "https://127.0.0.1-9001.cnb.run", "https://workspace-65536.cnb.run"} {
		response := accountCNBCallbackRequest(router, strings.Repeat("x", 40), uri, "198.51.100.90:4567")
		assert.Equal(t, http.StatusBadRequest, response.Code, uri)
	}
	binding, err := common.Marshal(service.AccountManageContext{Action: "rotate-registration-token", IDs: []int{1}, ExpectedRevision: "0"})
	require.NoError(t, err)
	proof := issueSecurityEnrollmentProof(t, identity, service.VerificationOperation{Scope: service.VerificationScopeAccountManage, Context: binding}, "password")
	response := accountManagementRequest(t, router, http.MethodPost, "/api/account/cnb/orgs/1/rotate", token, proof, map[string]string{"expected_revision": "1"})
	assert.Equal(t, http.StatusForbidden, response.Code)
	assert.Contains(t, response.Body.String(), "SECURITY_PROOF_CONTEXT_MISMATCH")
	assert.NotContains(t, response.Body.String(), "registration_token")
	validProof := accountCNBRotationProof(t, identity, 1, "0")
	response = accountManagementRequest(t, router, http.MethodPost, "/api/account/cnb/orgs/1/rotate", token, validProof, map[string]string{"expected_revision": "0"})
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	staleProof := accountCNBRotationProof(t, identity, 1, "0")
	response = accountManagementRequest(t, router, http.MethodPost, "/api/account/cnb/orgs/1/rotate", token, staleProof, map[string]string{"expected_revision": "0"})
	assert.Equal(t, http.StatusConflict, response.Code, response.Body.String())
	assert.NotContains(t, response.Body.String(), "registration_token")
}

func TestAccountCNBManagementRequiresRootAndBindsRotationProofToRevision(t *testing.T) {
	router, identity, token := accountManagementFixture(t)
	account, err := model.CreateAccount(t.Context(), model.AccountInput{
		Name: common.GetPointer("management-cnb"), Platform: common.GetPointer("cnb"), Type: common.GetPointer("apikey"),
		Credentials: map[string]common.RawMessage{"apiKey": common.RawMessage(`"synthetic-workspace-key"`)},
		ExtraJSON:   common.GetPointer(`{"org":"synthetic-management-org","repo":"synthetic-management-org/repo"}`),
	})
	require.NoError(t, err)
	proof := accountCNBRotationProof(t, identity, account.Id, "0")
	response := accountManagementRequest(t, router, http.MethodPost, "/api/account/cnb/orgs/"+itoa(account.Id)+"/rotate", token, proof, map[string]string{"expected_revision": "0"})
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var envelope struct {
		Data struct {
			RegistrationToken string `json:"registration_token"`
			Revision          string `json:"revision"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &envelope))
	assert.True(t, model.ValidCNBRegistrationToken(envelope.Data.RegistrationToken))
	assert.Equal(t, "1", envelope.Data.Revision)
	row, err := model.GetAccount(t.Context(), account.Id)
	require.NoError(t, err)
	assert.NotContains(t, row.Credentials, envelope.Data.RegistrationToken)
	listing := accountManagementRequest(t, router, http.MethodGet, "/api/account/cnb/orgs", token, "", nil)
	require.Equal(t, http.StatusOK, listing.Code)
	assert.NotContains(t, listing.Body.String(), envelope.Data.RegistrationToken)
	assert.NotContains(t, listing.Body.String(), "synthetic-workspace-key")
	assert.Contains(t, listing.Body.String(), `"org":"synthetic-management-org"`)
}
