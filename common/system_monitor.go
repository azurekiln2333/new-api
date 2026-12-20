package common

import (
	"fmt"
	"sync/atomic"
	"time"

	"github.com/shirou/gopsutil/cpu"
	"github.com/shirou/gopsutil/mem"
)

// DiskSpaceInfo 磁盘空间信息
type DiskSpaceInfo struct {
	// 总空间（字节）
	Total uint64 `json:"total"`
	// 可用空间（字节）
	Free uint64 `json:"free"`
	// 已用空间（字节）
	Used uint64 `json:"used"`
	// 使用百分比
	UsedPercent float64 `json:"used_percent"`
}

// SystemStatus 系统状态信息
type SystemStatus struct {
	CPUUsage    float64
	MemoryUsage float64
	DiskUsage   float64
	SampledAt   time.Time
	// 过载判定带连续性要求：单一采样尖峰不再直接熔断，需连续多次超阈值。
	CPUOverloaded    bool
	MemoryOverloaded bool
	DiskOverloaded   bool

	// CPUSampled/MemorySampled 记录该次采样是否真正取到值。只在采样成功时为 true，
	// 采样出错时为 false，因此 0% 空闲 CPU 与“没有采样”可以区分开。
	// 这两个字段只描述采样本身，不参与过载判定或准入决策。
	CPUSampled    bool
	MemorySampled bool
	// SampledEnabled 记录本次采样时过载保护（monitor_enabled）是否开启。
	// CPU/内存采集与过载保护解耦：关闭过载保护后仍每 5 秒采样并上报，
	// 只是不再标记过载；该字段随心跳上报为 monitoring，供展示层参考。
	SampledEnabled bool
}

// CPUValid and MemoryValid report whether a recent sample contains a real
// reading. The collection runs whether or not overload protection is enabled,
// so SampledEnabled is not part of validity: only an unavailable measurement or
// an expired sample is not valid, even when SampledAt is non-zero.
func (s SystemStatus) CPUValid() bool {
	return s.CPUSampled && s.hasRecentSample()
}

func (s SystemStatus) MemoryValid() bool {
	return s.MemorySampled && s.hasRecentSample()
}

func (s SystemStatus) hasRecentSample() bool {
	age := time.Since(s.SampledAt)
	return !s.SampledAt.IsZero() && age >= 0 && age <= systemStatusMaxAge
}

// SystemOverload 是哨兵据以拒绝请求的过载项，Error 文本带当前值与生效阈值。
type SystemOverload struct {
	Code      string
	Resource  string
	Usage     float64
	Threshold int
}

func (o *SystemOverload) Error() string {
	return fmt.Sprintf("system %s overloaded (current: %.1f%%, threshold: %d%%)", o.Resource, o.Usage, o.Threshold)
}

var latestSystemStatus atomic.Value

const (
	systemMonitorInterval = 5 * time.Second
	// 连续 3 次采样（约 15 秒）仍高于阈值才判定过载，
	// 任一采样回落到阈值以下即恢复，避免瞬时尖峰打满重试。
	overloadConsecutiveSamples = 3
	// 采样超过该时长未刷新（监控未运行或被阻塞）时，哨兵不据此熔断。
	systemStatusMaxAge = 30 * time.Second
)

func init() {
	latestSystemStatus.Store(SystemStatus{})
}

// StartSystemMonitor 启动系统监控。CPU / 内存 / 磁盘占用每 5 秒采样一次，
// 与过载保护开关 monitor_enabled 无关；monitor_enabled=false 时只跳过过载
// 判定（清空连续计数、不标记 Overloaded），CheckSystemOverload 始终返回 nil。
func StartSystemMonitor() {
	go func() {
		tracker := &systemMonitorTracker{usage: newContainerUsage()}
		for {
			latestSystemStatus.Store(tracker.step(GetPerformanceMonitorConfig()))
			time.Sleep(systemMonitorInterval)
		}
	}()
}

type systemMonitorTracker struct {
	usage    *containerUsage
	detector overloadDetector
}

// step samples CPU / memory / disk and applies overload protection only when
// monitor_enabled is on. With it off the reading is still fresh and valid for
// display, but no overload flag is ever set.
func (t *systemMonitorTracker) step(config PerformanceMonitorConfig) SystemStatus {
	status := collectSystemStatus(t.usage)
	status.SampledEnabled = config.Enabled
	if !config.Enabled {
		t.detector = overloadDetector{}
		return status
	}
	t.detector.mark(&status, config)
	return status
}

