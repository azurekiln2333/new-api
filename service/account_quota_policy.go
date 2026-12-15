package service

import (
	"time"

	"github.com/QuantumNous/new-api/model"
)

// EvaluateAccountQuotaPolicy evaluates normalized server observations without
// loading accounts, changing eligibility or reading the clock. Persistence uses
// the same domain evaluator so refresh and pure callers share exact semantics.
func EvaluateAccountQuotaPolicy(rules []model.AccountQuotaRule, observations []model.AccountQuotaObservation, paused bool, now time.Time) (state string, err error) {
	return model.EvaluateAccountQuotaPolicy(rules, observations, paused, now)
}
