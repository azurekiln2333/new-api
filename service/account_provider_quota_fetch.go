package service

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

// fetchProviderQuota reads only fixed provider-owned HTTPS destinations. Neither
// the imported workspace endpoint nor an auth.domain value becomes a URL.
func (fetcher AccountUsageFetcher) fetchProviderQuota(ctx context.Context, account *model.Account, credentials map[string]common.RawMessage, snapshot *AccountUsageSnapshot) {
	callContext, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if account.ExpiresAt > 0 && account.ExpiresAt <= snapshot.FetchedAt {
		*snapshot = *accountUsageFailure("auth", snapshot.FetchedAt)
		return
	}
	client := fetcher.providerClient
	if client == nil {
		client = accountUsageHTTPClient()
	}
	bounded := *client
	bounded.Timeout, bounded.Jar = 15*time.Second, nil
	bounded.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if account.Platform == "cnb" {
		workspace, token, err := accountCNBWorkspace(credentials)
		if err != nil || !accountQuotaHeaderValue(token, false) {
			*snapshot = *accountUsageFailure("auth", snapshot.FetchedAt)
			return
		}
		type chargeResult struct {
			resource string
			body     []byte
			class    string
		}
		results := make(chan chargeResult, 2)
		// Both independent resources share one deadline. Join both results so
		// all response buffers are owned and cleared before returning.
		for _, resource := range []string{"quota", "volume"} {
			go func() {
				request, err := http.NewRequestWithContext(callContext, http.MethodGet, "https://api.cnb.cool/"+workspace.Org+"/-/charge/"+resource, nil)
				if err != nil {
					results <- chargeResult{resource: resource, class: "network"}
					return
				}
				request.Header.Set("Authorization", "Bearer "+token)
				request.Header.Set("Accept", "application/json")
				body, class := fetchAccountQuotaBody(&bounded, request, accountQuotaBodyLimit)
				results <- chargeResult{resource: resource, body: body, class: class}
			}()
		}
		var quota, volume []byte
		quotaFailure, volumeFailure := "", ""
		for range 2 {
			result := <-results
			if result.resource == "quota" {
				quota, quotaFailure = result.body, result.class
			} else {
				volume, volumeFailure = result.body, result.class
			}
		}
		failure := quotaFailure
		if failure == "" {
			failure = volumeFailure
		}
		defer clear(quota)
		defer clear(volume)
		if failure != "" {
			*snapshot = *accountUsageFailure(failure, snapshot.FetchedAt)
			return
		}
		parsed, err := ParseCNBAccountUsage(quota, volume, snapshot.FetchedAt)
		if err != nil {
			*snapshot = *accountUsageFailure("response", snapshot.FetchedAt)
			return
		}
		*snapshot = *parsed
		return
	}

	auth := accountQuotaObject(credentials["auth"])
	profile, err := AccountCodeBuddyProfile(auth)
	if err != nil {
		*snapshot = *accountUsageFailure("auth", snapshot.FetchedAt)
		return
	}
	hosts := map[string]string{
		"cn-cli": "https://www.codebuddy.cn", "cn-work": "https://www.workbuddy.cn",
		"intl-cli": "https://www.codebuddy.ai", "intl-work": "https://www.workbuddy.ai",
	}
	host := hosts[profile]
	if host == "" || (account.Platform == "workbuddy") != strings.HasSuffix(profile, "-work") {
		*snapshot = *accountUsageFailure("auth", snapshot.FetchedAt)
		return
	}
	token := accountCredentialText(auth, "accessToken", "access_token", "token")
	if !accountQuotaHeaderValue(token, false) {
		*snapshot = *accountUsageFailure("auth", snapshot.FetchedAt)
		return
	}
	if raw, present := auth["expiresAt"]; present && !bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		// Native .info expiry is milliseconds, even for historical small values.
		value, parseErr := accountQuotaRational(raw)
		if parseErr != nil || value == nil || common.GetJsonType(raw) != "number" {
			*snapshot = *accountUsageFailure("auth", snapshot.FetchedAt)
			return
		}
		seconds := accountQuotaAmount(value, 1000)
		if seconds == nil || *seconds > accountQuotaMaxUnix || *seconds <= float64(snapshot.FetchedAt) {
			*snapshot = *accountUsageFailure("auth", snapshot.FetchedAt)
			return
		}
	}
	identity := accountQuotaObject(credentials["account"])
	if len(identity) == 0 {
		var accounts []map[string]common.RawMessage
		if common.Unmarshal(credentials["accounts"], &accounts) == nil && len(accounts) > 0 {
			identity = accounts[0]
		}
	}
	uid, err := accountCodeBuddyUID(identity)
	if err != nil {
		*snapshot = *accountUsageFailure("auth", snapshot.FetchedAt)
		return
	}
	for _, key := range []string{"enterpriseId", "enterprise_id", "type"} {
		if raw, present := identity[key]; present && !bytes.Equal(bytes.TrimSpace(raw), []byte("null")) && common.GetJsonType(raw) != "string" {
			*snapshot = *accountUsageFailure("auth", snapshot.FetchedAt)
			return
		}
	}
	enterpriseID := strings.TrimSpace(accountCredentialText(identity, "enterpriseId", "enterprise_id"))
	if left, right := strings.TrimSpace(accountCredentialText(identity, "enterpriseId")), strings.TrimSpace(accountCredentialText(identity, "enterprise_id")); left != "" && right != "" && left != right {
		*snapshot = *accountUsageFailure("auth", snapshot.FetchedAt)
		return
	}
	if !accountQuotaHeaderValue(uid, false) || !accountQuotaHeaderValue(enterpriseID, true) {
		*snapshot = *accountUsageFailure("auth", snapshot.FetchedAt)
		return
	}
	accountType := strings.ToLower(strings.TrimSpace(accountCredentialText(identity, "type")))
	if enterpriseID == "" && (accountType == "ultimate" || accountType == "exclusive") {
		// An unresolved tenant never queries the unrelated personal endpoint.
		*snapshot = *accountUsageFailure("auth", snapshot.FetchedAt)
		return
	}
	path := "/v2/billing/meter/get-user-resource"
	if enterpriseID != "" {
		path = "/v2/billing/meter/get-enterprise-user-usage"
	}
	buckets := []AccountQuotaBucket{}
	occurrences := map[string]int{}
	budget, partial := accountQuotaBodyLimit, false
	for pageNumber := 1; pageNumber <= 20; pageNumber++ {
		body := []byte(`{}`)
		if enterpriseID == "" {
			at := time.Unix(snapshot.FetchedAt, 0).UTC()
			body, err = common.Marshal(struct {
				PageNumber  int    `json:"PageNumber"`
				PageSize    int    `json:"PageSize"`
				ProductCode string `json:"ProductCode"`
				Status      []int  `json:"Status"`
				Begin       string `json:"PackageEndTimeRangeBegin"`
				End         string `json:"PackageEndTimeRangeEnd"`
			}{pageNumber, 100, "p_tcaca", []int{0, 3}, at.Format("2006-01-02 15:04:05"), at.AddDate(101, 0, 0).Format("2006-01-02 15:04:05")})
			if err != nil {
				*snapshot = *accountUsageFailure("response", snapshot.FetchedAt)
				return
			}
		}
		request, err := http.NewRequestWithContext(callContext, http.MethodPost, host+path, bytes.NewReader(body))
		if err != nil {
			*snapshot = *accountUsageFailure("network", snapshot.FetchedAt)
			return
		}
		request.Header.Set("Authorization", "Bearer "+token)
		request.Header.Set("Accept", "application/json, text/plain, */*")
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("X-Client-Platform", "web")
		request.Header.Set("X-Product", "SaaS")
		request.Header.Set("X-Requested-With", "XMLHttpRequest")
		request.Header.Set("X-Domain", strings.TrimPrefix(host, "https://"))
		request.Header.Set("X-User-ID", uid)
		request.Header.Set("X-Enterprise-ID", enterpriseID)
		request.Header.Set("X-Tenant-ID", enterpriseID)
		request.Header.Set("Origin", host)
		request.Header.Set("Referer", host+"/profile/plans-usage")
		request.Header.Set("User-Agent", "Mozilla/5.0")
		response, class := fetchAccountQuotaBody(&bounded, request, budget)
		if class != "" {
			*snapshot = *accountUsageFailure(class, snapshot.FetchedAt)
			return
		}
		budget -= len(response)
		page, parseErr := parseCodeBuddyQuotaPage(response, snapshot.FetchedAt, profile, occurrences)
		clear(response)
		if parseErr != nil {
			*snapshot = *accountUsageFailure("response", snapshot.FetchedAt)
			return
		}
		if !page.paged {
			if pageNumber != 1 {
				*snapshot = *accountUsageFailure("response", snapshot.FetchedAt)
				return
			}
			*snapshot = *page.snapshot
			return
		}
		if page.rows > 0 || pageNumber == 1 {
			for _, bucket := range page.snapshot.QuotaBuckets {
				if len(buckets) == accountQuotaBucketLimit {
					partial = true
					break
				}
				buckets = append(buckets, bucket)
			}
		}
		if page.rows < 100 || len(buckets) == accountQuotaBucketLimit {
			partial = partial || page.rows >= 100
			break
		}
		if pageNumber == 20 {
			partial = true
		}
	}
	if partial {
		for i := range buckets {
			buckets[i].State = "partial"
		}
	}
	if len(buckets) == 0 {
		*snapshot = *accountUsageFailure("response", snapshot.FetchedAt)
		return
	}
	snapshot.QuotaBuckets = buckets
}

func fetchAccountQuotaBody(client *http.Client, request *http.Request, limit int) ([]byte, string) {
	if limit <= 0 {
		return nil, "response"
	}
	response, err := client.Do(request)
	if err != nil {
		var timeout net.Error
		if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &timeout) && timeout.Timeout() {
			return nil, "timeout"
		}
		return nil, "network"
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, "auth"
	case http.StatusTooManyRequests:
		return nil, "rate_limit"
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, "upstream"
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, int64(limit)+1))
	if err != nil {
		clear(body)
		var timeout net.Error
		if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &timeout) && timeout.Timeout() {
			return nil, "timeout"
		}
		return nil, "network"
	}
	if len(body) > limit {
		clear(body)
		return nil, "response"
	}
	return body, ""
}
