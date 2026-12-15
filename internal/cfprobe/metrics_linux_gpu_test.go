//go:build linux

package cfprobe

import (
	"os"
	"path/filepath"
	"testing"
)

func setTestSysfsRoots(t *testing.T) (string, string) {
	t.Helper()
	oldDRM, oldDevfreq := drmRoot, devfreqRoot
	drm, devfreq := t.TempDir(), t.TempDir()
	drmRoot, devfreqRoot = drm, devfreq
	t.Cleanup(func() { drmRoot, devfreqRoot = oldDRM, oldDevfreq })
	return drm, devfreq
}

func writeSysfsFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func makeDRMCard(t *testing.T, root, name, driver string) string {
	t.Helper()
	deviceDir := filepath.Join(root, name, "device")
	if err := os.MkdirAll(deviceDir, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join("../../../bus/platform/drivers", driver)
	if err := os.Symlink(link, filepath.Join(deviceDir, "driver")); err != nil {
		t.Fatal(err)
	}
	return deviceDir
}

func TestDRMGPUInfoDetectsIntegratedGPUFromSysfs(t *testing.T) {
	drm, devfreq := setTestSysfsRoots(t)
	deviceDir := makeDRMCard(t, drm, "card0", "panfrost")
	writeSysfsFile(t, filepath.Join(deviceDir, "gpu_busy_percent"), "42")

	// Connector nodes share the device but must not become extra GPUs.
	connector := filepath.Join(drm, "card0-HDMI-A-1")
	if err := os.MkdirAll(connector, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(linkTo(deviceDir, connector), filepath.Join(connector, "driver")); err != nil {
		t.Fatal(err)
	}

	// A second card node pointing at the same device is deduplicated.
	if err := os.MkdirAll(filepath.Join(drm, "card1"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(deviceDir, filepath.Join(drm, "card1", "device")); err != nil {
		t.Fatal(err)
	}

	// Unknown (PCI) drivers are ignored.
	makeDRMCard(t, drm, "card2", "nouveau")

	gpuNode := filepath.Join(devfreq, "ffb000000.gpu")
	if err := os.MkdirAll(gpuNode, 0o755); err != nil {
		t.Fatal(err)
	}
	writeSysfsFile(t, filepath.Join(gpuNode, "cur_freq"), "400000000")
	writeSysfsFile(t, filepath.Join(gpuNode, "busy_percent"), "12")
	ddrNode := filepath.Join(devfreq, "ddr")
	if err := os.MkdirAll(ddrNode, 0o755); err != nil {
		t.Fatal(err)
	}
	writeSysfsFile(t, filepath.Join(ddrNode, "cur_freq"), "1000000")

	got, ok := drmGPUInfo().([]gpuMetric)
	if !ok || len(got) != 1 {
		t.Fatalf("got %#v, want exactly one GPU", drmGPUInfo())
	}
	gpu := got[0]
	if gpu.Name != "ARM Mali" || gpu.ID != "0" {
		t.Fatalf("got name %q id %q, want ARM Mali / 0", gpu.Name, gpu.ID)
	}
	if gpu.Info != float64(42) {
		t.Fatalf("got info %v, want device gpu_busy_percent 42", gpu.Info)
	}
	if gpu.SMClock != float64(400) {
		t.Fatalf("got sm_clock %v, want 400 MHz", gpu.SMClock)
	}
	if gpu.MemUsed != nil || gpu.MemTotal != nil || gpu.Power != nil {
		t.Fatalf("unexpected detail fields: %+v", gpu)
	}
}

func TestDRMGPUInfoFallsBackToDevfreqBusyAndOmitsMissingFreq(t *testing.T) {
	drm, devfreq := setTestSysfsRoots(t)
	makeDRMCard(t, drm, "card0", "msm")
	node := filepath.Join(devfreq, "gpu")
	if err := os.MkdirAll(node, 0o755); err != nil {
		t.Fatal(err)
	}
	writeSysfsFile(t, filepath.Join(node, "busy_percent"), "23")

	got, ok := drmGPUInfo().([]gpuMetric)
	if !ok || len(got) != 1 {
		t.Fatalf("got %#v, want exactly one GPU", drmGPUInfo())
	}
	if got[0].Info != float64(23) {
		t.Fatalf("got info %v, want devfreq busy_percent 23", got[0].Info)
	}
	if got[0].SMClock != nil {
		t.Fatalf("got sm_clock %v, want omitted when cur_freq is missing", got[0].SMClock)
	}
}

func TestDRMGPUInfoNoMatchingGPU(t *testing.T) {
	drm, _ := setTestSysfsRoots(t)
	makeDRMCard(t, drm, "card0", "simpledrm")
	if got := drmGPUInfo(); got != nil {
		t.Fatalf("got %#v, want nil for unknown drivers", got)
	}
}

func TestDRMGPUInfoAcceptsSymlinkedClassEntries(t *testing.T) {
	// Real sysfs class entries are symlinks to the underlying devices. Using
	// DirEntry.IsDir() here would silently skip every card and devfreq node.
	drm, devfreq := setTestSysfsRoots(t)
	realRoot := t.TempDir()

	deviceDir := filepath.Join(realRoot, "ffb000000.gpu")
	if err := os.MkdirAll(deviceDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../../../bus/platform/drivers/panfrost", filepath.Join(deviceDir, "driver")); err != nil {
		t.Fatal(err)
	}
        writeSysfsFile(t, filepath.Join(deviceDir, "gpu_busy_percent"), "61")
        // Mirror /sys/class/drm/cardN: the class entry links to a card
        // directory whose "device" entry links to the underlying GPU device.
        cardDir := filepath.Join(realRoot, "card0")
        if err := os.MkdirAll(cardDir, 0o755); err != nil {
                t.Fatal(err)
        }
        if err := os.Symlink(deviceDir, filepath.Join(cardDir, "device")); err != nil {
                t.Fatal(err)
        }
        if err := os.Symlink(cardDir, filepath.Join(drm, "card0")); err != nil {
                t.Fatal(err)
        }

	freqDir := filepath.Join(realRoot, "devfreq-ffb000000.gpu")
	if err := os.MkdirAll(freqDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeSysfsFile(t, filepath.Join(freqDir, "cur_freq"), "800000000")
	if err := os.Symlink(freqDir, filepath.Join(devfreq, "ffb000000.gpu")); err != nil {
		t.Fatal(err)
	}

	got, ok := drmGPUInfo().([]gpuMetric)
	if !ok || len(got) != 1 {
		t.Fatalf("got %#v, want exactly one GPU from symlinked sysfs entries", drmGPUInfo())
	}
	if got[0].Name != "ARM Mali" || got[0].ID != "0" {
		t.Fatalf("got name %q id %q, want ARM Mali / 0", got[0].Name, got[0].ID)
	}
	if got[0].Info != float64(61) {
		t.Fatalf("got info %v, want 61", got[0].Info)
	}
	if got[0].SMClock != float64(800) {
		t.Fatalf("got sm_clock %v, want 800 MHz", got[0].SMClock)
	}
}

// linkTo returns a relative symlink target from the connector directory to the
// card device directory, mirroring how sysfs exposes shared devices.
func linkTo(target, from string) string {
	rel, err := filepath.Rel(from, target)
	if err != nil {
		return target
	}
	return rel
}
