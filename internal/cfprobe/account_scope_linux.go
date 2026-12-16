//go:build linux

package cfprobe

import (
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	cgroupV1Base     = "/sys/fs/cgroup"
	accountLimitsTTL = 5 * time.Second

	// CPU 百分比的窗口：跨度低于 min 的采样对不参与计算（噪声太大），高于 max 的
	// 丢弃，尽量取到 preferred（上报间隔）那么长的一段。max 只是下限，实际采样
	// 间隔更大（上报间隔可配到 90s 以上）时会放宽到采样间隔的两倍。
	accountCPUWindowMin   = 10 * time.Second
	accountCPUWindowMax   = 90 * time.Second
	accountCPUSampleGap   = 500 * time.Millisecond
	accountCPUHistoryKeep = 4 * time.Minute
)

// accountLimitsCache 缓存一次探测结果：探测里包含一次 `quota` 进程调用，不能在
// 每次采样（COLLECT_INTERVAL 可能只有 2s）时都重新执行。
var accountLimitsCache struct {
	mu     sync.Mutex
	at     time.Time
	limits accountLimits
	primed bool
}

func readSysFile(path string) (string, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	return strings.TrimSpace(string(data)), true
}

func readSysUint(path string) (uint64, bool) {
	raw, ok := readSysFile(path)
	if !ok {
		return 0, false
	}
	value, err := strconv.ParseUint(raw, 10, 64)
	if err != nil {
		return 0, false
	}
	return value, true
}

// firstExistingDir 返回候选目录里第一个存在的，用来兼容 cpu 与 cpuacct 是否合挂。
func firstExistingDir(candidates ...string) string {
	for _, dir := range candidates {
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			return dir
		}
	}
	return ""
}

// accountAncestors 由近及远列出 cgroup 路径的各级祖先（含自身与根）。配额与
// 上限都按层级生效，取各级最小值才是这个账户真正可用的额度。
func accountAncestors(rel string) []string {
	rel = "/" + strings.Trim(rel, "/")
	paths := []string{}
	for {
		paths = append(paths, rel)
		if rel == "/" {
			return paths
		}
		next := filepath.Dir(rel)
		if next == rel {
			return paths
		}
		rel = next
	}
}

// detectAccountLimits 读取本账户的 cgroup 配额与磁盘配额。读不到的项保持 has*=false，
// 由 accountScopeActive 决定是否退化成整机视角。
func detectAccountLimits() accountLimits {
	limits := accountLimits{hostCores: runtime.NumCPU()}
	if mem := readMemInfo(); mem["MemTotal"] > 0 {
		limits.hostMemBytes = mem["MemTotal"] * 1024
	}
	if total, used, ok := readAccountDiskQuota(); ok {
		limits.diskTotalBytes, limits.diskUsedBytes, limits.hasDisk = total, used, true
	}

	self, ok := readSysFile("/proc/self/cgroup")
	if !ok {
		return limits
	}
	v1, v2Path := parseCgroupSelf(self)
	if v2Path != "" && fileExists(filepath.Join(cgroupV1Base, "cgroup.controllers")) {
		applyCgroupV2Limits(&limits, accountCgroupPath(v2Path))
		return limits
	}
	if path, ok := v1["cpuacct"]; ok {
		applyCgroupV1CPULimits(&limits, path)
	}
	if path, ok := v1["memory"]; ok {
		applyCgroupV1MemoryLimits(&limits, path)
	}
	return limits
}

