package model

import (
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// R91：小机器（2C2G）的连接池默认值。默认值按可读到的机器规格缩放，读不到时
// 退回 2C2G 的保守起点：单池 MaxOpen 20、MaxIdle 8、Lifetime 1800s。主库与独立
// 日志库共用同一份总预算，按 2:1 分摊并计入已建立的池。显式设置的
// SQL_MAX_OPEN_CONNS / SQL_MAX_IDLE_CONNS / SQL_MAX_LIFETIME（含 0）原样生效，
// 不参与缩放，也不扣减默认预算。
const (
	dbPoolBaselineCores        = 2
	dbPoolBaselineMemoryBytes  = 2 << 30
	dbPoolBaselineMaxOpen      = 20
	dbPoolBaselineMaxIdle      = 8
	dbPoolBaselineLifetimeSecs = 1800
	dbPoolMinimumMaxOpen       = 4
	dbPoolMinimumMaxIdle       = 2
	dbPoolMinimumLifetimeSecs  = 300
	dbPoolMaxOpenPerCore       = 10
	dbPoolMaxOpenPerGiB        = 10
)

// DBPoolLimits 是一组最终生效的连接池参数。
type DBPoolLimits struct {
	MaxOpen  int
	MaxIdle  int
	Lifetime time.Duration
}

// dbPoolBudget 记录本轮已经建立的默认池，保证主库与日志库合计不超过整机预算。
// dbPoolBudget tracks the defaulted pools built so far. A second default main
// pool (tests, re-initialisation) is tracked separately from the log pool so
// rebalancing never treats the log pool as a main pool.
type dbPoolBudget struct {
	mainUsed   bool
	mainLimits DBPoolLimits
	logUsed    bool
	logLimits  DBPoolLimits
}

var defaultDBPoolBudget dbPoolBudget

// DBConnectionPoolLimits returns the default limits of one pool for the given
// machine size. Non-positive inputs mean "unreadable" and fall back to the
// 2C2G baseline (runtime.NumCPU / cgroup / meminfo are the only sources; this
// package never scans disks). The machine-wide budget is 20 connections for
// 2C2G (10 per core, 10 per GiB, whichever is smaller); the main pool gets all
// of it and a separate log pool gets its own small share (1/5, min 4). When
// both pools exist, rebalanceMainDBPool trims the main pool so the sum stays
// within the budget. Explicit SQL_MAX_* values bypass all of this unchanged.
func DBConnectionPoolLimits(cores int, memoryBytes int64, isLog bool) DBPoolLimits {
	if cores <= 0 {
		cores = dbPoolBaselineCores
	}
	if memoryBytes <= 0 {
		memoryBytes = dbPoolBaselineMemoryBytes
	}
	totalOpen := dbPoolTotalMaxOpen(cores, memoryBytes)
	maxOpen := totalOpen
	if isLog {
		// 日志库只是附属池：默认取整机预算的 1/5（2C2G=4），主库保持 20。
		maxOpen = max(totalOpen/5, dbPoolMinimumMaxOpen)
	}
	maxIdle := max(maxOpen*2/5, dbPoolMinimumMaxIdle)
	if maxIdle > maxOpen {
		maxIdle = maxOpen
	}
	lifetime := dbPoolBaselineLifetimeSecs * cores / dbPoolBaselineCores
	if lifetime < dbPoolMinimumLifetimeSecs {
		lifetime = dbPoolMinimumLifetimeSecs
	}
	return DBPoolLimits{MaxOpen: maxOpen, MaxIdle: maxIdle, Lifetime: time.Duration(lifetime) * time.Second}
}

// envIntOption 解析显式环境变量：未设置返回 (0,false)，空串按未设置处理，
// 非法值按 0 处理并报告已设置（显式 0 是合法的“不限制”）。
func envIntOption(name string) (int, bool) {
	raw, ok := os.LookupEnv(name)
	if !ok {
		return 0, false
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, false
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		return 0, true
	}
	return value, true
}

// DBPoolLimitsFor records the defaulted pool and applies explicit SQL_MAX_*
// overrides on top. Two default pools are reconciled by rebalanceMainDBPool
// once both exist, because the main pool is built before the log DSN is known
// and the log pool can be absent entirely (shared SQLite handle).
func DBPoolLimitsFor(isLog bool, cores int, memoryBytes int64) DBPoolLimits {
	limits := DBConnectionPoolLimits(cores, memoryBytes, isLog)
	budget := &defaultDBPoolBudget
	if isLog {
		budget.logUsed = true
		budget.logLimits = limits
	} else {
		budget.mainUsed = true
		budget.mainLimits = limits
	}
	if open, ok := envIntOption("SQL_MAX_OPEN_CONNS"); ok {
		limits.MaxOpen = open
	}
	if idle, ok := envIntOption("SQL_MAX_IDLE_CONNS"); ok {
		limits.MaxIdle = idle
	}
	if lifetime, ok := envIntOption("SQL_MAX_LIFETIME"); ok {
		limits.Lifetime = time.Duration(lifetime) * time.Second
	}
	// sql.DB requires MaxIdle<=MaxOpen; when only MaxOpen is given explicitly,
	// clamp the default idle count into range instead of leaving it invalid.
	if limits.MaxOpen > 0 && limits.MaxIdle > limits.MaxOpen {
		limits.MaxIdle = limits.MaxOpen
	}
	return limits
}

// rebalanceMainDBPool shrinks an already-built main pool when the separately
// configured log pool pushed the sum over the machine budget. It is a no-op
// unless both pools were defaulted (explicit SQL_MAX_* values are never
// touched) and the sum exceeds the budget.
func rebalanceMainDBPool(cores int, memoryBytes int64) (DBPoolLimits, bool) {
	budget := &defaultDBPoolBudget
	if !budget.mainUsed || !budget.logUsed || budget.mainLimits.MaxOpen <= 0 || budget.logLimits.MaxOpen <= 0 {
		return DBPoolLimits{}, false
	}
	if _, ok := envIntOption("SQL_MAX_OPEN_CONNS"); ok {
		return DBPoolLimits{}, false
	}
	totalOpen := dbPoolTotalMaxOpen(cores, memoryBytes)
	remaining := max(totalOpen-budget.logLimits.MaxOpen, dbPoolMinimumMaxOpen)
	if remaining >= budget.mainLimits.MaxOpen {
		return DBPoolLimits{}, false
	}
	budget.mainLimits.MaxOpen = remaining
	budget.mainLimits.MaxIdle = min(budget.mainLimits.MaxIdle, remaining)
	return budget.mainLimits, true
}

// dbPoolTotalMaxOpen derives the machine-wide connection budget before it is
// split between the main and log pools. 2C2G gives 20: each core adds 10 and
// each GiB of memory adds 10, whichever is smaller.
func dbPoolTotalMaxOpen(cores int, memoryBytes int64) int {
	if cores <= 0 {
		cores = dbPoolBaselineCores
	}
	if memoryBytes <= 0 {
		memoryBytes = dbPoolBaselineMemoryBytes
	}
	openByCPU := cores * dbPoolMaxOpenPerCore
	openByMem := int(memoryBytes/(1<<30)) * dbPoolMaxOpenPerGiB
	if memoryBytes%(1<<30) != 0 {
		openByMem += dbPoolMaxOpenPerGiB
	}
	return max(min(openByCPU, openByMem), dbPoolMinimumMaxOpen)
}

func resetDBPoolBudget() {
	defaultDBPoolBudget = dbPoolBudget{}
}

// applyDBPoolLimits 把最终参数写入 sql.DB。返回值便于日志与测试核对。
func applyDBPoolLimits(sqlDB interface {
	SetMaxIdleConns(int)
	SetMaxOpenConns(int)
	SetConnMaxLifetime(time.Duration)
}, isLog bool) DBPoolLimits {
	cores, memory := machineResourceLimits()
	limits := DBPoolLimitsFor(isLog, cores, memory)
	sqlDB.SetMaxIdleConns(limits.MaxIdle)
	sqlDB.SetMaxOpenConns(limits.MaxOpen)
	sqlDB.SetConnMaxLifetime(limits.Lifetime)
	return limits
}

// machineResourceLimits 返回可读到的 CPU 核数与内存字节数；读不到的部分
// 保持 0，由 DBConnectionPoolLimits 视为 2C2G 基线。cgroup 限额与宿主机资源
// 取较小值：/sys/fs/cgroup 读不到时退回宿主机（runtime.NumCPU / meminfo）。
func machineResourceLimits() (cores int, memoryBytes int64) {
	cores = runtime.NumCPU()
	memoryBytes = readHostMemoryBytes()
	if cpuLimit, ok := readCgroupCPUQuota(); ok && cpuLimit > 0 {
		if cores <= 0 || cpuLimit < int64(cores) {
			cores = int(cpuLimit)
		}
	}
	if cgMemory, ok := readCgroupMemoryLimit(); ok && cgMemory > 0 {
		if memoryBytes <= 0 || cgMemory < memoryBytes {
			memoryBytes = cgMemory
		}
	}
	return cores, memoryBytes
}

func readHostMemoryBytes() int64 {
	raw, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if !strings.HasPrefix(line, "MemTotal:") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			return 0
		}
		kib, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil || kib <= 0 {
			return 0
		}
		return kib * 1024
	}
	return 0
}

