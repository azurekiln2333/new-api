package logger

import (
	"context"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"slices"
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
	defaultLogFileMaxAgeDays = 7
	defaultLogFileMaxBackups = 10
	logFilePrefix            = "oneapi-"
	logFileSuffix            = ".log"
)

var logCount atomic.Int64
var setupLogLock sync.Mutex
var setupLogWorking atomic.Bool
var currentLogPath string
var currentLogPathMu sync.RWMutex
var currentLogFile *os.File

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
		logPath := filepath.Join(*common.LogDir, fmt.Sprintf("oneapi-%s.log", time.Now().Format("20060102150405")))
		fd, err := os.OpenFile(logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
		if err != nil {
			log.Fatal(common.LogText("failed to open log file"))
		}
		currentLogPathMu.Lock()
		oldFile := currentLogFile
		currentLogPath = logPath
		currentLogFile = fd
		currentLogPathMu.Unlock()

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
// active logPath. LOG_FILE_MAX_AGE_DAYS drops files older than that many days
// and LOG_FILE_MAX_BACKUPS keeps only that many most recently modified files;
// a value of zero or below disables its rule. Failures stay silent on purpose:
// a log rotation must never stop the gateway.
func cleanupLogFiles(dir string, activePath string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	maxAgeDays := common.GetEnvOrDefault(logFileMaxAgeEnv, defaultLogFileMaxAgeDays)
	maxBackups := common.GetEnvOrDefault(logFileMaxBackupsEnv, defaultLogFileMaxBackups)
	if maxAgeDays <= 0 && maxBackups <= 0 {
		return
	}
	type logFile struct {
		path    string
		modTime time.Time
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
		files = append(files, logFile{path: path, modTime: info.ModTime()})
	}
	slices.SortFunc(files, func(a, b logFile) int {
		return b.modTime.Compare(a.modTime)
	})
	cutoff := time.Now().AddDate(0, 0, -maxAgeDays)
	for i, file := range files {
		expiredByAge := maxAgeDays > 0 && file.modTime.Before(cutoff)
		expiredByCount := maxBackups > 0 && i >= maxBackups
		if !expiredByAge && !expiredByCount {
			continue
		}
		_ = os.Remove(file.path)
	}
}

// isRotatedLogFileName reports whether name matches the oneapi-<timestamp>.log
// shape SetupLogger writes. The timestamp check keeps a partially written or
// user-created name out of the deletion set.
func isRotatedLogFileName(name string) bool {
	if !strings.HasPrefix(name, logFilePrefix) || !strings.HasSuffix(name, logFileSuffix) {
		return false
	}
	stamp := strings.TrimSuffix(strings.TrimPrefix(name, logFilePrefix), logFileSuffix)
	_, err := time.Parse("20060102150405", stamp)
	return err == nil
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
	_, _ = fmt.Fprintf(writer, "[%s] %v | %s | %s \n", level, now.Format("2006/01/02 - 15:04:05"), id, msg)
	common.LogWriterMu.RUnlock()
	if logCount.Add(1) > maxLogCount && setupLogWorking.CompareAndSwap(false, true) {
		logCount.Store(0)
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
