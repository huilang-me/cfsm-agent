package cfprobe

import (
	"errors"
	"strconv"
	"strings"
	"time"
)

// 资源视角（resource scope）。agent 的历史行为是“整机视角”：CPU% 来自
// /proc/stat、内存来自 /proc/meminfo、磁盘汇总所有真实块设备。这三者在
// 共享主机上都不按账户隔离：一台 14 核 / 20 GB / 51 TB 的机器上跑着几十个
// 用户，面板显示的却是整台机器的数字，与“我这个账户被分配了多少”无关。
//
// account 视角改为读当前用户所在的 cgroup（CPU 配额、内存上限与用量）和
// 磁盘配额（quota），只上报这个账户的额度与消耗。共享主机上二者差别极大，
// 所以由 -account_scope 控制：auto 只在检测到真实限制时启用。
const (
	accountScopeAuto  = "auto"
	accountScopeOn    = "on"
	accountScopeOff   = "off"
	resourceScopeMach = "machine"
	resourceScopeAcct = "account"

	// cgroup v1 的“无限制”哨兵值（PAGE_COUNTER_MAX 对齐后的形式），
	// 任何比它更近的值都视为未限制。
	cgroupV1UnlimitedBytes = uint64(1) << 60
)

func normalizeAccountScope(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return accountScopeOff, nil
	case accountScopeAuto:
		return accountScopeAuto, nil
	case accountScopeOn, "account", "1", "true":
		return accountScopeOn, nil
	case accountScopeOff, "machine", "0", "false":
		return accountScopeOff, nil
	default:
		return "", errors.New("account_scope 仅支持 auto、on、off")
	}
}

// accountLimits 是一次探测得到的账户配额与用量，has* 字段区分“读到了 0”和
// “这个环境没有该信息”，避免把缺失当成零额度。
type accountLimits struct {
	hostCores    int
	hostMemBytes uint64

	hasCPUQuota bool
	cpuCores    float64 // cgroup CPU 配额折算的核数

	hasCPUUsage  bool
	cpuUsageUsec uint64

	hasMemory     bool
	memLimitBytes uint64
	memUsageBytes uint64
	memInactive   uint64

	hasDisk        bool
	diskTotalBytes uint64
	diskUsedBytes  uint64
}

// accountScopeActive 判断这次采集是否使用账户视角。off 是默认值，保持历史行为；
// auto 只在确实被限制时启用：内存上限明显小于整机内存，或 CPU 配额小于整机核数。没有 cgroup/quota 的环境
// （容器外、BSD、macOS）保持整机视角。
func accountScopeActive(mode string, limits accountLimits) bool {
	switch mode {
	case accountScopeOn:
		return limits.hasCPUQuota || limits.hasCPUUsage || limits.hasMemory || limits.hasDisk
	case accountScopeOff:
		return false
	}
	if limits.hasMemory && limits.memLimitBytes > 0 && limits.hostMemBytes > 0 &&
		limits.memLimitBytes < limits.hostMemBytes*9/10 {
		return true
	}
	if limits.hasCPUQuota && limits.hostCores > 0 && limits.cpuCores < float64(limits.hostCores) {
		return true
	}
	return false
}

// accountMemoryUsedBytes 用“用量 - 非活跃页缓存”近似账户真实占用。cgroup 的
// memory.usage 含页缓存，直接上报会把 read 缓存算成内存压力。
func accountMemoryUsedBytes(usage, inactive uint64) uint64 {
	if inactive >= usage {
		return 0
	}
	return usage - inactive
}

// accountCPUPercent 把 cpuacct 用量增量折算成“占本账户 CPU 配额的百分比”。
// 整机视角的 CPU% 是“全机忙碌度”，两者语义不同：这里 100% 表示用满自己的
// 配额，而不是用满整台机器。
func accountCPUPercent(prevUsec, curUsec uint64, elapsedSeconds, cores float64) (float64, bool) {
	if elapsedSeconds <= 0 || cores <= 0 || curUsec < prevUsec {
		return 0, false
	}
	coresUsed := float64(curUsec-prevUsec) / 1e6 / elapsedSeconds
	percent := coresUsed / cores * 100
	if percent < 0 {
		percent = 0
	}
	if percent > 100 {
		percent = 100
	}
	return percent, true
}

// accountCPUSample 是一次 cpuacct 用量读数。
type accountCPUSample struct {
	At   time.Time
	Usec uint64
}

// selectAccountCPUWindow 从历史样本里挑一对用于计算 CPU 百分比：跨度不超 max、
// 不低于 min，且尽量接近 preferred（即上报间隔）。
//
// 直接用“与上次调用之间的增量”不行：tick 频率会随上报间隔与重连变化，一次重连
// 后的补帧可能只隔 2 秒，那点窗口里 cpuacct 的增量能把百分比推到 0% 或 100%。
// 固定窗口让每隔一段时间的读数始终是同一口径的均值。
func selectAccountCPUWindow(samples []accountCPUSample, min, max, preferred time.Duration) (older, newer accountCPUSample, ok bool) {
	if len(samples) < 2 {
		return accountCPUSample{}, accountCPUSample{}, false
	}
	newer = samples[len(samples)-1]
	bestIdx := -1
	bestScore := time.Duration(0)
	for i := len(samples) - 1; i >= 0; i-- {
		span := newer.At.Sub(samples[i].At)
		if span < min {
			continue
		}
		if span > max {
			break
		}
		score := span - preferred
		if score < 0 {
			score = -score
		}
		if bestIdx < 0 || score < bestScore {
			bestIdx, bestScore = i, score
		}
	}
	if bestIdx < 0 {
		return accountCPUSample{}, accountCPUSample{}, false
	}
	return samples[bestIdx], newer, true
}