func applyCgroupV1CPULimits(limits *accountLimits, rel string) {
	acctDir := firstExistingDir(
		filepath.Join(cgroupV1Base, "cpu,cpuacct"),
		filepath.Join(cgroupV1Base, "cpuacct"),
	)
	if acctDir == "" {
		return
	}
	if usage, ok := readSysUint(filepath.Join(acctDir, accountCgroupPath(rel), "cpuacct.usage")); ok {
		limits.cpuUsageUsec, limits.hasCPUUsage = usage/1000, true
	}
	cpuDir := firstExistingDir(
		filepath.Join(cgroupV1Base, "cpu,cpuacct"),
		filepath.Join(cgroupV1Base, "cpu"),
	)
	if cpuDir == "" {
		return
	}
	cores, found := 0.0, false
	for _, ancestor := range accountAncestors(accountCgroupPath(rel)) {
		dir := filepath.Join(cpuDir, ancestor)
		quota, ok := readSysFile(filepath.Join(dir, "cpu.cfs_quota_us"))
		if !ok {
			continue
		}
		quotaValue, err := strconv.ParseFloat(quota, 64)
		if err != nil || quotaValue <= 0 {
			continue
		}
		period := 100000.0
		if raw, ok := readSysFile(filepath.Join(dir, "cpu.cfs_period_us")); ok {
			if parsed, err := strconv.ParseFloat(raw, 64); err == nil && parsed > 0 {
				period = parsed
			}
		}
		candidate := quotaValue / period
		if !found || candidate < cores {
			cores, found = candidate, true
		}
	}
	if found && cores > 0 {
		limits.cpuCores, limits.hasCPUQuota = cores, true
	}
}

func applyCgroupV1MemoryLimits(limits *accountLimits, rel string) {
	dir := filepath.Join(cgroupV1Base, "memory", accountCgroupPath(rel))
	usage, ok := readSysUint(filepath.Join(dir, "memory.usage_in_bytes"))
	if !ok {
		return
	}
	limits.memUsageBytes, limits.hasMemory = usage, true
	if raw, ok := readSysFile(filepath.Join(dir, "memory.stat")); ok {
		if inactive, ok := parseKeyUintField(raw, "total_inactive_file"); ok {
			limits.memInactive = inactive
		}
	}
	limit := uint64(0)
	for _, ancestor := range accountAncestors(accountCgroupPath(rel)) {
		value, ok := readSysUint(filepath.Join(cgroupV1Base, "memory", ancestor, "memory.limit_in_bytes"))
		if !ok || value == 0 || value >= cgroupV1UnlimitedBytes {
			continue
		}
		if limit == 0 || value < limit {
			limit = value
		}
	}
	limits.memLimitBytes = limit
}

func applyCgroupV2Limits(limits *accountLimits, rel string) {
	root := accountCgroupPath(rel)
	dir := filepath.Join(cgroupV1Base, root)
	if raw, ok := readSysFile(filepath.Join(dir, "cpu.stat")); ok {
		if usage, ok := parseKeyUintField(raw, "usage_usec"); ok {
			limits.cpuUsageUsec, limits.hasCPUUsage = usage, true
		}
	}
	cores, found := 0.0, false
	for _, ancestor := range accountAncestors(root) {
		raw, ok := readSysFile(filepath.Join(cgroupV1Base, ancestor, "cpu.max"))
		if !ok {
			continue
		}
		candidate, limited := parseCPUMax(raw)
		if !limited {
			continue
		}
		if !found || candidate < cores {
			cores, found = candidate, true
		}
	}
	if found && cores > 0 {
		limits.cpuCores, limits.hasCPUQuota = cores, true
	}

	usage, ok := readSysUint(filepath.Join(dir, "memory.current"))
	if !ok {
		return
	}
	limits.memUsageBytes, limits.hasMemory = usage, true
	if raw, ok := readSysFile(filepath.Join(dir, "memory.stat")); ok {
		if inactive, ok := parseKeyUintField(raw, "inactive_file"); ok {
			limits.memInactive = inactive
		}
	}
	limit := uint64(0)
	for _, ancestor := range accountAncestors(root) {
		raw, ok := readSysFile(filepath.Join(cgroupV1Base, ancestor, "memory.max"))
		if !ok || strings.EqualFold(raw, "max") {
			continue
		}
		value, err := strconv.ParseUint(raw, 10, 64)
		if err != nil || value == 0 || value >= cgroupV1UnlimitedBytes {
			continue
		}
		if limit == 0 || value < limit {
			limit = value
		}
	}
	limits.memLimitBytes = limit
}

