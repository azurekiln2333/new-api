package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/types"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

type CodexCredentialRefreshOptions struct {
	ResetCaches bool
	ExpectedKey *string
}

// ErrCodexCredentialSourceChanged means a refresh cannot replace the current credential.
var ErrCodexCredentialSourceChanged = errors.New("codex channel: credential source changed during refresh")

type CodexOAuthKey = types.CodexOAuthKey

func parseCodexOAuthKey(raw string) (*CodexOAuthKey, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, errors.New("codex channel: empty oauth key")
	}
	var key CodexOAuthKey
	if err := common.Unmarshal([]byte(raw), &key); err != nil {
		return nil, errors.New("codex channel: invalid oauth key json")
	}
	return &key, nil
}

// RefreshCodexCredential exchanges and copies a credential without loading or
// saving a channel. The caller keeps the original snapshot for guarded storage.
func RefreshCodexCredential(ctx context.Context, source *CodexOAuthKey, proxyURL string) (*CodexOAuthKey, error) {
	if source == nil {
		return nil, errors.New("codex channel: empty oauth key")
	}
	if strings.TrimSpace(source.RefreshToken) == "" {
		return nil, errors.New("codex channel: refresh_token is required to refresh credential")
	}
	client, err := getCodexOAuthHTTPClient(proxyURL)
	if err != nil {
		return nil, err
	}
	return refreshCodexCredential(ctx, client, codexOAuthTokenURL, source)
}

// RefreshCodexCredentialForChannel exchanges a credential through the channel's
// egress policy and channel proxy, loading no channel row.
func RefreshCodexCredentialForChannel(ctx context.Context, source *CodexOAuthKey, channelID int, settings dto.ChannelSettings) (*CodexOAuthKey, error) {
	if source == nil {
		return nil, errors.New("codex channel: empty oauth key")
	}
	if strings.TrimSpace(source.RefreshToken) == "" {
		return nil, errors.New("codex channel: refresh_token is required to refresh credential")
	}
	client, err := ChannelEgressClient(ctx, ChannelEgressRequest{ChannelID: channelID, Settings: settings, Purpose: ChannelEgressCredential})
	if err != nil {
		return nil, err
	}
	return refreshCodexCredential(ctx, client, codexOAuthTokenURL, source)
}

func refreshCodexCredential(ctx context.Context, client *http.Client, tokenURL string, source *CodexOAuthKey) (*CodexOAuthKey, error) {
	if source == nil {
		return nil, errors.New("codex channel: empty oauth key")
	}
	if strings.TrimSpace(source.RefreshToken) == "" {
		return nil, errors.New("codex channel: refresh_token is required to refresh credential")
	}
	res, err := refreshCodexOAuthToken(ctx, client, tokenURL, codexOAuthClientID, source.RefreshToken)
	if err != nil {
		return nil, err
	}
	refreshed := *source
	refreshed.AccessToken = res.AccessToken
	refreshed.RefreshToken = res.RefreshToken
	refreshed.LastRefresh = time.Now().Format(time.RFC3339)
	refreshed.Expired = res.ExpiresAt.Format(time.RFC3339)
	if strings.TrimSpace(refreshed.Type) == "" {
		refreshed.Type = "codex"
	}
	if strings.TrimSpace(refreshed.AccountID) == "" {
		if accountID, ok := ExtractCodexAccountIDFromJWT(refreshed.AccessToken); ok {
			refreshed.AccountID = accountID
		}
	}
	if strings.TrimSpace(refreshed.Email) == "" {
		if email, ok := ExtractEmailFromJWT(refreshed.AccessToken); ok {
			refreshed.Email = email
		}
	}
	return &refreshed, nil
}

func RefreshCodexChannelCredential(ctx context.Context, channelID int, opts CodexCredentialRefreshOptions) (*CodexOAuthKey, *model.Channel, error) {
	refreshCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	ch := &model.Channel{}
	if err := model.DB.WithContext(refreshCtx).Session(&gorm.Session{Logger: gormlogger.Discard}).First(ch, "id = ?", channelID).Error; err != nil {
		return nil, nil, err
	}
	if ch.Type != constant.ChannelTypeCodex {
		return nil, nil, fmt.Errorf("channel type is not Codex")
	}
	if ch.ChannelInfo.IsMultiKey {
		return nil, nil, errors.New("codex channel: credential refresh requires a single key")
	}
	if opts.ExpectedKey != nil && ch.Key != *opts.ExpectedKey {
		return nil, nil, ErrCodexCredentialSourceChanged
	}
	sourceKey := ch.Key

	oauthKey, err := parseCodexOAuthKey(strings.TrimSpace(sourceKey))
	if err != nil {
		return nil, nil, err
	}
	if strings.TrimSpace(oauthKey.RefreshToken) == "" {
		return nil, nil, errors.New("codex channel: refresh_token is required to refresh credential")
	}
	oauthKey, err = RefreshCodexCredentialForChannel(refreshCtx, oauthKey, ch.Id, ch.GetSetting())
	if err != nil {
		return nil, nil, err
	}

	encoded, err := common.Marshal(oauthKey)
	if err != nil {
		return nil, nil, err
	}

	_, err = model.MutateChannelKeyEntries(refreshCtx, ch.Id, 0, func(_ *gorm.DB, current *model.Channel, entries []model.ChannelKeyEntry) ([]model.ChannelKeyEntry, []model.ChannelKeyEntry, error) {
		// Compare in Go: SQL text equality may ignore case on MySQL.
		if current.Type != constant.ChannelTypeCodex || current.ChannelInfo.IsMultiKey || current.Key != sourceKey || len(entries) != 1 || entries[0].Key != sourceKey {
			return nil, nil, ErrCodexCredentialSourceChanged
		}
		entries[0].Key = string(encoded)
		entries[0].ConfigRevision++
		return entries, nil, nil
	})
	if err != nil {
		if errors.Is(err, ErrCodexCredentialSourceChanged) {
			return nil, nil, ErrCodexCredentialSourceChanged
		}
		if refreshCtx.Err() != nil {
			return nil, nil, refreshCtx.Err()
		}
		// Driver errors may contain the replacement credential.
		return nil, nil, errors.New("codex channel: failed to persist refreshed credential")
	}
	if opts.ResetCaches {
		model.InitChannelCache()
	}

	return oauthKey, ch, nil
}
