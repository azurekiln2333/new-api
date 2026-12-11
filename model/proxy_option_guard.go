package model

import (
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
)

var proxyMihomoOptionKeys = []string{
	"proxy.mihomo_controller_url", "proxy.mihomo_secret", "proxy.mihomo_listen_host", "proxy.mihomo_port_base", proxyMihomoStateKey,
}

// IsProxyMihomoOption is the cheap namespace guard. Database-equivalent aliases
// are checked independently at the write boundary using the real key collation.
func IsProxyMihomoOption(key string) bool {
	key = strings.ToLower(strings.TrimSpace(key))
	return strings.HasPrefix(key, "proxy.mihomo_") || strings.HasPrefix(key, "internal.proxy_mihomo.")
}

func rejectProxyMihomoOption(tx *gorm.DB, key string) error {
	if IsProxyMihomoOption(key) {
		return ErrProxyInvalid
	}
	if tx == nil || tx.Dialector.Name() != "mysql" {
		return nil
	}
	tx = tx.Session(&gorm.Session{Logger: logger.Discard})
	statement := &gorm.Statement{DB: tx}
	if statement.Parse(&Option{}) != nil {
		return ErrProxyStorage
	}
	var metadata struct {
		Charset   string
		Collation string
	}
	if tx.Raw(`SELECT CHARACTER_SET_NAME AS charset, COLLATION_NAME AS collation
FROM information_schema.COLUMNS
WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? AND COLUMN_NAME = 'key'`, statement.Table).Scan(&metadata).Error != nil ||
		metadata.Charset == "" || metadata.Collation == "" {
		return ErrProxyStorage
	}
	// The only interpolated identifiers come from engine metadata and must be
	// plain SQL identifiers. Every candidate and canonical key remains bound.
	for _, identifier := range []string{metadata.Charset, metadata.Collation} {
		for _, character := range identifier {
			if character != '_' && (character < 'a' || character > 'z') && (character < 'A' || character > 'Z') && (character < '0' || character > '9') {
				return ErrProxyStorage
			}
		}
	}
	comparisons := make([]string, 0, len(proxyMihomoOptionKeys))
	arguments := make([]any, 0, len(proxyMihomoOptionKeys)*2)
	for _, canonical := range proxyMihomoOptionKeys {
		comparisons = append(comparisons, "CONVERT(? USING "+metadata.Charset+") COLLATE "+metadata.Collation+" = CONVERT(? USING "+metadata.Charset+") COLLATE "+metadata.Collation)
		arguments = append(arguments, key, canonical)
	}
	var matches bool
	if tx.Raw("SELECT ("+strings.Join(comparisons, " OR ")+")", arguments...).Scan(&matches).Error != nil {
		return ErrProxyStorage
	}
	if matches {
		return ErrProxyInvalid
	}
	return nil
}

// Existing callers own the surrounding transaction. The real row write lock
// plus the collation check covers both missing and existing canonical rows,
// without creating reserved placeholder options or normalizing unrelated keys.
func writeNonProxyMihomoOption(tx *gorm.DB, option Option) error {
	if err := rejectProxyMihomoOption(tx, option.Key); err != nil {
		return err
	}
	return tx.Session(&gorm.Session{Logger: logger.Discard}).Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "key"}}, DoUpdates: clause.AssignmentColumns([]string{"value"})}).Create(&option).Error
}
