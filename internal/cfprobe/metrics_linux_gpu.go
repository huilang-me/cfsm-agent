//go:build linux

package cfprobe

import (
	"os"
	"path/filepath"
	"strings"
)

// Overridable in tests so the sysfs walk can run against a temporary tree.
var (
	drmRoot     = "/sys/class/drm"
	devfreqRoot = "/sys/class/devfreq"
)

type devfreqNode struct {
	name string
	dir  string
}

// detectLinuxGPUInfo keeps the existing vendor-tool path as the first choice,
// so machines with nvidia-smi / rocm-smi report exactly what they did before.
// The sysfs fallback only runs when neither tool produced a result.
func detectLinuxGPUInfo() any {
	if info := detectGPUInfo(); info != nil {
		return info
	}
	return drmGPUInfo()
}

func drmGPUInfo() any {
	cards, err := os.ReadDir(drmRoot)
	if err != nil {
		return nil
	}
	nodes := gpuDevfreqNodes()
	var gpus []gpuMetric
	seen := make(map[string]bool)
	for _, card := range cards {
		if !isDRMCardEntry(card.Name()) || !isSysfsDir(filepath.Join(drmRoot, card.Name())) {
			continue
		}
		deviceDir := filepath.Join(drmRoot, card.Name(), "device")
		name, ok := drmGPUName(drmDriverName(deviceDir))
		if !ok {
			continue
		}
		key := deviceKey(deviceDir)
		if seen[key] {
			continue
		}
		seen[key] = true
		node := pickDevfreq(nodes, filepath.Base(key))
		gpus = append(gpus, gpuMetric{
			Name:    name,
			Info:    drmGPUBusy(deviceDir, node),
			ID:      strings.TrimPrefix(card.Name(), "card"),
			SMClock: drmGPUFreq(node),
		})
	}
	if len(gpus) == 0 {
		return nil
	}
	return gpus
}

func drmDriverName(deviceDir string) string {
	target, err := os.Readlink(filepath.Join(deviceDir, "driver"))
	if err != nil {
		return ""
	}
	return filepath.Base(filepath.Clean(target))
}

func deviceKey(deviceDir string) string {
	if resolved, err := filepath.EvalSymlinks(deviceDir); err == nil {
		return resolved
	}
	return deviceDir
}

func gpuDevfreqNodes() []devfreqNode {
	entries, err := os.ReadDir(devfreqRoot)
	if err != nil {
		return nil
	}
	var nodes []devfreqNode
	for _, entry := range entries {
		if isGPUDevfreqEntry(entry.Name()) && isSysfsDir(filepath.Join(devfreqRoot, entry.Name())) {
			nodes = append(nodes, devfreqNode{
				name: entry.Name(),
				dir:  filepath.Join(devfreqRoot, entry.Name()),
			})
		}
	}
	return nodes
}

// Sysfs class entries (card0, gpu devfreq nodes) are symlinks to the real
// devices. DirEntry.IsDir() reflects lstat's d_type and therefore reports false
// for them, so resolve with Stat before deciding whether the entry is usable.
func isSysfsDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// pickDevfreq prefers the node belonging to this GPU device when the SoC has
// more than one, falling back to the first GPU node.
func pickDevfreq(nodes []devfreqNode, deviceName string) *devfreqNode {
	if deviceName != "" {
		for i := range nodes {
			if strings.Contains(nodes[i].name, deviceName) {
				return &nodes[i]
			}
		}
	}
	if len(nodes) > 0 {
		return &nodes[0]
	}
	return nil
}

func drmGPUBusy(deviceDir string, node *devfreqNode) any {
	if busy := parseGPUBusyPercent(readSmallFile(filepath.Join(deviceDir, "gpu_busy_percent"))); busy != nil {
		return busy
	}
	if node != nil {
		return parseGPUBusyPercent(readSmallFile(filepath.Join(node.dir, "busy_percent")))
	}
	return nil
}

func drmGPUFreq(node *devfreqNode) any {
	if node == nil {
		return nil
	}
	return devfreqFreqMHz(readSmallFile(filepath.Join(node.dir, "cur_freq")))
}
