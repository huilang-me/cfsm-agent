package cfprobe

import (
	"bufio"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type cpuTimes struct {
	Total uint64
	Idle  uint64
}

type gpuMetric struct {
	Name     string `json:"name"`
	Info     any    `json:"info"`
	ID       string `json:"id"`
	MemUsed  any    `json:"mem_used,omitempty"`
	MemTotal any    `json:"mem_total,omitempty"`
	SMClock  any    `json:"sm_clock,omitempty"`
	Power    any    `json:"power,omitempty"`
}

const bytesPerMiB = 1024 * 1024

func uintString(v uint64) string {
	return strconv.FormatUint(v, 10)
}

func intString(v int) string {
	if v < 0 {
		v = 0
	}
	return strconv.Itoa(v)
}

func floatString(v float64) string {
	if v < 0 {
		v = 0
	}
	if v > 100 {
		v = 100
	}
	return strconv.FormatFloat(v, 'f', 2, 64)
}

func cpuUsagePercent(prev, current cpuTimes) (float64, bool) {
	if current.Total < prev.Total || current.Idle < prev.Idle {
		return 0, false
	}
	totalDelta := current.Total - prev.Total
	idleDelta := current.Idle - prev.Idle
	if totalDelta == 0 || idleDelta > totalDelta {
		return 0, false
	}
	return float64(totalDelta-idleDelta) / float64(totalDelta) * 100, true
}

func cpuPercentString(v float64) string {
	return floatString(v)
}

func diskUsageMBFromBlocks(blocks, bfree uint64, bsize int64) (uint64, uint64, bool) {
	if bsize <= 0 || blocks < bfree {
		return 0, 0, false
	}
	total := blocks * uint64(bsize) / bytesPerMiB
	used := (blocks - bfree) * uint64(bsize) / bytesPerMiB
	return total, used, total > 0
}

// diskUsageEntry is one mounted filesystem counted towards disk capacity and
// usage. overlayView marks a container overlayfs mount, whose statfs reports
// the backing filesystem's block counts while carrying its own f_fsid.
type diskUsageEntry struct {
	total       uint64
	used        uint64
	device      DiskDeviceRef
	hasDevice   bool
	overlayView bool
	fsidKeys    []string
}

func isOverlayViewMount(fsType string) bool {
	return strings.HasPrefix(strings.ToLower(fsType), "overlay")
}

// dropOverlayViewDuplicates removes overlayfs views that mirror a real block
// device already counted.
//
// Inside a container the root ("/") is an overlayfs view: statfs passes through
// the backing filesystem's block counts, but the kernel synthesizes a different
// f_fsid, so fsid dedup cannot fold it into a bind mount of the same disk (for
// example a -v volume at "/data"). The disk then shows up twice. Matching on
// identical total+used is safe because only an overlay entry is ever dropped,
// and only when a real block device reports exactly the same numbers; an
// overlay whose backing disk is not otherwise mounted (multi-disk host) is
// still counted on its own.
func dropOverlayViewDuplicates(entries map[string]diskUsageEntry) {
	realCapacity := make(map[[2]uint64]struct{}, len(entries))
	realFsids := make(map[string]struct{}, len(entries))
	for _, entry := range entries {
		if entry.overlayView {
			continue
		}
		for _, fsid := range entry.fsidKeys {
			if fsid != "" {
				realFsids[fsid] = struct{}{}
			}
		}
		if !entry.hasDevice || entry.device.Major == 0 {
			continue
		}
		realCapacity[[2]uint64{entry.total, entry.used}] = struct{}{}
	}
	for key, entry := range entries {
		if !entry.overlayView {
			continue
		}
		matchedFsid := false
		for _, fsid := range entry.fsidKeys {
			if fsid != "" {
				if _, ok := realFsids[fsid]; ok {
					matchedFsid = true
					break
				}
			}
		}
		if matchedFsid {
			delete(entries, key)
			continue
		}
		if _, ok := realCapacity[[2]uint64{entry.total, entry.used}]; ok {
			delete(entries, key)
		}
	}
}

func memoryUsedMBFromKB(total, available, free, buffers, cached uint64) uint64 {
	if available == 0 {
		available = free + buffers + cached
	}
	if total < available {
		return 0
	}
	return (total - available) / 1024
}

func swapUsedMBFromKB(total, free uint64) uint64 {
	if total < free {
		return 0
	}
	return (total - free) / 1024
}

func shouldIncludeNetInterface(name string, wanted map[string]bool) bool {
	if isExcludedNetInterface(name) {
		return false
	}
	if len(wanted) == 0 {
		return true
	}
	for pattern := range wanted {
		if pattern == name {
			return true
		}
		if matched, err := filepath.Match(pattern, name); err == nil && matched {
			return true
		}
	}
	return false
}

func isExcludedNetInterface(name string) bool {
	for _, prefix := range []string{
		"br", "cni", "docker", "podman", "flannel", "lo", "veth", "virbr", "vmbr", "tap", "fwbr", "fwpr",
		"tailscale", "tun", "wg", "wireguard", "ipsec", "gre", "gretap", "ipip", "sit", "ip6tnl", "zerotier",
	} {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}

func readSmallFile(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

func scanFile(path string, fn func(string)) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		fn(scanner.Text())
	}
	return scanner.Err()
}

func parseFirstUint(raw string) uint64 {
	fields := strings.Fields(raw)
	if len(fields) == 0 {
		return 0
	}
	n, _ := strconv.ParseUint(fields[0], 10, 64)
	return n
}

const (
	nvidiaSMILegacyTail = 1
	nvidiaSMIDetailTail = 5
)

func detectGPUInfo() any {
	if commandExists("nvidia-smi") {
		out := commandOutput("nvidia-smi", "--query-gpu=index,name,utilization.gpu,memory.used,memory.total,clocks.sm,power.draw", "--format=csv,noheader,nounits")
		if info := parseNvidiaSMI(out, nvidiaSMIDetailTail); len(info) > 0 {
			return info
		}
		out = commandOutput("nvidia-smi", "--query-gpu=index,name,utilization.gpu", "--format=csv,noheader,nounits")
		if info := parseNvidiaSMI(out, nvidiaSMILegacyTail); len(info) > 0 {
			return info
		}
	}
	if commandExists("rocm-smi") {
		out := commandOutput("rocm-smi", "--showproductname", "--showuse")
		if strings.TrimSpace(out) != "" {
			return []gpuMetric{{Name: "AMD ROCm GPU", Info: 0, ID: "0"}}
		}
	}
	return nil
}

func parseNvidiaSMI(out string, numericTail int) []gpuMetric {
	var gpus []gpuMetric
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.Split(line, ",")
		if numericTail < 1 || len(parts) < numericTail+2 {
			continue
		}
		id := strings.TrimSpace(parts[0])
		name := strings.TrimSpace(strings.Join(parts[1:len(parts)-numericTail], ","))
		tail := parts[len(parts)-numericTail:]
		gpu := gpuMetric{Name: name, Info: parseNvidiaFloat(tail[0]), ID: id}
		if numericTail >= nvidiaSMIDetailTail {
			gpu.MemUsed = parseNvidiaFloat(tail[1])
			gpu.MemTotal = parseNvidiaFloat(tail[2])
			gpu.SMClock = parseNvidiaFloat(tail[3])
			gpu.Power = parseNvidiaFloat(tail[4])
		}
		gpus = append(gpus, gpu)
	}
	return gpus
}

