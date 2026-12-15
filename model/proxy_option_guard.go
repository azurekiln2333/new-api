package model

import (
	"strings"

	"github.com/QuantumNous/new-api/common"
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

func proxyMihomoOptionKeyCollation(tx *gorm.DB) (string, string, error) {
	if tx == nil {
		return "", "", ErrProxyStorage
	}
	tx = tx.Session(&gorm.Session{Logger: logger.Discard})
	statement := &gorm.Statement{DB: tx}
	if statement.Parse(&Option{}) != nil {
		return "", "", ErrProxyStorage
	}
	var metadata struct {
		Charset   string
		Collation string
	}
	if tx.Raw(`SELECT CHARACTER_SET_NAME AS charset, COLLATION_NAME AS collation
FROM information_schema.COLUMNS
WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? AND COLUMN_NAME = 'key'`, statement.Table).Scan(&metadata).Error != nil ||
		metadata.Charset == "" || metadata.Collation == "" {
		return "", "", ErrProxyStorage
	}
	// The only interpolated identifiers come from engine metadata and must be
	// plain SQL identifiers. Every candidate and canonical key remains bound.
	for _, identifier := range []string{metadata.Charset, metadata.Collation} {
		for _, character := range identifier {
			if character != '_' && (character < 'a' || character > 'z') && (character < 'A' || character > 'Z') && (character < '0' || character > '9') {
				return "", "", ErrProxyStorage
			}
		}
	}
	return metadata.Charset, metadata.Collation, nil
}

// proxyMihomoOptionKeysFor returns protected keys from the supplied snapshot.
// MySQL's actual options.key collation decides aliases; unrelated Unicode keys
// stay ordinary options, and no guessed Unicode normalization is applied.
func proxyMihomoOptionKeysFor(tx *gorm.DB, keys []string) (map[string]struct{}, error) {
	private := make(map[string]struct{})
	candidates := make([]string, 0, len(keys))
	seen := make(map[string]struct{}, len(keys))
	for _, key := range keys {
		if IsProxyMihomoOption(key) {
			private[key] = struct{}{}
			continue
		}
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		candidates = append(candidates, key)
	}
	if len(candidates) == 0 || tx == nil || tx.Dialector.Name() != "mysql" {
		if tx == nil && common.UsingMainDatabase(common.DatabaseTypeMySQL) {
			return nil, ErrProxyStorage
		}
		return private, nil
	}
	charset, collation, err := proxyMihomoOptionKeyCollation(tx)
	if err != nil {
		return nil, err
	}
	const candidateBatchSize = 512
	for start := 0; start < len(candidates); start += candidateBatchSize {
		batch := candidates[start:min(start+candidateBatchSize, len(candidates))]
		selects := make([]string, len(batch))
		arguments := make([]any, 0, len(batch)+len(proxyMihomoOptionKeys)*2)
		for i, key := range batch {
			if i == 0 {
				selects[i] = "SELECT ? AS candidate_key"
			} else {
				selects[i] = "SELECT ?"
			}
			arguments = append(arguments, key)
		}
		comparisons := make([]string, 0, len(proxyMihomoOptionKeys))
		for _, canonical := range proxyMihomoOptionKeys {
			comparisons = append(comparisons, "CONVERT(candidate_key USING "+charset+") COLLATE "+collation+" = CONVERT(? USING "+charset+") COLLATE "+collation)
			arguments = append(arguments, canonical)
		}
		var aliases []string
		query := "SELECT candidate_key FROM (" + strings.Join(selects, " UNION ALL ") + ") AS candidates WHERE (" + strings.Join(comparisons, " OR ") + ")"
		if tx.Session(&gorm.Session{Logger: logger.Discard}).Raw(query, arguments...).Scan(&aliases).Error != nil {
			return nil, ErrProxyStorage
		}
		for _, alias := range aliases {
			private[alias] = struct{}{}
		}
	}
	return private, nil
}

// FilterProxyMihomoOptions returns a detached public projection for settings
// reads. The consumer must fail closed if actual-collation classification fails.
func FilterProxyMihomoOptions(values map[string]string) (map[string]string, error) {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	private, err := proxyMihomoOptionKeysFor(DB, keys)
	if err != nil {
		return nil, err
	}
	public := make(map[string]string, len(values)-len(private))
	for key, value := range values {
		if _, excluded := private[key]; !excluded {
			public[key] = value
		}
	}
	return public, nil
}

func rejectProxyMihomoOption(tx *gorm.DB, key string) error {
	if IsProxyMihomoOption(key) {
		return ErrProxyInvalid
	}
	if tx == nil || tx.Dialector.Name() != "mysql" {
		return nil
	}
	charset, collation, err := proxyMihomoOptionKeyCollation(tx)
	if err != nil {
		return err
	}
	comparisons := make([]string, 0, len(proxyMihomoOptionKeys))
	arguments := make([]any, 0, len(proxyMihomoOptionKeys)*2)
	for _, canonical := range proxyMihomoOptionKeys {
		comparisons = append(comparisons, "CONVERT(? USING "+charset+") COLLATE "+collation+" = CONVERT(? USING "+charset+") COLLATE "+collation)
		arguments = append(arguments, key, canonical)
	}
	var matches bool
	if tx.Session(&gorm.Session{Logger: logger.Discard}).Raw("SELECT ("+strings.Join(comparisons, " OR ")+")", arguments...).Scan(&matches).Error != nil {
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
