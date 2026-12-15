package model

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// securityAuditAnomalyBaseline is the previous row-by-row implementation of
// GetSecurityAuditAnomalies, kept verbatim as the reference the indexed query
// must keep matching on the same stored data.
func securityAuditAnomalyBaseline(ctx context.Context, options SecurityAuditAnomalyOptions) (SecurityAuditAnomalies, error) {
	result := SecurityAuditAnomalies{GeneratedAt: options.Now, Items: []SecurityAuditAnomaly{}}
	if LOG_DB == nil {
		return result, ErrSecurityAuditQuery
	}
	start := options.Now - SecurityAuditAnomalyWindowSeconds
	visible := func() *gorm.DB {
		return securityAuditBusinessQuery(ctx, options.ViewerRole)
	}
	loginAnomalies, err := securityAuditNewIPLogins(ctx, visible, start)
	if err != nil {
		return result, err
	}
	result.Items = append(result.Items, loginAnomalies...)
	tokenAnomalies, err := securityAuditTokenNewIPs(ctx, visible, start)
	if err != nil {
		return result, err
	}
	result.Items = append(result.Items, tokenAnomalies...)
	forbidden, err := securityAuditForbiddenBursts(ctx, visible, start)
	if err != nil {
		return result, err
	}
	result.Items = append(result.Items, forbidden...)
	rejected, err := securityAuditRequestErrorBursts(ctx, options.ViewerRole, start, options.Now)
	if err != nil {
		return result, err
	}
	result.Items = append(result.Items, rejected...)
	return result, nil
}
