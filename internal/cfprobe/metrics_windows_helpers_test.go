package cfprobe

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestCombineWindowsUint64Result(t *testing.T) {
	// 60 天毫秒数：5,184,000,000 = 0x1_34FD_9000（超出 32 位 49.7 天上限）
	const sixtyDaysMS uint64 = 60 * 24 * 3600 * 1000
	lo := uintptr(sixtyDaysMS & 0xffffffff)
	hi := uintptr(sixtyDaysMS >> 32)

	if got := combineWindowsUint64Result(lo, hi, true); got != sixtyDaysMS {
		t.Fatalf("386 combine mismatch: got %d, want %d", got, sixtyDaysMS)
	}
	// 64 位断言仅在 64 位平台通过变量转换执行，保证 windows/386 测试也可顺利编译通过
	if strconv.IntSize == 64 {
		val := sixtyDaysMS
		if got := combineWindowsUint64Result(uintptr(val), 0xdeadbeef, false); got != sixtyDaysMS {
			t.Fatalf("64-bit combine mismatch: got %d, want %d", got, sixtyDaysMS)
		}
	}
}

func TestWindowsDiskMBFromFreeSpace(t *testing.T) {
	totalBytes := uint64(100) * 1024 * bytesPerMiB
	freeAvail := uint64(60) * 1024 * bytesPerMiB
	totalMB, usedMB, ok := windowsDiskMBFromFreeSpace(totalBytes, freeAvail)
	if !ok || totalMB != 100*1024 || usedMB != 40*1024 {
		t.Fatalf("unexpected quota disk usage: total=%d used=%d ok=%v", totalMB, usedMB, ok)
	}

	// 即使异常情况下 free > total，也不丢盘且不下溢
	totalMB, usedMB, ok = windowsDiskMBFromFreeSpace(100*bytesPerMiB, 120*bytesPerMiB)
	if !ok || totalMB != 100 || usedMB != 0 {
		t.Fatalf("unexpected clamped disk usage: total=%d used=%d ok=%v", totalMB, usedMB, ok)
	}
}

func TestMatchWindowsInterfaceName(t *testing.T) {
	wanted := splitInterfaceSet("Ethernet,以太网")
	if !matchWindowsInterfaceName("ethernet", wanted) {
		t.Fatalf("expected case-insensitive match for ethernet")
	}
	if !matchWindowsInterfaceName(" 以太网 ", wanted) {
		t.Fatalf("expected trimmed match for 以太网")
	}
	if matchWindowsInterfaceName("Ethernet 2", wanted) {
		t.Fatalf("unexpected match for Ethernet 2")
	}
}

func TestWindowsCPUSampler(t *testing.T) {
	var s windowsCPUSampler
	t0 := time.Date(2026, time.December, 21, 12, 0, 0, 0, time.UTC)

	// 真实窗口总量 100、忙 20（其中 User=10、System=10 已包含 IRQ，Idle=80）：
	// 不能把 Irq 再次计入分子/分母（避免错误算出 30/110 = 27.27%）
	s0 := windowsCPUSampleFromTimes(0, 0, 0)
	s1 := windowsCPUSampleFromTimes(10, 10, 80)
	if s1.Total != 100 || s1.Busy != 20 {
		t.Fatalf("windowsCPUSampleFromTimes mismatch: %+v", s1)
	}

	// 首次采样只建立基线，不把进程启动突发当成有效读数
	if pct, ok := s.observe(t0, s0); ok || pct != 0 {
		t.Fatalf("first sample should establish baseline, got pct=%v ok=%v", pct, ok)
	}

	// 过短窗口（<200ms）跳过且不覆盖基线
	if pct, ok := s.observe(t0.Add(50*time.Millisecond), windowsCPUSampleFromTimes(1, 1, 0.5)); ok || pct != 0 {
		t.Fatalf("short window should be skipped, got pct=%v ok=%v", pct, ok)
	}

	// 正常 2s 窗口应相对于 t0 计算：busy 20 / total 100 = 20%
	pct, ok := s.observe(t0.Add(2*time.Second), s1)
	if !ok || math.Abs(pct-20) > 0.01 {
		t.Fatalf("expected ~20%%, got pct=%v ok=%v", pct, ok)
	}

	// 合法零忙窗口（仅 Idle 增加）应返回 0%, true
	pct, ok = s.observe(t0.Add(4*time.Second), windowsCPUSampleFromTimes(10, 10, 180))
	if !ok || pct != 0 {
		t.Fatalf("expected 0%% valid idle window, got pct=%v ok=%v", pct, ok)
	}

	// 非法负忙差分（例如多处理器组采样路径切换）应判无效并重设基线
	if pct, ok := s.observe(t0.Add(6*time.Second), windowsCPUSampleFromTimes(5, 5, 290)); ok || pct != 0 {
		t.Fatalf("negative busy delta should be rejected, got pct=%v ok=%v", pct, ok)
	}

	// 非法 deltaBusy > deltaTotal 也应判无效而非硬夹成 100%
	if pct, ok := s.observe(t0.Add(8*time.Second), windowsCPUSample{Total: 305, Busy: 25}); ok || pct != 0 {
		t.Fatalf("busy delta exceeding total delta should be rejected, got pct=%v ok=%v", pct, ok)
	}

	// 系统时间倒退时重设基线，避免永久卡死
	if pct, ok := s.observe(t0.Add(7*time.Second), windowsCPUSampleFromTimes(20, 10, 300)); ok || pct != 0 {
		t.Fatalf("clock rollback should rebase, got pct=%v ok=%v", pct, ok)
	}
	pct, ok = s.observe(t0.Add(9*time.Second), windowsCPUSampleFromTimes(22, 10, 302))
	if !ok || math.Abs(pct-50) > 0.01 {
		t.Fatalf("expected ~50%% after clock rollback rebase, got pct=%v ok=%v", pct, ok)
	}
}

