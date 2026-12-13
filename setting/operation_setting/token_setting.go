package operation_setting

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/config"
)

const PublicKeyUsageEnabledOptionKey = "token_setting.public_usage_enabled"

// ValidateTokenOption keeps the opt-in boolean strict at every option writer.
func ValidateTokenOption(key, value string) error {
	if key == PublicKeyUsageEnabledOptionKey && value != "true" && value != "false" {
		return common.NewMessage("Invalid parameters")
	}
	return nil
}

// TokenSetting 令牌相关配置
type TokenSetting struct {
	MaxUserTokens      int  `json:"max_user_tokens"` // 每用户最大令牌数量
	PublicUsageEnabled bool `json:"public_usage_enabled"`
}

// 默认配置
var tokenSetting = TokenSetting{
	MaxUserTokens: 1000, // 默认每用户最多 1000 个令牌
}

func init() {
	// 注册到全局配置管理器
	config.GlobalConfig.Register("token_setting", &tokenSetting)
}

// GetTokenSetting 获取令牌配置
func GetTokenSetting() *TokenSetting {
	return &tokenSetting
}

// GetMaxUserTokens 获取每用户最大令牌数量
func GetMaxUserTokens() int {
	return GetTokenSetting().MaxUserTokens
}
