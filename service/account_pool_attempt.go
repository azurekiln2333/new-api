package service

import (
	"errors"
	"strconv"
	"unicode"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
)

// RecordAccountPoolAttempt freezes the account used at the dispatch boundary,
// after binding, credential and admission revalidation. It never grants access
// or performs selection/refresh. Callers must not invoke it for mere candidates.
func RecordAccountPoolAttempt(c *gin.Context, info *relaycommon.RelayInfo, account *model.Account) error {
	if info == nil || info.ChannelMeta == nil {
		return errors.New("Account attempt is unavailable")
	}
	info.PoolAccount = relaycommon.AccountPoolAttempt{}
	if c == nil || c.Request == nil || c.Request.Context().Err() != nil || account == nil || account.Id <= 0 ||
		account.Credentials == "" || !accountPoolCredentialSupported(account) || account.DeletedAt.Valid ||
		info.ChannelId <= 0 || info.ChannelId != common.GetContextKeyInt(c, constant.ContextKeyChannelId) {
		return errors.New("Account attempt is unavailable")
	}
	allocation, selected := common.GetContextKeyType[model.ChannelAllocation](c, constant.ContextKeyChannelAllocation)
	if !selected || allocation.ChannelID != info.ChannelId || allocation.EntryID <= 0 || allocation.Revision <= 0 ||
		allocation.EntryID != info.ChannelKeyEntryID || allocation.Revision != info.ChannelKeyRevision {
		return errors.New("Account attempt is unavailable")
	}
	credentials, err := account.OpenCredentials()
	if err != nil {
		return errors.New("Account attempt is unavailable")
	}
	defer clearAccountCredentialValues(credentials)
	secrets := make([]string, 0, len(credentials))
	for _, value := range credentials {
		secrets = append(secrets, accountCredentialStrings(value)...)
	}
	name := common.MaskSensitiveInfo(redactAccountText(account.Name, secrets))
	// Account imports can carry display text from outside the gateway. Keep
	// control characters out of process/structured logs and bound the label.
	runes := []rune(name)
	for index, char := range runes {
		if unicode.IsControl(char) {
			runes[index] = ' '
		}
	}
	if len(runes) > 100 {
		runes = append(runes[:100], '…')
	}
	info.PoolAccount = relaycommon.AccountPoolAttempt{
		ID: strconv.Itoa(account.Id), Name: string(runes), ChannelID: info.ChannelId,
		KeyEntryID: allocation.EntryID, KeyRevision: allocation.Revision, RetryIndex: info.RetryIndex,
	}
	return nil
}