// overloadDetector 为每项资源累计连续超阈值的采样次数：连续 overloadConsecutiveSamples 次
// 才标记过载，任一次回落立即清零并重新累计。
type overloadDetector struct {
	cpuSamples    int
	memorySamples int
	diskSamples   int
}

func (d *overloadDetector) mark(status *SystemStatus, config PerformanceMonitorConfig) {
	status.CPUOverloaded = countOverloadSample(&d.cpuSamples, exceedsThreshold(status.CPUUsage, config.CPUThreshold))
	status.MemoryOverloaded = countOverloadSample(&d.memorySamples, exceedsThreshold(status.MemoryUsage, config.MemoryThreshold))
	status.DiskOverloaded = countOverloadSample(&d.diskSamples, exceedsThreshold(status.DiskUsage, config.DiskThreshold))
}

func countOverloadSample(samples *int, over bool) bool {
	if !over {
		*samples = 0
		return false
	}
	*samples = min(*samples+1, overloadConsecutiveSamples)
	return *samples == overloadConsecutiveSamples
}

// exceedsThreshold 判断采样值是否超过阈值；阈值 <= 0 表示不检查该项。
func exceedsThreshold(usage float64, threshold int) bool {
	return threshold > 0 && int(usage) > threshold
}

func collectSystemStatus(usage *containerUsage) SystemStatus {
	now := time.Now()
	status := SystemStatus{SampledAt: now}

	// CPU / 内存优先按容器 cgroup 配额计算；容器口径不可用时回退宿主机口径，
	// 保持对未限制资源或被挂载为宿主 cgroup 的环境的兼容。
	if saturation, ok := usage.cpuSaturation(now); ok {
		status.CPUUsage = saturation
		status.CPUSampled = true
	} else if percents, err := cpu.Percent(0, false); err == nil && len(percents) > 0 {
		status.CPUUsage = percents[0]
		status.CPUSampled = true
	}
	if containerMemory, ok := usage.memoryUsage(); ok {
		status.MemoryUsage = containerMemory
		status.MemorySampled = true
	} else if memInfo, err := mem.VirtualMemory(); err == nil {
		status.MemoryUsage = memInfo.UsedPercent
		status.MemorySampled = true
	}

	diskInfo := GetDiskSpaceInfo()
	if diskInfo.Total > 0 {
		status.DiskUsage = diskInfo.UsedPercent
	}
	return status
}

// GetSystemStatus 获取当前系统状态
func GetSystemStatus() SystemStatus {
	return latestSystemStatus.Load().(SystemStatus)
}

// SetSystemStatusForTest publishes one status for tests and returns a restore
// function. The monitor goroutine writes the same atomic value, so tests that
// need a deterministic gate reading must not run alongside it.
func SetSystemStatusForTest(status SystemStatus) func() {
	previous := GetSystemStatus()
	latestSystemStatus.Store(status)
	return func() { latestSystemStatus.Store(previous) }
}

// CheckSystemOverload 返回哨兵应据以熔断的过载项。监控关闭、采样缺失或已超过
// systemStatusMaxAge 时返回 nil。过载标记来自连续采样，阈值按当前配置复核，
// 运行时关闭或调高阈值后立即放行，不必等待下一次采样。
//
// 非 CPU 资源优先：内存/磁盘过载没有按请求体大小放行的通道，一旦命中必须整体
// 熔断；否则 CPU 与内存同时超阈值时，短请求会被 CPU 分支放行而绕过内存保护。
func CheckSystemOverload(status SystemStatus, config PerformanceMonitorConfig, now time.Time) *SystemOverload {
	if !config.Enabled || status.SampledAt.IsZero() || now.Sub(status.SampledAt) > systemStatusMaxAge {
		return nil
	}
	if status.MemoryOverloaded && exceedsThreshold(status.MemoryUsage, config.MemoryThreshold) {
		return &SystemOverload{Code: "system_memory_overloaded", Resource: "memory", Usage: status.MemoryUsage, Threshold: config.MemoryThreshold}
	}
	if status.DiskOverloaded && exceedsThreshold(status.DiskUsage, config.DiskThreshold) {
		return &SystemOverload{Code: "system_disk_overloaded", Resource: "disk", Usage: status.DiskUsage, Threshold: config.DiskThreshold}
	}
	if status.CPUOverloaded && exceedsThreshold(status.CPUUsage, config.CPUThreshold) {
		return &SystemOverload{Code: "system_cpu_overloaded", Resource: "cpu", Usage: status.CPUUsage, Threshold: config.CPUThreshold}
	}
	return nil
}
