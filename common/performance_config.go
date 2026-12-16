package common

import "sync/atomic"

// PerformanceMonitorConfig 性能监控配置
type PerformanceMonitorConfig struct {
	Enabled                bool
	CPUQueueEnabled        bool
	CPUQueueMaxLength      int
	CPUQueueMaxWaitSeconds int
	CPUThreshold           int
	MemoryThreshold        int
	DiskThreshold          int
}

var performanceMonitorConfig atomic.Value

func init() {
	// 初始化默认配置
	performanceMonitorConfig.Store(PerformanceMonitorConfig{
		Enabled:                true,
		CPUQueueEnabled:        true,
		CPUQueueMaxLength:      64,
		CPUQueueMaxWaitSeconds: 60,
		CPUThreshold:           90,
		MemoryThreshold:        90,
		DiskThreshold:          95,
	})
}

// GetPerformanceMonitorConfig 获取性能监控配置
func GetPerformanceMonitorConfig() PerformanceMonitorConfig {
	return performanceMonitorConfig.Load().(PerformanceMonitorConfig)
}

// SetPerformanceMonitorConfig 设置性能监控配置
func SetPerformanceMonitorConfig(config PerformanceMonitorConfig) {
	performanceMonitorConfig.Store(config)
}
