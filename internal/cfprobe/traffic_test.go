package cfprobe

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestReadMonthlyTrafficTotals(t *testing.T) {
	now := time.Date(2026, time.October, 22, 12, 0, 0, 0, time.FixedZone("UTC+8", 8*60*60))
	currentPeriod := periodStartTS(now, 1)
	previousPeriod := periodStartTS(now.AddDate(0, -1, 0), 1)
	for _, tt := range []struct {
		name        string
		resetDay    int
		periodStart int64
		lastCheck   int64
		iface       string
		wantRX      uint64
		wantTX      uint64
	}{
		{"current period", 1, currentPeriod, now.Unix(), "eth0", 500, 600},
		{"previous period", 1, previousPeriod, now.AddDate(0, -1, 0).Unix(), "eth0", 0, 0},
		{"different interface", 1, currentPeriod, now.Unix(), "eth1", 0, 0},
		{"uninitialized state", 1, currentPeriod, 0, "eth0", 0, 0},
		{"no reset", 0, previousPeriod, now.AddDate(0, -1, 0).Unix(), "eth0", 500, 600},
		{"legacy current period", 1, 0, now.Unix(), "eth0", 500, 600},
		{"legacy previous period", 1, 0, now.AddDate(0, -1, 0).Unix(), "eth0", 0, 0},
		{"legacy local midnight", 1, 0, time.Date(2026, time.October, 1, 0, 30, 0, 0, now.Location()).Unix(), "eth0", 500, 600},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "traffic.dat")
			st := trafficState{RXPrev: 100, TXPrev: 200, RXPeriod: 500, TXPeriod: 600, LastCheck: tt.lastCheck, PeriodStart: tt.periodStart, Interface: tt.iface}
			if err := writeTrafficState(path, st); err != nil {
				t.Fatal(err)
			}
			rx, tx := readMonthlyTrafficTotals(path, tt.resetDay, "eth0", now)
			if rx != tt.wantRX || tx != tt.wantTX {
				t.Fatalf("totals=%d/%d, want %d/%d", rx, tx, tt.wantRX, tt.wantTX)
			}
			if got := readTrafficState(path); got != st {
				t.Fatalf("read changed persisted state: %+v", got)
			}
		})
	}
	path := filepath.Join(t.TempDir(), "missing", "traffic.dat")
	if rx, tx := readMonthlyTrafficTotals(path, 1, "eth0", now); rx != 0 || tx != 0 {
		t.Fatalf("missing state returned totals=%d/%d", rx, tx)
	}
	if _, err := os.Stat(filepath.Dir(path)); !os.IsNotExist(err) {
		t.Fatalf("read created a directory or failed unexpectedly: %v", err)
	}
}