// accountHomeDevice 找出 $HOME 所在挂载点的设备名，用来在 quota 输出里定位本账户那一行。
func accountHomeDevice() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	bestMount, bestDevice := "", ""
	raw, ok := readSysFile("/proc/mounts")
	if !ok {
		return ""
	}
	for _, line := range strings.Split(raw, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		device := fields[0]
		mount := strings.ReplaceAll(fields[1], `\040`, " ")
		if home != mount && !strings.HasPrefix(home, strings.TrimSuffix(mount, "/")+"/") {
			continue
		}
		if len(mount) > len(bestMount) {
			bestMount, bestDevice = mount, device
		}
	}
	return bestDevice
}

// readAccountDiskQuota 用 `quota -s` 读本账户的磁盘配额。配额只能由用户态工具读取，
// 不同发行版输出列宽不同，因此按“前三个容量字段”解析并把设备匹配交给 $HOME 的挂载点。
func readAccountDiskQuota() (totalBytes, usedBytes uint64, ok bool) {
	if !commandExists("quota") {
		return 0, 0, false
	}
	out, err := commandOutputChecked("quota", "-s")
	if err != nil {
		return 0, 0, false
	}
	return parseQuotaOutput(out, accountHomeDevice())
}

// accountLimitsSnapshot 在 TTL 内复用上一次探测结果。
func accountLimitsSnapshot() accountLimits {
	accountLimitsCache.mu.Lock()
	defer accountLimitsCache.mu.Unlock()
	if accountLimitsCache.primed && time.Since(accountLimitsCache.at) < accountLimitsTTL {
		return accountLimitsCache.limits
	}
	limits := detectAccountLimits()
	accountLimitsCache.limits, accountLimitsCache.at, accountLimitsCache.primed = limits, time.Now(), true
	return limits
}

// applyAccountScopeBasic 在账户视角下用 cgroup/quota 的值替换整机值。
// 读不到的部分保持原值，并在 Scope 上标明本次上报的口径。
func applyAccountScopeBasic(b BasicStats, mode string) BasicStats {
	limits := accountLimitsSnapshot()
	if !accountScopeActive(mode, limits) {
		b.Scope = resourceScopeMach
		return b
	}
	b.Scope = resourceScopeAcct
	if limits.hasMemory && limits.memLimitBytes > 0 {
		b.MemTotalMB = limits.memLimitBytes / bytesPerMiB
		b.MemUsedMB = accountMemoryUsedBytes(limits.memUsageBytes, limits.memInactive) / bytesPerMiB
	}
	if limits.hasCPUQuota && limits.cpuCores > 0 {
		b.CPUCores = int(math.Round(limits.cpuCores))
	}
	if limits.hasDisk {
		b.DiskTotalMB = limits.diskTotalBytes / bytesPerMiB
		b.DiskUsedMB = limits.diskUsedBytes / bytesPerMiB
	}
	return b
}

// applyAccountScopeMemory 只覆盖内存部分，供两次完整采集之间的实时刷新使用。
func applyAccountScopeMemory(m MemoryStats, mode string) MemoryStats {
	limits := accountLimitsSnapshot()
	if !accountScopeActive(mode, limits) || !limits.hasMemory || limits.memLimitBytes == 0 {
		return m
	}
	m.MemTotalMB = limits.memLimitBytes / bytesPerMiB
	m.MemUsedMB = accountMemoryUsedBytes(limits.memUsageBytes, limits.memInactive) / bytesPerMiB
	return m
}

