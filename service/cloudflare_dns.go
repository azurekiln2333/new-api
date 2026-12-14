package service

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

const InstanceDNSTaskType = "instance_dns"

var errCloudflare = errors.New("Cloudflare DNS operation failed")
var dnsLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

type InstanceDNSInput struct {
	model.InstanceDNSSettings
	Token  *string `json:"token"`
	Unbind bool    `json:"unbind"`
}

func (input InstanceDNSInput) Settings() (model.InstanceDNSSettings, error) {
	s := input.InstanceDNSSettings
	s.TokenConfigured = false
	if input.Unbind {
		if input.Token != nil || s.Enabled {
			return s, errCloudflare
		}
		return model.InstanceDNSSettings{Revision: s.Revision}, nil
	}
	s.RecordName = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(s.RecordName), "."))
	if len(s.RecordName) > 253 || !strings.Contains(s.RecordName, ".") || net.ParseIP(s.RecordName) != nil || len(s.ZoneID) != 32 {
		return s, errCloudflare
	}
	if _, err := hex.DecodeString(s.ZoneID); err != nil {
		return s, errCloudflare
	}
	for label := range strings.SplitSeq(s.RecordName, ".") {
		if !dnsLabel.MatchString(label) {
			return s, errCloudflare
		}
	}
	if s.TraceURL == "" {
		s.TraceURL = model.DefaultTraceURL
	}
	u, err := url.Parse(s.TraceURL)
	if err != nil || len(s.TraceURL) > 2048 || u.Scheme != "https" || u.User != nil || u.Fragment != "" || u.Hostname() == "" || (net.ParseIP(u.Hostname()) != nil && !publicIPv4(u.Hostname())) {
		return s, errCloudflare
	}
	switch s.ProbeMode {
	case "", "origin_ca":
		s.ProbeMode = "origin_ca"
		s.Port = 443
	case "public":
		s.Port = 443
	case "direct":
		if s.Port < 1 || s.Port > 65535 {
			return s, errCloudflare
		}
	default:
		return s, errCloudflare
	}
	if input.Token != nil {
		token := *input.Token
		if len(token) == 0 || len(token) > 2048 || strings.IndexFunc(token, func(r rune) bool { return r <= 32 || r >= 127 }) >= 0 {
			return s, errCloudflare
		}
		s.SealedToken, err = common.SealSecret([]byte(token), model.CloudflareTokenPurpose)
		if err != nil {
			return s, errCloudflare
		}
	}
	return s, nil
}

type cloudflareRecord struct {
	ID      string `json:"id,omitempty"`
	Type    string `json:"type"`
	Name    string `json:"name"`
	Content string `json:"content"`
	Proxied bool   `json:"proxied"`
	TTL     int    `json:"ttl"`
	Comment string `json:"comment"`
}

type cloudflareDNS struct {
	settings   model.InstanceDNSSettings
	client     *http.Client
	retryAfter int64
}

func newCloudflareDNS(s model.InstanceDNSSettings) *cloudflareDNS {
	return &cloudflareDNS{settings: s, client: &http.Client{Timeout: 6 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

// Do not forward Cloudflare errors or response bodies to tasks, logs or the UI.
func (cf *cloudflareDNS) request(ctx context.Context, method, suffix string, body []byte, out any) error {
	if cf.retryAfter > time.Now().Unix() {
		return errCloudflare
	}
	token, err := common.OpenSecret(cf.settings.SealedToken, model.CloudflareTokenPurpose)
	if err != nil || len(token) == 0 {
		return errCloudflare
	}
	defer clear(token)
	endpoint := "https://api.cloudflare.com/client/v4/zones/" + cf.settings.ZoneID + "/dns_records" + suffix
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(body))
	if err != nil {
		return errCloudflare
	}
	req.Header.Set("Authorization", "Bearer "+string(token))
	req.Header.Set("Content-Type", "application/json")
	resp, err := cf.client.Do(req)
	if err != nil {
		return errCloudflare
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusTooManyRequests {
		after := resp.Header.Get("Retry-After")
		cf.retryAfter = time.Now().Unix() + 60
		if seconds, err := strconv.ParseInt(after, 10, 32); err == nil && seconds > 0 {
			cf.retryAfter = time.Now().Unix() + seconds
		} else if date, err := http.ParseTime(after); err == nil {
			cf.retryAfter = date.Unix()
		}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return errCloudflare
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20+1))
	if err != nil || len(data) > 1<<20 || common.Unmarshal(data, out) != nil {
		return errCloudflare
	}
	return nil
}

func (cf *cloudflareDNS) records(ctx context.Context) (map[string]cloudflareRecord, error) {
	records := map[string]cloudflareRecord{}
	total := -1
	for page := 1; page <= 100; page++ {
		var reply struct {
			Success bool               `json:"success"`
			Result  []cloudflareRecord `json:"result"`
			Info    struct {
				Page  int  `json:"page"`
				Count int  `json:"count"`
				Total *int `json:"total_count"`
				Pages int  `json:"total_pages"`
			} `json:"result_info"`
		}
		query := "?type=A&name.exact=" + url.QueryEscape(cf.settings.RecordName) + "&per_page=100&page=" + strconv.Itoa(page)
		if err := cf.request(ctx, http.MethodGet, query, nil, &reply); err != nil || !reply.Success || reply.Result == nil || reply.Info.Page != page || reply.Info.Total == nil || reply.Info.Count != len(reply.Result) {
			return nil, errCloudflare
		}
		if page == 1 {
			total = *reply.Info.Total
		}
		if *reply.Info.Total != total {
			return nil, errCloudflare
		}
		for _, record := range reply.Result {
			if record.ID == "" || record.Type != "A" || record.Name != cf.settings.RecordName || records[record.ID].ID != "" {
				return nil, errCloudflare
			}
			records[record.ID] = record
		}
		if page >= reply.Info.Pages {
			if len(records) != total {
				return nil, errCloudflare
			}
			return records, nil
		}
	}
	return nil, errCloudflare
}

func CheckInstanceDNS(ctx context.Context, s model.InstanceDNSSettings) error {
	current, err := model.ReadInstanceDNS(ctx)
	if err != nil || current.Revision != s.Revision {
		return errCloudflare
	}
	if s.SealedToken == "" {
		if s.ZoneID != current.ZoneID || s.RecordName != current.RecordName {
			return errCloudflare
		}
		s.SealedToken = current.SealedToken
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	_, err = newCloudflareDNS(s).records(ctx)
	return err
}