func TestMonthlyTrafficReportsCheckpointFailure(t *testing.T) {
	for _, initialized := range []bool{false, true} {
		path := filepath.Join(t.TempDir(), "traffic.dat")
		if initialized {
			if err := writeTrafficState(path, trafficState{RXPrev: 100, RXPeriod: 500, LastCheck: 1}); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Mkdir(path+".tmp", 0o700); err != nil {
			t.Fatal(err)
		}
		if _, _, err := calcMonthlyTraffic(path, NetBytes{RX: 110}, 0, ""); err == nil {
			t.Fatal("checkpoint failure was discarded")
		}
		if initialized {
			st := readTrafficState(path)
			if st.RXPrev != 100 || st.RXPeriod != 500 {
				t.Fatalf("failed checkpoint overwrote persisted state: %+v", st)
			}
		}
	}
}

func TestPeriodStartTSClampsResetDay(t *testing.T) {
	now := time.Date(2026, time.February, 15, 12, 0, 0, 0, time.UTC)
	got := time.Unix(periodStartTS(now, 31), 0).UTC()
	want := time.Date(2026, time.January, 31, 0, 0, 0, 0, time.UTC)
	if !got.Equal(want) {
		t.Fatalf("got %s, want %s", got, want)
	}
}

func TestPeriodStartTSRollsMissingResetDayToNextMonth(t *testing.T) {
	now := time.Date(2026, time.April, 30, 12, 0, 0, 0, time.UTC)
	got := time.Unix(periodStartTS(now, 31), 0).UTC()
	want := time.Date(2026, time.March, 31, 0, 0, 0, 0, time.UTC)
	if !got.Equal(want) {
		t.Fatalf("got %s, want %s", got, want)
	}
}

func TestPeriodStartTSNoReset(t *testing.T) {
	if got := periodStartTS(time.Date(2026, time.August, 4, 0, 0, 0, 0, time.UTC), 0); got != 0 {
		t.Fatalf("got %d, want 0", got)
	}
}

func TestCalcMonthlyTrafficSourceFingerprintRebase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "traffic.dat")
	now := time.Date(2026, time.December, 15, 12, 0, 0, 0, time.UTC)

	// 模拟旧版无 SOURCE_FP 的持久化基线（已有 10 MiB / 5 MiB 月流量）
	oldRX := uint64(100) * 1024 * bytesPerMiB
	oldTX := uint64(50) * 1024 * bytesPerMiB
	if _, _, err := calcMonthlyTrafficAt(path, NetBytes{RX: oldRX, TX: oldTX}, 1, "", now); err != nil {
		t.Fatalf("init old baseline: %v", err)
	}
	rx1, tx1, err := calcMonthlyTrafficAt(path, NetBytes{RX: oldRX + 10*bytesPerMiB, TX: oldTX + 5*bytesPerMiB}, 1, "", now.Add(time.Minute))
	if err != nil {
		t.Fatalf("accumulate old baseline: %v", err)
	}
	if rx1 != 10*bytesPerMiB || tx1 != 5*bytesPerMiB {
		t.Fatalf("unexpected pre-upgrade monthly: rx=%d tx=%d", rx1, tx1)
	}

	// 升级到新采集源且新纳入一张带 500 GiB 存量的虚拟网卡：保留 10 MiB / 5 MiB，不产生假增量
	fp := formatWindowsInterfaceFingerprint([]string{"{guid-a}", "{guid-b}"})
	jumpRX := oldRX + 500*1024*bytesPerMiB
	jumpTX := oldTX + 200*1024*bytesPerMiB
	rx2, tx2, err := calcMonthlyTrafficAt(path, NetBytes{RX: jumpRX, TX: jumpTX, Fingerprint: fp}, 1, "", now.Add(2*time.Minute))
	if err != nil {
		t.Fatalf("rebase on source change: %v", err)
	}
	if rx2 != 10*bytesPerMiB || tx2 != 5*bytesPerMiB {
		t.Fatalf("upgrade polluted monthly traffic: got rx=%d tx=%d, want 10MiB/5MiB", rx2, tx2)
	}
	// 验证持久化 SOURCE_FP 往返读取无损
	if st := readTrafficState(path); st.SourceFP != fp {
		t.Fatalf("persisted SourceFP = %q, want %q", st.SourceFP, fp)
	}

	// 同一指纹下后续正常增长 3 MiB / 2 MiB
	rx3, tx3, err := calcMonthlyTrafficAt(path, NetBytes{RX: jumpRX + 3*bytesPerMiB, TX: jumpTX + 2*bytesPerMiB, Fingerprint: fp}, 1, "", now.Add(3*time.Minute))
	if err != nil {
		t.Fatalf("normal delta after rebase: %v", err)
	}
	if rx3 != 13*bytesPerMiB || tx3 != 7*bytesPerMiB {
		t.Fatalf("unexpected post-rebase monthly: got rx=%d tx=%d", rx3, tx3)
	}
}

