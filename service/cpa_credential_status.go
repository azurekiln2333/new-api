package service

import (
	"context"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

// PatchCPACredentialStatus flips one credential's disabled flag through CPA's
// PATCH /v0/management/auth-files/status endpoint. CPA requires the auth file's
// name, so it is read from the same source's /auth-files listing. The caller
// supplies a prevalidated auth index; no raw management responses reach the UI.
func (client *CPAClient) PatchCPACredentialStatus(ctx context.Context, sourceID int, authIndex string, disabled bool) error {
	view, err := model.CheckCPASourceRequest(ctx, sourceID, client.database())
	if err != nil {
		return err
	}
	var requestedName string
	listErr := client.dispatch(ctx, sourceID, view.Revision, false, "/auth-files", "", nil, func(body []byte, managementKey string, _ http.Header) (bool, error) {
		var payload struct {
			Files []struct {
				AuthIndex string `json:"auth_index"`
				Name      string `json:"name"`
			} `json:"files"`
		}
		if common.Unmarshal(body, &payload) != nil || payload.Files == nil || len(payload.Files) > 2000 {
			return false, ErrCPAResponse
		}
		for _, file := range payload.Files {
			if file.AuthIndex == authIndex {
				if file.Name == "" || len(file.Name) > 512 || strings.Contains(file.Name, managementKey) {
					return true, ErrCPAResponse
				}
				requestedName = file.Name
				return true, nil
			}
		}
		return true, ErrCPACredentialNotFound
	})
	if listErr != nil {
		return listErr
	}
	payload := struct {
		Name      string `json:"name"`
		AuthIndex string `json:"auth_index"`
		Disabled  bool   `json:"disabled"`
	}{Name: requestedName, AuthIndex: authIndex, Disabled: disabled}
	return client.dispatch(ctx, sourceID, view.Revision, false, "/auth-files/status", http.MethodPatch, payload, func(body []byte, _ string, _ http.Header) (bool, error) {
		var response struct {
			Status string `json:"status"`
		}
		if common.Unmarshal(body, &response) != nil || response.Status != "ok" {
			return true, ErrCPAResponse
		}
		return true, nil
	}, cpaDispatchPolicy{notFound: ErrCPACredentialNotFound})
}
