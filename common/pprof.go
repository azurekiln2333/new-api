package common

import (
	"fmt"
	"os"
	"runtime/pprof"
	"time"

	"github.com/shirou/gopsutil/cpu"
)

// Monitor 定时监控cpu使用率，超过阈值输出pprof文件。
//
// 进程只有一个 CPU profiler，诊断端点（pprof_profile.go）也需要它，因此这里
// 先取得所有权再启动，拿不到时跳过本轮，避免两处同时 StartCPUProfile。
func Monitor() {
	for {
		percent, err := cpu.Percent(time.Second, false)
		if err != nil {
			panic(err)
		}
		if percent[0] > 80 && acquireCPUProfile() {
			fmt.Println(LogText("cpu usage too high"))
			// write pprof file
			if _, err := os.Stat("./pprof"); os.IsNotExist(err) {
				err := os.Mkdir("./pprof", os.ModePerm)
				if err != nil {
					releaseCPUProfile()
					SysLog(LogText("failed to create the pprof directory: %s", err.Error()))
					continue
				}
			}
			f, err := os.Create("./pprof/" + fmt.Sprintf("cpu-%s.pprof", time.Now().Format("20060102150405")))
			if err != nil {
				releaseCPUProfile()
				SysLog(LogText("failed to create the pprof file: %s", err.Error()))
				continue
			}
			err = pprof.StartCPUProfile(f)
			if err != nil {
				releaseCPUProfile()
				f.Close()
				SysLog(LogText("failed to start pprof: %s", err.Error()))
				continue
			}
			time.Sleep(10 * time.Second) // profile for 10 seconds
			pprof.StopCPUProfile()
			releaseCPUProfile()
			f.Close()
		}
		time.Sleep(30 * time.Second)
	}
}