func TestCalcMonthlyTrafficPeriodZeroRollover(t *testing.T) {
	nov := time.Date(2026, time.November, 20, 12, 0, 0, 0, time.UTC)
	dec := time.Date(2026, time.December, 5, 12, 0, 0, 0, time.UTC)

	// 1. PeriodStart==0 旧状态跨账期常规累加：应只保留本次增量，清零旧账期累计
	path1 := filepath.Join(t.TempDir(), "traffic-normal.dat")
	if err := writeTrafficState(path1, trafficState{
		RXPrev:      1000,
		TXPrev:      2000,
		RXPeriod:    500 * bytesPerMiB,
		TXPeriod:    300 * bytesPerMiB,
		LastCheck:   nov.Unix(),
		PeriodStart: 0,
	}); err != nil {
		t.Fatal(err)
	}
	rx, tx, err := calcMonthlyTrafficAt(path1, NetBytes{RX: 1500, TX: 2800}, 1, "", dec)
	if err != nil {
		t.Fatal(err)
	}
	if rx != 500 || tx != 800 {
		t.Fatalf("period-zero rollover normal delta = %d/%d, want 500/800", rx, tx)
	}

	// 2. PeriodStart==0 旧状态跨账期且 SOURCE_FP 变化：应清零旧账期累计并重建基线
	path2 := filepath.Join(t.TempDir(), "traffic-rebase.dat")
	if err := writeTrafficState(path2, trafficState{
		RXPrev:      1000,
		TXPrev:      2000,
		RXPeriod:    500 * bytesPerMiB,
		TXPeriod:    300 * bytesPerMiB,
		LastCheck:   nov.Unix(),
		PeriodStart: 0,
	}); err != nil {
		t.Fatal(err)
	}
	fp := formatWindowsInterfaceFingerprint([]string{"{a}"})
	rx, tx, err = calcMonthlyTrafficAt(path2, NetBytes{RX: 999999, TX: 888888, Fingerprint: fp}, 1, "", dec)
	if err != nil {
		t.Fatal(err)
	}
	if rx != 0 || tx != 0 {
		t.Fatalf("period-zero rollover rebase = %d/%d, want 0/0", rx, tx)
	}
}

func TestApplyTrafficCorrectionAcrossPeriods(t *testing.T) {
	path := filepath.Join(t.TempDir(), "traffic.dat")
	nov := time.Date(2026, time.November, 28, 23, 0, 0, 0, time.UTC)
	dec1 := time.Date(2026, time.December, 1, 0, 5, 0, 0, time.UTC)
	fp := formatWindowsInterfaceFingerprint([]string{"{a}"})

	// 11 月存在旧账期 checkpoint
	if _, _, err := calcMonthlyTrafficAt(path, NetBytes{RX: 1000, TX: 2000, Fingerprint: fp}, 1, "", nov); err != nil {
		t.Fatal(err)
	}

	// 12 月 1 日在新账期首次 checkpoint 之前收到流量校正（设为 10 GiB / 5 GiB）
	if err := applyTrafficCorrectionAt(path, NetBytes{RX: 5000, TX: 6000, Fingerprint: fp}, "", 1, "10", "5", dec1); err != nil {
		t.Fatal(err)
	}
	wantRX := uint64(10) * 1024 * 1024 * 1024
	wantTX := uint64(5) * 1024 * 1024 * 1024

	// 校正必须写入 12 月 PeriodStart，否则无新样本恢复读取或下一次采样会误判 rollover 清零
	rxRead, txRead := readMonthlyTrafficTotals(path, 1, "", dec1.Add(time.Minute))
	if rxRead != wantRX || txRead != wantTX {
		t.Fatalf("readMonthlyTrafficTotals dropped correction: got %d/%d, want %d/%d", rxRead, txRead, wantRX, wantTX)
	}

	rxNext, txNext, err := calcMonthlyTrafficAt(path, NetBytes{RX: 5500, TX: 6200, Fingerprint: fp}, 1, "", dec1.Add(2*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if rxNext != wantRX+500 || txNext != wantTX+200 {
		t.Fatalf("calcMonthlyTrafficAt dropped correction: got %d/%d, want %d/%d", rxNext, txNext, wantRX+500, wantTX+200)
	}
}
