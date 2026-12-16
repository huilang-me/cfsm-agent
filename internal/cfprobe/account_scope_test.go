package cfprobe

import (
	"os"
	"testing"
	"time"
)

func TestNormalizeAccountScope(t *testing.T) {
	cases := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{in: "", want: accountScopeOff},
		{in: "auto", want: accountScopeAuto},
		{in: " AUTO ", want: accountScopeAuto},
		{in: "on", want: accountScopeOn},
		{in: "account", want: accountScopeOn},
		{in: "1", want: accountScopeOn},
		{in: "true", want: accountScopeOn},
		{in: "off", want: accountScopeOff},
		{in: "machine", want: accountScopeOff},
		{in: "0", want: accountScopeOff},
		{in: "false", want: accountScopeOff},
		{in: "yes", wantErr: true},
	}
	for _, tc := range cases {
		got, err := normalizeAccountScope(tc.in)
		if tc.wantErr {
			if err == nil {
				t.Fatalf("normalizeAccountScope(%q) 期望报错，却得到 %q", tc.in, got)
			}
			continue
		}
		if err != nil {
			t.Fatalf("normalizeAccountScope(%q) 报错: %v", tc.in, err)
		}
		if got != tc.want {
			t.Fatalf("normalizeAccountScope(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestAccountScopeActive(t *testing.T) {
	limited := accountLimits{
		hostCores:     14,
		hostMemBytes:  20 << 30,
		hasCPUQuota:   true,
		cpuCores:      2,
		hasMemory:     true,
		memLimitBytes: 1 << 30,
	}
	unlimited := accountLimits{
		hostCores:     14,
		hostMemBytes:  20 << 30,
		hasCPUQuota:   false,
		hasMemory:     true,
		memLimitBytes: 20 << 30, // 上限等于整机内存：没有实际限制
	}
	diskOnly := accountLimits{hasDisk: true, diskTotalBytes: 1 << 40}

	cases := []struct {
		name   string
		mode   string
		limits accountLimits
		want   bool
	}{
		{name: "auto 检测到 CPU 与内存限制", mode: accountScopeAuto, limits: limited, want: true},
		{name: "auto 无限制时保持整机视角", mode: accountScopeAuto, limits: unlimited, want: false},
		{name: "auto 只有磁盘配额不启用", mode: accountScopeAuto, limits: diskOnly, want: false},
		{name: "off 强制关闭", mode: accountScopeOff, limits: limited, want: false},
		{name: "on 有任一限制即启用", mode: accountScopeOn, limits: diskOnly, want: true},
		{name: "on 但什么都读不到时退回整机", mode: accountScopeOn, limits: accountLimits{}, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := accountScopeActive(tc.mode, tc.limits); got != tc.want {
				t.Fatalf("accountScopeActive(%q, %+v) = %v, want %v", tc.mode, tc.limits, got, tc.want)
			}
		})
	}
}

func TestAccountCPUPercent(t *testing.T) {
	// 2 核配额下 60 秒内用了 0.6 核·秒 = 0.5% 配额。
	if got, ok := accountCPUPercent(0, 600_000, 60, 2); !ok || got < 0.49 || got > 0.51 {
		t.Fatalf("accountCPUPercent = %v, ok=%v, want ~0.5", got, ok)
	}
	// 超出配额（采样窗口跨过配额调整）时封顶 100。
	if got, ok := accountCPUPercent(0, 1_000_000_000, 1, 1); !ok || got != 100 {
		t.Fatalf("accountCPUPercent 应封顶 100，得到 %v", got)
	}
	// 计数器回绕（cgroup 重建）时不产生负数。
	if _, ok := accountCPUPercent(1000, 10, 60, 2); ok {
		t.Fatal("计数器回退时应返回 ok=false")
	}
	if _, ok := accountCPUPercent(0, 10, 0, 2); ok {
		t.Fatal("elapsed=0 时应返回 ok=false")
	}
	if _, ok := accountCPUPercent(0, 10, 60, 0); ok {
		t.Fatal("cores=0 时应返回 ok=false")
	}
}

func TestAccountMemoryUsedBytes(t *testing.T) {
	if got := accountMemoryUsedBytes(1000, 400); got != 600 {
		t.Fatalf("accountMemoryUsedBytes = %d, want 600", got)
	}
	// 页缓存比用量还大时（读取瞬间的更新顺序）不能下溢。
	if got := accountMemoryUsedBytes(100, 400); got != 0 {
		t.Fatalf("accountMemoryUsedBytes = %d, want 0", got)
	}
}

func TestParseCgroupSelf(t *testing.T) {
	raw := "13:cpuset:/\n" +
		"9:cpu,cpuacct:/user.slice/user-1047.slice/session-314423.scope\n" +
		"10:freezer:/\n" +
		"12:memory:/user.slice/user-1047.slice/session-314423.scope\n"
	v1, v2 := parseCgroupSelf(raw)
	if v2 != "" {
		t.Fatalf("v1 输出不应该解析出 v2 路径: %q", v2)
	}
	for _, controller := range []string{"cpu", "cpuacct", "memory", "freezer", "cpuset"} {
		if v1[controller] != "/user.slice/user-1047.slice/session-314423.scope" && controller != "freezer" && controller != "cpuset" {
			t.Fatalf("控制器 %s 的路径 = %q", controller, v1[controller])
		}
	}
	if v1["freezer"] != "/" {
		t.Fatalf("freezer 路径 = %q, want /", v1["freezer"])
	}

	_, v2 = parseCgroupSelf("0::/user.slice/user-1047.slice/session-423.scope\n")
	if v2 != "/user.slice/user-1047.slice/session-423.scope" {
		t.Fatalf("v2 路径 = %q", v2)
	}

	if v1, v2 := parseCgroupSelf(""); len(v1) != 0 || v2 != "" {
		t.Fatalf("空输入应返回空结果，得到 %v / %q", v1, v2)
	}
}

func TestAccountCgroupPath(t *testing.T) {
	cases := []struct{ in, want string }{
		{"/user.slice/user-1047.slice/session-314423.scope", "/user.slice/user-1047.slice"},
		{"/user.slice/user-1047.slice", "/user.slice/user-1047.slice"},
		{"/user.slice/user-1047.slice/run-abc.service", "/user.slice/user-1047.slice"},
		{"/", "/"},
		{"/system.slice/cf-probe.service", "/system.slice/cf-probe.service"},
	}
	for _, tc := range cases {
		if got := accountCgroupPath(tc.in); got != tc.want {
			t.Fatalf("accountCgroupPath(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestParseCPUMax(t *testing.T) {
	if cores, limited := parseCPUMax("200000 100000"); !limited || cores != 2 {
		t.Fatalf("parseCPUMax(200000 100000) = %v, %v", cores, limited)
	}
	if cores, limited := parseCPUMax("max 100000"); limited || cores != 0 {
		t.Fatalf("max 应视为未限制，得到 %v, %v", cores, limited)
	}
	if _, limited := parseCPUMax(""); limited {
		t.Fatal("空内容应视为未限制")
	}
	if cores, limited := parseCPUMax("50000"); !limited || cores != 0.5 {
		t.Fatalf("缺少 period 时应按默认 100000 折算，得到 %v, %v", cores, limited)
	}
}

func TestParseKeyUintField(t *testing.T) {
	raw := "nr_periods 10\nnr_throttled 0\nusage_usec 123456\ninactive_file 4096\n"
	if got, ok := parseKeyUintField(raw, "usage_usec"); !ok || got != 123456 {
		t.Fatalf("usage_usec = %d, ok=%v", got, ok)
	}
	if got, ok := parseKeyUintField(raw, "inactive_file"); !ok || got != 4096 {
		t.Fatalf("inactive_file = %d, ok=%v", got, ok)
	}
	if _, ok := parseKeyUintField(raw, "missing"); ok {
		t.Fatal("不存在的键应返回 ok=false")
	}
}

func TestParseQuotaSize(t *testing.T) {
	cases := []struct {
		in   string
		want uint64
		ok   bool
	}{
		{"146M", 146 << 20, true},
		{"1001G", 1001 << 30, true},
		{"1252G", 1252 << 30, true},
		{"501k", 501 << 10, true},
		{"2T", 2 << 40, true},
		{"0", 0, true},
		{"-", 0, false},
		{"", 0, false},
		{"abc", 0, false},
	}
	for _, tc := range cases {
		got, ok := parseQuotaSize(tc.in)
		if ok != tc.ok || (ok && got != tc.want) {
			t.Fatalf("parseQuotaSize(%q) = %d, %v；want %d, %v", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

func TestParseQuotaOutput(t *testing.T) {
	// 实机 `quota -s` 输出（未超限时没有 grace 列）。
	raw := "Disk quotas for user obyz2018 (uid 1047): \n" +
		"     Filesystem  space   quota   limit   grace   files   quota   limit   grace\n" +
		"       /dev/vda    146M   1001G   1252G            8267    501k    626k\n"

	total, used, ok := parseQuotaOutput(raw, "/dev/vda")
	if !ok {
		t.Fatal("应解析出 /dev/vda 的配额")
	}
	if total != 1252<<30 || used != 146<<20 {
		t.Fatalf("total=%d used=%d，want 1252G / 146M", total, used)
	}

	// 设备不匹配时不应把别人的行当成自己的。
	if _, _, ok := parseQuotaOutput(raw, "/dev/vdb"); ok {
		t.Fatal("设备不匹配时应返回 ok=false")
	}

	// 指定设备为空时取第一行 / 开头的文件系统。
	if _, _, ok := parseQuotaOutput(raw, ""); !ok {
		t.Fatal("device 为空时应回退到第一行")
	}

	// hard limit 为 0 时用 soft 兜底。
	softOnly := "  /dev/vda    1G   2G   0   -   1000   1000   2000\n"
	if total, _, ok := parseQuotaOutput(softOnly, "/dev/vda"); !ok || total != 2<<30 {
		t.Fatalf("soft 兜底失败: total=%d ok=%v", total, ok)
	}

	// soft quota 为 "-" 时不能把 files 列（8267）当成硬限。
	noSoft := "       /dev/vda    146M   -       1252G            8267    501k    626k\n"
	if total, used, ok := parseQuotaOutput(noSoft, "/dev/vda"); !ok || total != 1252<<30 || used != 146<<20 {
		t.Fatalf("soft 为 - 时解析失败: total=%d used=%d ok=%v", total, used, ok)
	}

	if _, _, ok := parseQuotaOutput("", "/dev/vda"); ok {
		t.Fatal("空输出应返回 ok=false")
	}
}

func TestApplyAccountScopeBasicMachineFallback(t *testing.T) {
	// off 模式在任何平台上都必须保持整机值并标记 machine。
	basic := BasicStats{MemTotalMB: 20000, DiskTotalMB: 50000000}
	got := applyAccountScopeBasic(basic, accountScopeOff)
	if got.Scope != resourceScopeMach {
		t.Fatalf("Scope = %q, want %q", got.Scope, resourceScopeMach)
	}
	if got.MemTotalMB != 20000 || got.DiskTotalMB != 50000000 {
		t.Fatalf("off 模式不应改动数值: %+v", got)
	}
}

func TestAccountScopeConfigRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/config.conf"
	cfg := defaultConfig()
	cfg.ServerID = "id"
	cfg.Secret = "s"
	cfg.WorkerURL = "https://example.com/update"
	cfg.AccountScope = accountScopeOn
	if err := writeConfig(path, cfg); err != nil {
		t.Fatal(err)
	}
	got, err := readConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.AccountScope != accountScopeOn {
		t.Fatalf("AccountScope 往返后 = %q, want %q", got.AccountScope, accountScopeOn)
	}

	// 旧配置没有该键时按 off 处理，保持历史整机口径。
	legacy := dir + "/legacy.conf"
	if err := osWriteFile(legacy, "SERVER_ID=\"a\"\nSECRET=\"b\"\nWORKER_URL=\"u\"\n"); err != nil {
		t.Fatal(err)
	}
	got, err = readConfig(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if got.AccountScope != accountScopeOff {
		t.Fatalf("缺少 ACCOUNT_SCOPE 时应回退 off，得到 %q", got.AccountScope)
	}
}

func osWriteFile(path, contents string) error {
	return os.WriteFile(path, []byte(contents), 0o600)
}

// TestSelectAccountCPUWindow 覆盖“上报间隔会变”的场景：重连后可能在几秒内补一帧，
// 这时不能用那个短窗口算百分比，否则同一次负载会显示成 0% 或 100%。
func TestSelectAccountCPUWindow(t *testing.T) {
	base := time.Unix(1700000000, 0)
	samples := func(offsets ...time.Duration) []accountCPUSample {
		out := make([]accountCPUSample, 0, len(offsets))
		for i, offset := range offsets {
			out = append(out, accountCPUSample{At: base.Add(offset), Usec: uint64(i)})
		}
		return out
	}
	min, max, preferred := 10*time.Second, 90*time.Second, 60*time.Second

	// 稳定的 60s 节奏：取整段 60s。
	older, newer, ok := selectAccountCPUWindow(samples(0, 60*time.Second), min, max, preferred)
	if !ok || newer.At.Sub(older.At) != 60*time.Second {
		t.Fatalf("60s 节奏应取 60s 窗口，得到 %v, ok=%v", newer.At.Sub(older.At), ok)
	}

	// 重连后 3 秒补一帧：应跳过 3s 的窗口，取更早的 63s 窗口。
	older, newer, ok = selectAccountCPUWindow(samples(0, 60*time.Second, 63*time.Second), min, max, preferred)
	if !ok || newer.At.Sub(older.At) != 63*time.Second {
		t.Fatalf("短间隔补帧应回退到 63s 窗口，得到 %v, ok=%v", newer.At.Sub(older.At), ok)
	}

	// 历史太短（只有一个或间隔 <10s）：不给值，避免噪声被当成负载。
	if _, _, ok := selectAccountCPUWindow(samples(0), min, max, preferred); ok {
		t.Fatal("单样本不应给出窗口")
	}
	if _, _, ok := selectAccountCPUWindow(samples(0, 3*time.Second), min, max, preferred); ok {
		t.Fatal("3s 窗口不应被使用")
	}

	// 只有很老的样本（> max）：不参与计算。
	if _, _, ok := selectAccountCPUWindow(samples(0, 200*time.Second), min, max, preferred); ok {
		t.Fatal("超过 max 的窗口不应被使用")
	}

	// 多个候选时取最接近 preferred 的那个。
	older, newer, ok = selectAccountCPUWindow(
		samples(0, 30*time.Second, 60*time.Second, 62*time.Second), min, max, preferred)
	if !ok || newer.At.Sub(older.At) != 62*time.Second {
		t.Fatalf("应取最接近 60s 的窗口，得到 %v, ok=%v", newer.At.Sub(older.At), ok)
	}
}
