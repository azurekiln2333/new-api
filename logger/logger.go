package logger

import (
	"context"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/bytedance/gopkg/util/gopool"
	"github.com/gin-gonic/gin"
)

const (
	loggerINFO  = "INFO"
	loggerWarn  = "WARN"
	loggerError = "ERR"
	loggerDebug = "DEBUG"
)

const maxLogCount = 1000000

const (
	logFileMaxAgeEnv         = "LOG_FILE_MAX_AGE_DAYS"
	logFileMaxBackupsEnv     = "LOG_FILE_MAX_BACKUPS"
	logFileMaxSizeMBEnv      = "LOG_FILE_MAX_SIZE_MB"
	logFileMaxTotalMBEnv     = "LOG_FILE_MAX_TOTAL_MB"
	defaultLogFileMaxAgeDays = 7
	defaultLogFileMaxBackups = 10
	defaultLogFileMaxSizeMB  = 50
	defaultLogFileMaxTotalMB = 500
	logFilePrefix            = "oneapi-"
	logFileSuffix            = ".log"
)

var logCount atomic.Int64
var logBytes atomic.Int64
var setupLogLock sync.Mutex
var setupLogWorking atomic.Bool
var currentLogPath string
var currentLogPathMu sync.RWMutex
var currentLogFile *os.File

func logFileMaxSizeBytes() int64 {
	mb := common.GetEnvOrDefault(logFileMaxSizeMBEnv, defaultLogFileMaxSizeMB)
	if mb <= 0 {
		return 0
	}
	return int64(mb) << 20
}

func logFileMaxTotalBytes() int64 {
	mb := common.GetEnvOrDefault(logFileMaxTotalMBEnv, defaultLogFileMaxTotalMB)
	if mb <= 0 {
		return 0
	}
	return int64(mb) << 20
}

func nextRotatedLogPath(dir string, now time.Time, previous string) string {
	stamp := now.Format("20060102150405")
	candidate := filepath.Join(dir, fmt.Sprintf("%s%s%s", logFilePrefix, stamp, logFileSuffix))
	if candidate != previous {
		if _, err := os.Stat(candidate); os.IsNotExist(err) {
			return candidate
		}
	}
	for seq := 1; ; seq++ {
		candidate = filepath.Join(dir, fmt.Sprintf("%s%s-%d%s", logFilePrefix, stamp, seq, logFileSuffix))
		if candidate == previous {
			continue
		}
		if _, err := os.Stat(candidate); os.IsNotExist(err) {
			return candidate
		}
	}
}

func GetCurrentLogPath() string {
	currentLogPathMu.RLock()
	defer currentLogPathMu.RUnlock()
	return currentLogPath
}