// resolveAccountCPUUsageUsec 直接读 cpuacct 计数（ns → us），不走 5s 探测缓存：
// 缓存会把同一个读数复用多次，窗口就被压平了。
func resolveAccountCPUUsageUsec() (uint64, bool) {
	self, ok := readSysFile("/proc/self/cgroup")
	if !ok {
		return 0, false
	}
	v1, v2Path := parseCgroupSelf(self)
	if v2Path != "" && fileExists(filepath.Join(cgroupV1Base, "cgroup.controllers")) {
		raw, ok := readSysFile(filepath.Join(cgroupV1Base, accountCgroupPath(v2Path), "cpu.stat"))
		if !ok {
			return 0, false
		}
		return parseKeyUintField(raw, "usage_usec")
	}
	path, ok := v1["cpuacct"]
	if !ok {
		return 0, false
	}
	acctDir := firstExistingDir(
		filepath.Join(cgroupV1Base, "cpu,cpuacct"),
		filepath.Join(cgroupV1Base, "cpuacct"),
	)
	if acctDir == "" {
		return 0, false
	}
	usage, ok := readSysUint(filepath.Join(acctDir, accountCgroupPath(path), "cpuacct.usage"))
	if !ok {
		return 0, false
	}
	return usage / 1000, true
}

// accountCPUHistory 保存最近若干个 cpuacct 读数，供读数端挑选固定窗口。
// 只由 tick 所在 goroutine 写入，读也在同一 goroutine，无需加锁。
var accountCPUHistory []accountCPUSample

// sampleAccountCPU 每个 tick 记录一次 cpuacct 用量（只读一个小文件）。
// 必须独立于“是否上报”采样：tick 频率由上报间隔与重连决定，不固定。
func sampleAccountCPU(now time.Time, mode string) {
	limits := accountLimitsSnapshot()
	if !accountScopeActive(mode, limits) || !limits.hasCPUQuota || limits.cpuCores <= 0 {
		accountCPUHistory = nil
		return
	}
	if n := len(accountCPUHistory); n > 0 && now.Sub(accountCPUHistory[n-1].At) < accountCPUSampleGap {
		return
	}
	usec, ok := resolveAccountCPUUsageUsec()
	if !ok {
		return
	}
	accountCPUHistory = append(accountCPUHistory, accountCPUSample{At: now, Usec: usec})
	cutoff := now.Add(-accountCPUHistoryKeep)
	for len(accountCPUHistory) > 2 && accountCPUHistory[0].At.Before(cutoff) {
		accountCPUHistory = accountCPUHistory[1:]
	}
}

// readAccountCPUPercent 返回账户视角的 CPU 占用（占本账户配额的百分比）。
// 第二个返回值表示本次是否处于账户视角：处于账户视角时调用方不应再回落到
// 整机口径，否则同一台机器上两条曲线会混用两种分母。
//
// 没有 CPU 配额时不能把整机核数当分母：那算出来的是“占整机核数”，与配额百分比
// 不是同一口径，所以此时不切换 CPU 口径，调用方回落到整机 CPU 百分比。
//
// reportInterval 是上报节奏（窗口尽量贴近它），sampleInterval 是实际采样间隔
// （tick 间隔），窗口上限至少要能容纳两个相邻采样点。
func readAccountCPUPercent(mode string, reportInterval, sampleInterval time.Duration) (float64, bool, bool) {
	limits := accountLimitsSnapshot()
	if !accountScopeActive(mode, limits) || !limits.hasCPUQuota || limits.cpuCores <= 0 {
		accountCPUHistory = nil
		return 0, false, false
	}
	if reportInterval <= 0 {
		reportInterval = time.Duration(defaultReportIntervalSec) * time.Second
	}
	maxWindow := accountCPUWindowMax
	if doubled := 2 * sampleInterval; doubled > maxWindow {
		maxWindow = doubled
	}
	older, newer, ok := selectAccountCPUWindow(
		accountCPUHistory,
		accountCPUWindowMin,
		maxWindow,
		reportInterval,
	)
	if !ok {
		return 0, true, false
	}
	percent, ok := accountCPUPercent(older.Usec, newer.Usec, newer.At.Sub(older.At).Seconds(), limits.cpuCores)
	return percent, true, ok
}