func readCgroupCPUQuota() (int64, bool) {
	for _, pair := range [][2]string{{"/sys/fs/cgroup/cpu.max", ""}, {"/sys/fs/cgroup/cpu/cpu.cfs_quota_us", "/sys/fs/cgroup/cpu/cpu.cfs_period_us"}} {
		raw, err := os.ReadFile(pair[0])
		if err != nil {
			continue
		}
		if pair[1] == "" {
			fields := strings.Fields(string(raw))
			if len(fields) < 2 || fields[0] == "max" {
				return 0, false
			}
			quota, e1 := strconv.ParseInt(fields[0], 10, 64)
			period, e2 := strconv.ParseInt(fields[1], 10, 64)
			if e1 != nil || e2 != nil || quota <= 0 || period <= 0 {
				return 0, false
			}
			return max((quota+period-1)/period, 1), true
		}
		quota, e1 := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
		if e1 != nil || quota <= 0 {
			continue
		}
		periodRaw, e2 := os.ReadFile(pair[1])
		period, e3 := strconv.ParseInt(strings.TrimSpace(string(periodRaw)), 10, 64)
		if e2 != nil || e3 != nil || period <= 0 {
			return 0, false
		}
		return max((quota+period-1)/period, 1), true
	}
	return 0, false
}

func readCgroupMemoryLimit() (int64, bool) {
	if raw, err := os.ReadFile("/sys/fs/cgroup/memory.max"); err == nil {
		value := strings.TrimSpace(string(raw))
		if value != "max" {
			if parsed, parseErr := strconv.ParseInt(value, 10, 64); parseErr == nil && parsed > 0 {
				return parsed, true
			}
		}
	}
	if raw, err := os.ReadFile("/sys/fs/cgroup/memory/memory.limit_in_bytes"); err == nil {
		if parsed, parseErr := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64); parseErr == nil && parsed > 0 && parsed < (1<<60) {
			return parsed, true
		}
	}
	return 0, false
}
