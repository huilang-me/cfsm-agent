//go:build !linux

package cfprobe

import "time"

// 非 Linux 平台没有 cgroup/quota 口径可读：macOS 走 LaunchAgent、Windows 走计划任务，
// FreeBSD 的 rc 环境也没有账户级配额约定，因此始终上报整机视角。

func applyAccountScopeBasic(b BasicStats, _ string) BasicStats {
	b.Scope = resourceScopeMach
	return b
}

func applyAccountScopeMemory(m MemoryStats, _ string) MemoryStats {
	return m
}

func readAccountCPUPercent(_ string, _, _ time.Duration) (float64, bool, bool) {
	return 0, false, false
}

func sampleAccountCPU(_ time.Time, _ string) {}
