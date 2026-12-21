package cfprobe

// 本文件承载与 Windows 指标采集相关的跨平台纯函数逻辑（无 //go:build windows 约束），
// 便于在 Linux CI 与 Windows 三架构上统一执行单元测试。

import (
	"crypto/sha256"
	"encoding/hex"
	"math"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	winIfTypeSoftwareLoopback = 24
	winIfFlagHardware         = 1 << 0
	winIfFlagFilterInterface  = 1 << 1
	winIfFlagConnectorPresent = 1 << 2
	winIfOperStatusUp         = 1

	minWindowsCPUSampleWindow = 200 * time.Millisecond
)

// windowsIfCandidate 表示 GetIfTable2Ex 中与网卡筛选和汇总相关的最小字段集。
type windowsIfCandidate struct {
	Alias      string
	GUID       string
	Type       uint32
	TunnelType uint32
	Flags      uint8
	OperStatus uint32
	InOctets   uint64
	OutOctets  uint64
}

// windowsCPUSample 表示系统累计 CPU 时间快照（秒）。
type windowsCPUSample struct {
	Total float64
	Busy  float64
}

// windowsCPUSampleFromTimes 从 gopsutil Windows CPU 时间构造采样点。
// Windows 的 KernelTime 本身已包含 InterruptTime，gopsutil 同时填了 System = Kernel-Idle
// 与独立的 Irq = Interrupt；若使用 TimesStat.Total() 会把 Irq 在分子/分母各重复计入一次。
func windowsCPUSampleFromTimes(user, system, idle float64) windowsCPUSample {
	busy := user + system
	return windowsCPUSample{
		Total: busy + idle,
		Busy:  busy,
	}
}

// windowsCPUSampler 维护 Windows 整机 CPU 采样基线，避免 gopsutil 包 init() 时留下的
// 进程启动窗口（配置读取、DXGI 探测、建连等突发）污染首次上报或极短窗口被 15.6ms
// 系统时钟粒度量化成虚假尖峰。
type windowsCPUSampler struct {
	mu     sync.Mutex
	last   windowsCPUSample
	lastAt time.Time
	has    bool
}

func (s *windowsCPUSampler) observe(now time.Time, cur windowsCPUSample) (float64, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.has || now.Before(s.lastAt) {
		s.last = cur
		s.lastAt = now
		s.has = true
		return 0, false
	}
	if now.Sub(s.lastAt) < minWindowsCPUSampleWindow {
		return 0, false
	}

	prev := s.last
	s.last = cur
	s.lastAt = now

	deltaTotal := cur.Total - prev.Total
	deltaBusy := cur.Busy - prev.Busy
	if deltaTotal <= 0 || deltaBusy < -1e-6 || deltaBusy > deltaTotal*(1+1e-6) {
		return 0, false
	}
	if deltaBusy <= 0 {
		return 0, true
	}
	return math.Min(100, math.Max(0, (deltaBusy/deltaTotal)*100)), true
}

// combineWindowsUint64Result 还原 Windows 386 下通过 EDX:EAX 返回的 64 位整数（如 GetTickCount64），
// 避免 32 位架构在运行 49.7 天后被截断回绕。
func combineWindowsUint64Result(lo, hi uintptr, is386 bool) uint64 {
	v := uint64(lo)
	if is386 {
		v |= uint64(hi) << 32
	}
	return v
}

// windowsDiskMBFromFreeSpace 使用 GetDiskFreeSpaceExW 的同口径配额参数（totalBytes 与 freeBytesAvailable）
// 计算固定卷的容量与已用空间（MiB）。
func windowsDiskMBFromFreeSpace(totalBytes, freeBytesAvailable uint64) (totalMB, usedMB uint64, ok bool) {
	if totalBytes == 0 {
		return 0, 0, false
	}
	if freeBytesAvailable > totalBytes {
		freeBytesAvailable = totalBytes
	}
	totalMB = totalBytes / bytesPerMiB
	usedMB = (totalBytes - freeBytesAvailable) / bytesPerMiB
	return totalMB, usedMB, totalMB > 0
}

// matchWindowsInterfaceName 在 Windows 下按大小写不敏感匹配显式指定的网卡名。
func matchWindowsInterfaceName(name string, wanted map[string]bool) bool {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || len(wanted) == 0 {
		return false
	}
	if wanted[trimmed] {
		return true
	}
	for pattern := range wanted {
		if strings.EqualFold(trimmed, pattern) {
			return true
		}
	}
	return false
}

// formatWindowsInterfaceFingerprint 对命中的稳定网卡 GUID 集合计算固定长度摘要，
// 避免大量接口时单行超过 bufio.Scanner 的 64 KiB 限制导致 traffic.dat 解析失败。
func formatWindowsInterfaceFingerprint(guids []string) string {
	if len(guids) == 0 {
		return ""
	}
	sorted := append([]string(nil), guids...)
	sort.Strings(sorted)
	sum := sha256.Sum256([]byte(strings.Join(sorted, ",")))
	return "win-iftable2:sha256:" + hex.EncodeToString(sum[:16])
}

// selectWindowsInterfaces 从 GetIfTable2Ex 快照中选择用于流量统计的接口集合。
// 显式指定接口时按名称精确匹配（大小写不敏感）；自动模式优先在 OperStatus == Up 的活动接口中
// 按三级回退策略筛选，避免断开的物理网卡永久压制活动虚拟网卡或隧道出口；若全部接口都暂时断开，
// 再回退到不限 OperStatus 的同三级策略：
//  1. 严格模式：排除软件回环、过滤驱动、隧道及无硬件/连接器标志的伪接口；
//  2. 虚拟网卡回退：放宽为仅排除回环、过滤驱动与隧道接口（兼容纯虚拟云网卡 / VirtIO / Hyper-V synthetic）；
//  3. 非回环兜底：仅排除回环与过滤驱动（兼容仅靠隧道接口联网的主机）。
func selectWindowsInterfaces(candidates []windowsIfCandidate, wanted map[string]bool) []windowsIfCandidate {
	if len(wanted) > 0 {
		matched := make([]windowsIfCandidate, 0, len(wanted))
		for _, c := range candidates {
			if matchWindowsInterfaceName(c.Alias, wanted) {
				matched = append(matched, c)
			}
		}
		return matched
	}

	tiers := []func(windowsIfCandidate) bool{
		func(c windowsIfCandidate) bool {
			return c.Type != winIfTypeSoftwareLoopback &&
				c.Flags&winIfFlagFilterInterface == 0 &&
				c.TunnelType == 0 &&
				(c.Flags&winIfFlagHardware != 0 || c.Flags&winIfFlagConnectorPresent != 0)
		},
		func(c windowsIfCandidate) bool {
			return c.Type != winIfTypeSoftwareLoopback &&
				c.Flags&winIfFlagFilterInterface == 0 &&
				c.TunnelType == 0
		},
		func(c windowsIfCandidate) bool {
			return c.Type != winIfTypeSoftwareLoopback &&
				c.Flags&winIfFlagFilterInterface == 0
		},
	}

	for _, upOnly := range []bool{true, false} {
		for _, keep := range tiers {
			matched := make([]windowsIfCandidate, 0, len(candidates))
			for _, c := range candidates {
				if upOnly && c.OperStatus != winIfOperStatusUp {
					continue
				}
				if keep(c) {
					matched = append(matched, c)
				}
			}
			if len(matched) > 0 {
				return matched
			}
		}
	}
	return nil
}