// parseCgroupSelf 解析 /proc/self/cgroup。cgroup v1 每行按控制器列出，v2 的
// 控制器列为空；两个版本可能同时出现（混合挂载），因此两个结果都返回。
func parseCgroupSelf(contents string) (v1 map[string]string, v2 string) {
	v1 = map[string]string{}
	for _, line := range strings.Split(contents, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, ":", 3)
		if len(parts) != 3 {
			continue
		}
		controllers := parts[1]
		path := strings.TrimSpace(parts[2])
		if controllers == "" {
			if v2 == "" {
				v2 = path
			}
			continue
		}
		for _, name := range strings.Split(controllers, ",") {
			name = strings.TrimSpace(name)
			if name != "" {
				v1[name] = path
			}
		}
	}
	return v1, v2
}

// accountCgroupPath 从进程所在 cgroup 路径里取出“账户根”：v1/v2 的登录用户都在
// user.slice/user-<uid>.slice 下，它的父级统计的是该账户全部进程（含 deluge 等），
// 而不是 agent 自己那个 session scope。
func accountCgroupPath(rel string) string {
	segments := strings.Split(strings.Trim(rel, "/"), "/")
	for i, segment := range segments {
		if strings.HasPrefix(segment, "user-") && strings.HasSuffix(segment, ".slice") {
			return "/" + strings.Join(segments[:i+1], "/")
		}
	}
	return "/" + strings.Trim(rel, "/")
}

// parseCPUMax 解析 cgroup v2 的 cpu.max（"$MAX $PERIOD"，MAX 可为 "max"），
// 返回折算核数与是否真的设了配额。
func parseCPUMax(contents string) (float64, bool) {
	fields := strings.Fields(contents)
	if len(fields) == 0 || strings.EqualFold(fields[0], "max") {
		return 0, false
	}
	quota, err := strconv.ParseFloat(fields[0], 64)
	if err != nil || quota <= 0 {
		return 0, false
	}
	period := 100000.0
	if len(fields) > 1 {
		if parsed, err := strconv.ParseFloat(fields[1], 64); err == nil && parsed > 0 {
			period = parsed
		}
	}
	return quota / period, true
}

// parseKeyUintField 读取 "key value" 形式的文件（cpu.stat、memory.stat）中的某一项。
func parseKeyUintField(contents, key string) (uint64, bool) {
	for _, line := range strings.Split(contents, "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 || fields[0] != key {
			continue
		}
		value, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil {
			return 0, false
		}
		return value, true
	}
	return 0, false
}

// parseQuotaSize 解析 quota 输出的容量字段（"146M"、"1001G"、"-"、"0"）。
// quota 的 -s 输出是 1024 进制并做四舍五入，因此结果用于展示足够、用于核对账目不够。
func parseQuotaSize(raw string) (uint64, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "-" {
		return 0, false
	}
	multiplier := uint64(1)
	last := raw[len(raw)-1]
	switch last {
	case 'k', 'K':
		multiplier, raw = 1<<10, raw[:len(raw)-1]
	case 'm', 'M':
		multiplier, raw = 1<<20, raw[:len(raw)-1]
	case 'g', 'G':
		multiplier, raw = 1<<30, raw[:len(raw)-1]
	case 't', 'T':
		multiplier, raw = 1<<40, raw[:len(raw)-1]
	case 'p', 'P':
		multiplier, raw = 1<<50, raw[:len(raw)-1]
	}
	value, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || value < 0 {
		return 0, false
	}
	return uint64(value * float64(multiplier)), true
}

// parseQuotaOutput 从 `quota -s` 的输出里取出指定设备的用量与硬限。
// 行格式：Filesystem  space  quota  limit  [grace]  files  quota  limit  [grace]；
// 未超限时 grace 列整体缺省，只影响后面的 inode 列，前三个容量列位置固定。
// 未设限额的列输出 "-"，按 0 处理，不能跳过，否则后面的 files 数会被当成容量。
func parseQuotaOutput(contents, device string) (totalBytes, usedBytes uint64, ok bool) {
	for _, line := range strings.Split(contents, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 4 {
			continue
		}
		fs := fields[0]
		if fs == "Filesystem" || !strings.HasPrefix(fs, "/") {
			continue
		}
		if device != "" && fs != device {
			continue
		}
		used, usedOK := parseQuotaSize(fields[1])
		if !usedOK {
			continue
		}
		soft, softOK := parseQuotaOptionalSize(fields[2])
		hard, hardOK := parseQuotaOptionalSize(fields[3])
		if !softOK || !hardOK {
			continue
		}
		total := hard
		if total == 0 {
			total = soft
		}
		if total == 0 || total < used {
			continue
		}
		return total, used, true
	}
	return 0, 0, false
}

func parseQuotaOptionalSize(raw string) (uint64, bool) {
	if raw == "-" {
		return 0, true
	}
	return parseQuotaSize(raw)
}
