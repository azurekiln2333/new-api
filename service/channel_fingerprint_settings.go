package service

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting"
)

// SetChannelFingerprintSettingsJSON publishes the stored root scheduling
// document for readers that cannot touch the option map directly.
func SetChannelFingerprintSettingsJSON(value string) {
	common.OptionMapRWMutex.Lock()
	defer common.OptionMapRWMutex.Unlock()
	common.OptionMap[setting.ChannelFingerprintOptionKey] = value
}

// ChannelFingerprintSettingsJSON reads the current scheduling document. An
// unset value parses to the documented defaults, which keep scheduling off.
func ChannelFingerprintSettingsJSON() string {
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()
	return common.OptionMap[setting.ChannelFingerprintOptionKey]
}