func parseNvidiaFloat(raw string) any {
	raw = strings.TrimSpace(raw)
	raw = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(raw, "["), "]"))
	if raw == "" || strings.EqualFold(raw, "N/A") || strings.EqualFold(raw, "NOT SUPPORTED") {
		return nil
	}
	n, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return nil
	}
	return n
}

// drmDriverNames maps a kernel DRM platform driver to a readable GPU name.
// Only drivers of integrated (non-PCI) GPUs are listed; anything else is left
// to the existing nvidia-smi / rocm-smi detection and is skipped here.
var drmDriverNames = map[string]string{
	"msm":      "Qualcomm Adreno",
	"panfrost": "ARM Mali",
	"panthor":  "ARM Mali",
	"lima":     "ARM Mali",
	"v3d":      "Broadcom VideoCore",
	"vc4":      "Broadcom VideoCore",
	"etnaviv":  "Vivante GPU",
	"powervr":  "PowerVR",
}

func drmGPUName(driver string) (string, bool) {
	name, ok := drmDriverNames[driver]
	return name, ok
}

// isDRMCardEntry accepts only real card nodes (card0, card1, ...). The same
// sysfs directory also holds connector nodes such as card0-HDMI-A-1, which
// share the device and must not be counted as separate GPUs.
func isDRMCardEntry(name string) bool {
	idx := strings.TrimPrefix(name, "card")
	if idx == "" || len(idx) == len(name) {
		return false
	}
	for _, c := range idx {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// isGPUDevfreqEntry matches devfreq nodes whose name identifies a GPU.
func isGPUDevfreqEntry(name string) bool {
	return strings.Contains(strings.ToLower(name), "gpu")
}

// parseGPUBusyPercent feeds a sysfs busy percentage into the existing Info
// field. Unreadable values are omitted rather than guessed.
func parseGPUBusyPercent(raw string) any {
	v, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return nil
	}
	return roundMetric(clampMetric(v, 0, 100))
}

// devfreqFreqMHz converts a devfreq cur_freq value (Hz) into the MHz unit used
// by the existing sm_clock field. Missing or zero values stay absent.
func devfreqFreqMHz(raw string) any {
	hz, err := strconv.ParseUint(strings.TrimSpace(raw), 10, 64)
	if err != nil || hz == 0 {
		return nil
	}
	return roundMetric(float64(hz) / 1e6)
}

func metricsToMap(m Metrics) map[string]any {
	return map[string]any{
		"cpu":            m.CPU,
		"scope":          m.scope(),
		"ram_total":      m.RAMTotal,
		"ram_used":       m.RAMUsed,
		"swap_total":     m.SwapTotal,
		"swap_used":      m.SwapUsed,
		"disk_total":     m.DiskTotal,
		"disk_used":      m.DiskUsed,
		"disk":           m.Disk,
		"load_avg":       m.LoadAvg,
		"boot_time":      m.BootTime,
		"net_rx":         m.NetRX,
		"net_tx":         m.NetTX,
		"net_rx_monthly": m.NetRXMonthly,
		"net_tx_monthly": m.NetTXMonthly,
		"net_in_speed":   m.NetInSpeed,
		"net_out_speed":  m.NetOutSpeed,
		"os":             m.OS,
		"arch":           m.Arch,
		"kernel_version": m.Kernel,
		"cpu_info":       m.CPUInfo,
		"cpu_cores":      m.CPUCores,
		"gpu_info":       m.GPUInfo,
		"processes":      m.Processes,
		"tcp_conn":       m.TCPConn,
		"udp_conn":       m.UDPConn,
		"ip_v4":          m.IPv4,
		"ip_v6":          m.IPv6,
		"ping_ct":        m.PingCT,
		"ping_cu":        m.PingCU,
		"ping_cm":        m.PingCM,
		"ping_bd":        m.PingBD,
		"ping_node_1":    m.PingNode1,
		"ping_node_2":    m.PingNode2,
		"ping_node_3":    m.PingNode3,
		"ping_node_4":    m.PingNode4,
		"loss_ct":        m.LossCT,
		"loss_cu":        m.LossCU,
		"loss_cm":        m.LossCM,
		"loss_bd":        m.LossBD,
		"loss_node_1":    m.LossNode1,
		"loss_node_2":    m.LossNode2,
		"loss_node_3":    m.LossNode3,
		"loss_node_4":    m.LossNode4,
	}
}

func diskIOStatsFromCounters(prev, current DiskIOCounters, elapsedSeconds float64) DiskIOStats {
	if elapsedSeconds <= 0 || prev.DeviceCount == 0 || current.DeviceCount == 0 {
		return DiskIOStats{}
	}
	if prev.Fingerprint != "" && current.Fingerprint != "" && prev.Fingerprint != current.Fingerprint {
		return DiskIOStats{}
	}

	readBytes := counterDelta(prev.ReadBytes, current.ReadBytes)
	writeBytes := counterDelta(prev.WriteBytes, current.WriteBytes)
	readOps := counterDelta(prev.ReadOps, current.ReadOps)
	writeOps := counterDelta(prev.WriteOps, current.WriteOps)
	readTime := counterDelta(prev.ReadTimeMS, current.ReadTimeMS)
	writeTime := counterDelta(prev.WriteTimeMS, current.WriteTimeMS)
	ioTicks := counterDelta(prev.IOTicksMS, current.IOTicksMS)

	totalOps := readOps + writeOps
	await := 0.0
	if totalOps > 0 {
		await = float64(readTime+writeTime) / float64(totalOps)
	}

	deviceCount := current.DeviceCount
	if deviceCount < 1 {
		deviceCount = 1
	}
	util := float64(ioTicks) / elapsedSeconds / 10 / float64(deviceCount)

	return DiskIOStats{
		ReadBps:   uint64(float64(readBytes) / elapsedSeconds),
		WriteBps:  uint64(float64(writeBytes) / elapsedSeconds),
		ReadIOPS:  roundMetric(float64(readOps) / elapsedSeconds),
		WriteIOPS: roundMetric(float64(writeOps) / elapsedSeconds),
		AwaitMS:   roundMetric(await),
		Util:      roundMetric(clampMetric(util, 0, 100)),
	}
}

func counterDelta(prev, current uint64) uint64 {
	if current < prev {
		return 0
	}
	return current - prev
}

func roundMetric(v float64) float64 {
	if v < 0 {
		return 0
	}
	return math.Round(v*100) / 100
}

func clampMetric(v, minValue, maxValue float64) float64 {
	if v < minValue {
		return minValue
	}
	if v > maxValue {
		return maxValue
	}
	return v
}

func sampleMetricsToMap(m Metrics) map[string]any {
	return map[string]any{
		"cpu":           m.CPU,
		"ram_total":     m.RAMTotal,
		"ram_used":      m.RAMUsed,
		"swap_total":    m.SwapTotal,
		"swap_used":     m.SwapUsed,
		"net_in_speed":  m.NetInSpeed,
		"net_out_speed": m.NetOutSpeed,
	}
}

func fallbackArch() string {
	return nativeArch()
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}