func TestFormatWindowsInterfaceFingerprint(t *testing.T) {
	fp1 := formatWindowsInterfaceFingerprint([]string{"{B}", "{A}"})
	fp2 := formatWindowsInterfaceFingerprint([]string{"{A}", "{B}"})
	if fp1 == "" || fp1 != fp2 {
		t.Fatalf("fingerprint should be order-independent: %q vs %q", fp1, fp2)
	}
	if !strings.HasPrefix(fp1, "win-iftable2:sha256:") {
		t.Fatalf("unexpected fingerprint prefix: %q", fp1)
	}
	// 即使 2000 张接口也应保持固定短长度（远低于 bufio.Scanner 64 KiB 限制）
	many := make([]string, 2000)
	for i := range many {
		many[i] = fmt.Sprintf("{%08X-0000-0000-0000-000000000000}", i)
	}
	fpMany := formatWindowsInterfaceFingerprint(many)
	if len(fpMany) != len(fp1) {
		t.Fatalf("fingerprint length should stay fixed: got %d, want %d", len(fpMany), len(fp1))
	}
}

func TestSelectWindowsInterfaces(t *testing.T) {
	loopback := windowsIfCandidate{Alias: "Loopback", GUID: "{loop}", Type: winIfTypeSoftwareLoopback, OperStatus: winIfOperStatusUp}
	filter := windowsIfCandidate{Alias: "WFP Filter", GUID: "{flt}", Type: 6, Flags: winIfFlagFilterInterface | winIfFlagHardware, OperStatus: winIfOperStatusUp}
	tunnelUp := windowsIfCandidate{Alias: "Teredo", GUID: "{tun}", Type: 131, TunnelType: 14, OperStatus: winIfOperStatusUp}
	virtUp := windowsIfCandidate{Alias: "VirtIO Net", GUID: "{virt}", Type: 6, Flags: 0, OperStatus: winIfOperStatusUp}
	virtDown := windowsIfCandidate{Alias: "VirtIO Down", GUID: "{virt-down}", Type: 6, Flags: 0, OperStatus: 2}
	hwUp := windowsIfCandidate{Alias: "Ethernet", GUID: "{eth}", Type: 6, Flags: winIfFlagHardware | winIfFlagConnectorPresent, OperStatus: winIfOperStatusUp}
	hwDown := windowsIfCandidate{Alias: "Ethernet Down", GUID: "{eth-down}", Type: 6, Flags: winIfFlagHardware | winIfFlagConnectorPresent, OperStatus: 2}

	// 1. 严格活动模式：命中活动的物理/连接器网卡
	got := selectWindowsInterfaces([]windowsIfCandidate{loopback, filter, tunnelUp, virtUp, hwUp}, nil)
	if len(got) != 1 || got[0].GUID != "{eth}" {
		t.Fatalf("strict up auto mode mismatch: %+v", got)
	}

	// 2. 断开的物理网卡不能压制活动的虚拟云网卡
	got = selectWindowsInterfaces([]windowsIfCandidate{loopback, filter, hwDown, virtUp}, nil)
	if len(got) != 1 || got[0].GUID != "{virt}" {
		t.Fatalf("down physical NIC suppressed active virtual NIC: %+v", got)
	}

	// 3. 断开的非隧道虚拟网卡不能压制唯一活动的隧道出口
	got = selectWindowsInterfaces([]windowsIfCandidate{loopback, filter, hwDown, virtDown, tunnelUp}, nil)
	if len(got) != 1 || got[0].GUID != "{tun}" {
		t.Fatalf("down interfaces suppressed active tunnel: %+v", got)
	}

	// 4. 所有网卡都暂时断开时，仍能回退命中非回环网卡，避免断网瞬间完全无接口
	got = selectWindowsInterfaces([]windowsIfCandidate{loopback, filter, hwDown, virtDown}, nil)
	if len(got) != 1 || got[0].GUID != "{eth-down}" {
		t.Fatalf("all-down fallback mismatch: %+v", got)
	}

	// 5. 显式多网卡指定（大小写不敏感、允许部分缺席，且不受 OperStatus 影响）
	got = selectWindowsInterfaces([]windowsIfCandidate{loopback, hwDown, virtUp}, splitInterfaceSet("ethernet down,Missing NIC"))
	if len(got) != 1 || got[0].GUID != "{eth-down}" {
		t.Fatalf("explicit interface match mismatch: %+v", got)
	}
}