func SetupLogger() {
	defer func() {
		setupLogWorking.Store(false)
	}()
	if *common.LogDir != "" {
		ok := setupLogLock.TryLock()
		if !ok {
			log.Println(common.LogText("setup log is already working"))
			return
		}
		defer func() {
			setupLogLock.Unlock()
		}()
		currentLogPathMu.RLock()
		prevPath := currentLogPath
		currentLogPathMu.RUnlock()
		logPath := nextRotatedLogPath(*common.LogDir, time.Now(), prevPath)
		fd, err := os.OpenFile(logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
		if err != nil {
			log.Fatal(common.LogText("failed to open log file"))
		}
		var initialBytes int64
		if info, statErr := fd.Stat(); statErr == nil && info.Size() > 0 {
			initialBytes = info.Size()
		}
		currentLogPathMu.Lock()
		oldFile := currentLogFile
		currentLogPath = logPath
		currentLogFile = fd
		currentLogPathMu.Unlock()
		logCount.Store(0)
		logBytes.Store(initialBytes)

		common.LogWriterMu.Lock()
		gin.DefaultWriter = io.MultiWriter(os.Stdout, fd)
		gin.DefaultErrorWriter = io.MultiWriter(os.Stderr, fd)
		if oldFile != nil {
			_ = oldFile.Close()
		}
		common.LogWriterMu.Unlock()

		// The new file is already open and active, so it survives every rule below.
		cleanupLogFiles(*common.LogDir, logPath)
	}
}

// cleanupLogFiles removes expired oneapi-*.log files in dir while keeping the
// active logPath. LOG_FILE_MAX_AGE_DAYS drops files older than that many days,
// LOG_FILE_MAX_BACKUPS keeps only that many most recently modified files, and
// LOG_FILE_MAX_TOTAL_MB caps combined rotated+active log bytes by evicting the
// oldest rotated files first; a value of zero or below disables its rule.
// Failures stay silent on purpose: a log rotation must never stop the gateway.
func cleanupLogFiles(dir string, activePath string) {
	cleanupLogFilesWithTotalLimit(dir, activePath, logFileMaxTotalBytes())
}

func cleanupLogFilesWithTotalLimit(dir string, activePath string, maxTotalBytes int64) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	maxAgeDays := common.GetEnvOrDefault(logFileMaxAgeEnv, defaultLogFileMaxAgeDays)
	maxBackups := common.GetEnvOrDefault(logFileMaxBackupsEnv, defaultLogFileMaxBackups)
	if maxAgeDays <= 0 && maxBackups <= 0 && maxTotalBytes <= 0 {
		return
	}
	var activeSize int64
	if info, statErr := os.Stat(activePath); statErr == nil && info.Size() > 0 {
		activeSize = info.Size()
	}
	type logFile struct {
		path    string
		name    string
		modTime time.Time
		size    int64
	}
	files := make([]logFile, 0, len(entries))
	for _, entry := range entries {
		// Only the rotation files this package writes are candidates; a
		// directory or an unrelated file in LOG_DIR keeps its data.
		if entry.IsDir() || !isRotatedLogFileName(entry.Name()) {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		if path == activePath {
			continue
		}
		info, statErr := entry.Info()
		if statErr != nil {
			continue
		}
		files = append(files, logFile{path: path, name: entry.Name(), modTime: info.ModTime(), size: info.Size()})
	}
	slices.SortFunc(files, func(a, b logFile) int {
		if cmp := b.modTime.Compare(a.modTime); cmp != 0 {
			return cmp
		}
		return strings.Compare(b.name, a.name)
	})
	cutoff := time.Now().AddDate(0, 0, -maxAgeDays)
	keptBytes := activeSize
	for i, file := range files {
		expiredByAge := maxAgeDays > 0 && file.modTime.Before(cutoff)
		expiredByCount := maxBackups > 0 && i >= maxBackups
		expiredByTotal := maxTotalBytes > 0 && keptBytes+file.size > maxTotalBytes
		if expiredByAge || expiredByCount || expiredByTotal {
			_ = os.Remove(file.path)
			continue
		}
		keptBytes += file.size
	}
}

// isRotatedLogFileName reports whether name matches the oneapi-<timestamp>.log
// or oneapi-<timestamp>-<seq>.log shape SetupLogger writes. The timestamp check
// keeps a partially written or user-created name out of the deletion set.
func isRotatedLogFileName(name string) bool {
	if !strings.HasPrefix(name, logFilePrefix) || !strings.HasSuffix(name, logFileSuffix) {
		return false
	}
	body := strings.TrimSuffix(strings.TrimPrefix(name, logFilePrefix), logFileSuffix)
	stamp, seq, hasSeq := strings.Cut(body, "-")
	if _, err := time.Parse("20060102150405", stamp); err != nil {
		return false
	}
	if !hasSeq {
		return true
	}
	n, err := strconv.Atoi(seq)
	return err == nil && n > 0
}

func LogInfo(ctx context.Context, msg string) {
	logHelper(ctx, loggerINFO, msg)
}

func LogWarn(ctx context.Context, msg string, args ...any) {
	if len(args) > 0 {
		msg = fmt.Sprintf(msg, args...)
	}
	logHelper(ctx, loggerWarn, msg)
}

func LogError(ctx context.Context, msg string) {
	logHelper(ctx, loggerError, msg)
}

// LogDebug formats msg with common.LogText only when debug logging is on, so
// callers pass the format and its arguments instead of a formatted string.
func LogDebug(ctx context.Context, msg string, args ...any) {
	if common.IsSiteReview(ctx) {
		return
	}
	if common.DebugEnabled {
		logHelper(ctx, loggerDebug, common.LogText(msg, args...))
	}
}

func logHelper(ctx context.Context, level string, msg string) {
	if common.IsSiteReview(ctx) {
		if level == loggerINFO || level == loggerDebug {
			return
		}
		msg = "site model review request failed"
	}
	var id any = "SYSTEM"
	if ctx != nil {
		if requestID := ctx.Value(common.RequestIdKey); requestID != nil {
			id = requestID
		}
	}
	now := time.Now()
	common.LogWriterMu.RLock()
	writer := gin.DefaultErrorWriter
	if level == loggerINFO {
		writer = gin.DefaultWriter
	}
	written, _ := fmt.Fprintf(writer, "[%s] %v | %s | %s \n", level, now.Format("2006/01/02 - 15:04:05"), id, msg)
	common.LogWriterMu.RUnlock()
	exceededLines := logCount.Add(1) > maxLogCount
	maxFileBytes := logFileMaxSizeBytes()
	exceededBytes := maxFileBytes > 0 && logBytes.Add(int64(written)) >= maxFileBytes
	if (exceededLines || exceededBytes) && setupLogWorking.CompareAndSwap(false, true) {
		logCount.Store(0)
		logBytes.Store(0)
		gopool.Go(func() {
			SetupLogger()
		})
	}
}

// LogQuota formats a quota for a server log line.
func LogQuota(quota int) string {
	// 新逻辑：根据额度展示类型输出
	q := float64(quota)
	switch operation_setting.GetQuotaDisplayType() {
	case operation_setting.QuotaDisplayTypeCNY:
		usd := q / common.QuotaPerUnit
		cny := usd * operation_setting.USDExchangeRate
		return common.LogText("¥%.6f quota", cny)
	case operation_setting.QuotaDisplayTypeCustom:
		usd := q / common.QuotaPerUnit
		rate := operation_setting.GetGeneralSetting().CustomCurrencyExchangeRate
		symbol := operation_setting.GetGeneralSetting().CustomCurrencySymbol
		if symbol == "" {
			symbol = "¤"
		}
		if rate <= 0 {
			rate = 1
		}
		v := usd * rate
		return common.LogText("%s%.6f quota", symbol, v)
	case operation_setting.QuotaDisplayTypeTokens:
		return common.LogText("%d quota points", quota)
	default: // USD
		return common.LogText("＄%.6f quota", q/common.QuotaPerUnit)
	}
}

func FormatQuota(quota int) string {
	q := float64(quota)
	switch operation_setting.GetQuotaDisplayType() {
	case operation_setting.QuotaDisplayTypeCNY:
		usd := q / common.QuotaPerUnit
		cny := usd * operation_setting.USDExchangeRate
		return fmt.Sprintf("¥%.6f", cny)
	case operation_setting.QuotaDisplayTypeCustom:
		usd := q / common.QuotaPerUnit
		rate := operation_setting.GetGeneralSetting().CustomCurrencyExchangeRate
		symbol := operation_setting.GetGeneralSetting().CustomCurrencySymbol
		if symbol == "" {
			symbol = "¤"
		}
		if rate <= 0 {
			rate = 1
		}
		v := usd * rate
		return fmt.Sprintf("%s%.6f", symbol, v)
	case operation_setting.QuotaDisplayTypeTokens:
		return fmt.Sprintf("%d", quota)
	default:
		return fmt.Sprintf("＄%.6f", q/common.QuotaPerUnit)
	}
}

// LogJson 仅供测试使用 only for test
func LogJson(ctx context.Context, msg string, obj any) {
	if !common.DebugEnabled {
		return
	}
	jsonStr, err := common.Marshal(obj)
	if err != nil {
		LogError(ctx, common.LogText("json marshal failed: %s", err.Error()))
		return
	}
	LogDebug(ctx, "%s | %s", msg, jsonStr)
}
