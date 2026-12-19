package model

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestDBPoolLimitsScaleWithMachineResources(t *testing.T) {
	for _, tc := range []struct {
		name                             string
		cores                            int
		memory                           int64
		isLog                            bool
		wantOpen, wantIdle, wantLifetime int
	}{
		{"two-core-two-gig-main", 2, 2 << 30, false, 20, 8, 1800},
		{"two-core-two-gig-log", 2, 2 << 30, true, 4, 2, 1800},
		{"unreadable-falls-back", 0, 0, false, 20, 8, 1800},
		{"one-core-one-gig", 1, 1 << 30, false, 10, 4, 900},
		{"eight-core-sixteen-gig", 8, 16 << 30, false, 80, 32, 7200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			limits := DBConnectionPoolLimits(tc.cores, tc.memory, tc.isLog)
			assert.Equal(t, tc.wantOpen, limits.MaxOpen)
			assert.Equal(t, tc.wantIdle, limits.MaxIdle)
			assert.Equal(t, time.Duration(tc.wantLifetime)*time.Second, limits.Lifetime)
		})
	}
}

func TestDBPoolBudgetSharedAcrossMainAndLogPools(t *testing.T) {
	previousBudget := defaultDBPoolBudget
	t.Cleanup(func() { defaultDBPoolBudget = previousBudget })
	for _, name := range []string{"SQL_MAX_OPEN_CONNS", "SQL_MAX_IDLE_CONNS", "SQL_MAX_LIFETIME"} {
		t.Setenv(name, "")
	}
	resetDBPoolBudget()
	mainLimits := DBPoolLimitsFor(false, 2, 2<<30)
	logLimits := DBPoolLimitsFor(true, 2, 2<<30)
	assert.Equal(t, 20, mainLimits.MaxOpen, "a single main pool keeps the full 2C2G default")
	assert.Equal(t, 8, mainLimits.MaxIdle)
	assert.LessOrEqual(t, logLimits.MaxIdle, logLimits.MaxOpen)

	// 两个默认池同时存在时，主池被回调到“整机预算 - 日志池”，合计不超预算。
	mainLimits, rebalanced := rebalanceMainDBPool(2, 2<<30)
	assert.True(t, rebalanced)
	assert.Equal(t, 20, mainLimits.MaxOpen+logLimits.MaxOpen, "main + log pools share one machine budget")
	assert.LessOrEqual(t, mainLimits.MaxIdle, mainLimits.MaxOpen)

	// 先建日志池再建主库时同样收敛。
	resetDBPoolBudget()
	logFirst := DBPoolLimitsFor(true, 2, 2<<30)
	assert.Equal(t, 20, DBPoolLimitsFor(false, 2, 2<<30).MaxOpen)
	mainSecond, rebalancedSecond := rebalanceMainDBPool(2, 2<<30)
	assert.True(t, rebalancedSecond)
	assert.LessOrEqual(t, logFirst.MaxOpen+mainSecond.MaxOpen, 20)
	assert.GreaterOrEqual(t, mainSecond.MaxOpen, dbPoolMinimumMaxOpen)
}

func TestExplicitSQLMaxEnvironmentIsNotOverridden(t *testing.T) {
	previousBudget := defaultDBPoolBudget
	t.Cleanup(func() { defaultDBPoolBudget = previousBudget })
	for _, tc := range []struct {
		name                       string
		maxOpen, maxIdle, lifetime string
		wantOpen, wantIdle         int
		wantLifetime               time.Duration
	}{
		{"explicit-zero", "0", "0", "0", 0, 0, 0},
		{"explicit-values", "77", "9", "123", 77, 9, 123 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resetDBPoolBudget()
			t.Setenv("SQL_MAX_OPEN_CONNS", tc.maxOpen)
			t.Setenv("SQL_MAX_IDLE_CONNS", tc.maxIdle)
			t.Setenv("SQL_MAX_LIFETIME", tc.lifetime)
			limits := DBPoolLimitsFor(false, 2, 2<<30)
			assert.Equal(t, tc.wantOpen, limits.MaxOpen)
			assert.Equal(t, tc.wantIdle, limits.MaxIdle)
			assert.Equal(t, tc.wantLifetime, limits.Lifetime)
		})
	}
}
