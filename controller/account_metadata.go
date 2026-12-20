package controller

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func accountCredentialListQuery(c *gin.Context) (service.AccountCredentialQuery, bool) {
	values, err := url.ParseQuery(c.Request.URL.RawQuery)
	if err != nil {
		accountError(c, model.ErrAccountInvalid)
		return service.AccountCredentialQuery{}, false
	}
	query, err := service.ParseAccountCredentialQuery(values)
	if err != nil {
		accountError(c, err)
		return service.AccountCredentialQuery{}, false
	}
	return query, true
}

func accountCredentialErrors(failures []service.CPASourceFailure) []service.AccountCredentialError {
	result := make([]service.AccountCredentialError, 0, len(failures))
	for _, failure := range failures {
		_, code, class, message := cpaErrorInfo(failure.Err)
		result = append(result, service.AccountCredentialError{
			SourceID: failure.SourceID, SourceName: failure.SourceName, Code: code, ErrorClass: class, Message: message,
		})
	}
	return result
}

func ListAccountCredentials(c *gin.Context) {
	if !accountSession(c) {
		return
	}
	query, ok := accountCredentialListQuery(c)
	if !ok {
		return
	}
	rows, failures, err := service.LoadAccountCredentialRows(c.Request.Context(), query, service.DefaultCPAClient)
	if err != nil {
		if isCPAManagementError(err) {
			writeCPAError(c, err)
			return
		}
		accountError(c, err)
		return
	}
	result, err := service.QueryAccountCredentialRows(c.Request.Context(), rows, query)
	if err != nil {
		accountError(c, err)
		return
	}
	result.Errors = accountCredentialErrors(failures)
	common.ApiSuccess(c, result)
}

func ListAccountGroups(c *gin.Context) {
	if !accountSession(c) {
		return
	}
	values, err := url.ParseQuery(c.Request.URL.RawQuery)
	if err != nil || len(values) > 1 {
		accountError(c, model.ErrAccountInvalid)
		return
	}
	for key := range values {
		if key != "source" {
			accountError(c, model.ErrAccountInvalid)
			return
		}
	}
	query, err := service.ParseAccountCredentialQuery(values)
	if err != nil {
		accountError(c, err)
		return
	}
	query.Page, query.PageSize, query.Visibility, query.Pinned = 1, 100, "all", nil
	rows, failures, err := service.LoadAccountCredentialRows(c.Request.Context(), query, service.DefaultCPAClient)
	if err != nil {
		if isCPAManagementError(err) {
			writeCPAError(c, err)
			return
		}
		accountError(c, err)
		return
	}
	counts := make(map[string]int)
	for _, row := range rows {
		if row.GroupName != "" {
			counts[row.GroupName]++
		}
	}
	groups := make([]service.AccountCredentialGroup, 0, len(counts))
	for name, count := range counts {
		groups = append(groups, service.AccountCredentialGroup{Name: name, Count: count})
	}
	slices.SortFunc(groups, func(left, right service.AccountCredentialGroup) int { return strings.Compare(left.Name, right.Name) })
	common.ApiSuccess(c, gin.H{"items": groups, "errors": accountCredentialErrors(failures)})
}

func PatchAccountCredentialsMetadata(c *gin.Context) {
	if !accountSession(c) {
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 64<<10)
	raw, err := io.ReadAll(c.Request.Body)
	if err != nil {
		accountError(c, model.ErrAccountInvalid)
		return
	}
	patch, err := model.ParseAccountMetadataPatch(raw)
	clear(raw)
	if err != nil {
		accountError(c, model.ErrAccountInvalid)
		return
	}
	availableCPA := make(map[model.AccountMetadataIdentity]string)
	sourceIDs := make([]int, 0)
	for _, identity := range patch.Items {
		if identity.Kind == "cpa" {
			sourceIDs = append(sourceIDs, identity.SourceID)
		}
	}
	slices.Sort(sourceIDs)
	for _, sourceID := range slices.Compact(sourceIDs) {
		before, err := model.GetCPASource(c.Request.Context(), sourceID)
		if err != nil {
			writeCPAError(c, err)
			return
		}
		listed, err := service.DefaultCPAClient.ListSourceCredentialsFresh(c.Request.Context(), sourceID)
		if err != nil {
			writeCPAError(c, err)
			return
		}
		after, err := model.GetCPASource(c.Request.Context(), sourceID)
		if err != nil {
			writeCPAError(c, err)
			return
		}
		if before.Revision != after.Revision {
			accountError(c, model.ErrAccountConflict)
			return
		}
		for _, credential := range listed.Items {
			availableCPA[model.AccountMetadataIdentity{Kind: "cpa", SourceID: sourceID, AuthIndex: credential.AuthIndex}] = after.Revision
		}
	}
	for _, identity := range patch.Items {
		if identity.Kind == "cpa" {
			if _, found := availableCPA[identity]; !found {
				accountError(c, model.ErrAccountMetadataNotFound)
				return
			}
		}
	}
	kinds := make([]string, 0, 2)
	for _, identity := range patch.Items {
		if !slices.Contains(kinds, identity.Kind) {
			kinds = append(kinds, identity.Kind)
		}
	}
	slices.Sort(kinds)
	draft := buildAuditDraft(snapshotAuditActor(c), "account.metadata.patch", map[string]any{
		"source_kinds": kinds, "target_count": len(patch.Items),
	})
	identity, ok := middleware.GetSessionAuthIdentity(c)
	if !ok {
		writeCPAError(c, model.ErrUserSessionInactive)
		return
	}
	updated, err := model.PatchAccountMetadata(c.Request.Context(), patch, availableCPA, model.AccountMetadataAuthorization{Identity: identity, Audit: draft})
	if err != nil {
		if errors.Is(err, model.ErrUserSessionInactive) {
			writeCPAError(c, err)
			return
		}
		accountError(c, err)
		return
	}
	markAuditLogged(c)
	common.ApiSuccess(c, gin.H{"updated": updated, "items": patch.Items})
}

func isCPAManagementError(err error) bool {
	for _, candidate := range []error{
		model.ErrCPASourceNotFound, model.ErrCPASourceDisabled, model.ErrCPASettingsChanged,
		model.ErrCPANotConfigured, model.ErrCPAAuthFailed, model.ErrCPAUncertain, model.ErrCPABusy,
		model.ErrCPAStorage, model.ErrCPASettingsInvalid, service.ErrCPAResponse, service.ErrCPANetwork,
		service.ErrCPATimeout, service.ErrCPARateLimited, service.ErrCPACredentialNotFound,
		service.ErrCPAUsageUnsupported, service.ErrCPAUsageAuth, context.Canceled, context.DeadlineExceeded,
	} {
		if errors.Is(err, candidate) {
			return true
		}
	}
	return false
}
