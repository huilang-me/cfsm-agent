//go:build windows

package cfprobe

import (
	"encoding/binary"
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	gopsutilCPU "github.com/shirou/gopsutil/v4/cpu"
	gopsutilMem "github.com/shirou/gopsutil/v4/mem"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	winMibIfTableNormal = 0
	winAFInet           = 2
	winAFInet6          = 23
	// AF_INET6 不支持 TCP_TABLE_BASIC_*，需使用 TCP_TABLE_OWNER_PID_ALL（仍只读首 DWORD dwNumEntries）
	winTCPTableOwnerPIDAll = 5
	winUDPTableBasic       = 0
	// Go 386 上 uint64 对齐为 4 而 MSVC x86 对 ULONG64 按 8 字节对齐：
	// 32 位下需在 ConnectionType(offset 1184) 与 TransmitLinkSpeed(offset 1192) 之间显式补 4 字节。
	winMibIfRow2Pad     = (8 - unsafe.Sizeof(uintptr(0))) & 4
	winMaxIfEntries     = 1 << 16
	winMaxTableBufBytes = 32 * 1024 * 1024
)

var (
	modKernel32WinMetrics = windows.NewLazySystemDLL("kernel32.dll")
	modIphlpapiWinMetrics = windows.NewLazySystemDLL("iphlpapi.dll")

	procWinGetTickCount64      = modKernel32WinMetrics.NewProc("GetTickCount64")
	procWinGetIfTable2Ex       = modIphlpapiWinMetrics.NewProc("GetIfTable2Ex")
	procWinGetExtendedTcpTable = modIphlpapiWinMetrics.NewProc("GetExtendedTcpTable")
	procWinGetExtendedUdpTable = modIphlpapiWinMetrics.NewProc("GetExtendedUdpTable")

	winCPUSampler windowsCPUSampler
)

// windowsMibIfRow2 严格对齐 MSVC MIB_IF_ROW2（amd64/arm64/386 均为 1352 字节）。
// 注意：golang.org/x/sys/windows.MibIfRow2 与 MibIfTable2 在 windows/386 下缺少
// MSVC 8 字节对齐填充，直接替换为 x/sys 类型会导致 386 偏移错位，因此必须保留自定义布局。
type windowsMibIfRow2 struct {
	InterfaceLuid               uint64
	InterfaceIndex              uint32
	InterfaceGuid               windows.GUID
	Alias                       [windows.IF_MAX_STRING_SIZE + 1]uint16
	Description                 [windows.IF_MAX_STRING_SIZE + 1]uint16
	PhysicalAddressLength       uint32
	PhysicalAddress             [windows.IF_MAX_PHYS_ADDRESS_LENGTH]uint8
	PermanentPhysicalAddress    [windows.IF_MAX_PHYS_ADDRESS_LENGTH]uint8
	Mtu                         uint32
	Type                        uint32
	TunnelType                  uint32
	MediaType                   uint32
	PhysicalMediumType          uint32
	AccessType                  uint32
	DirectionType               uint32
	InterfaceAndOperStatusFlags uint8
	_                           [3]byte
	OperStatus                  uint32
	AdminStatus                 uint32
	MediaConnectState           uint32
	NetworkGuid                 windows.GUID
	ConnectionType              uint32
	_                           [winMibIfRow2Pad]byte
	TransmitLinkSpeed           uint64
	ReceiveLinkSpeed            uint64
	InOctets                    uint64
	InUcastPkts                 uint64
	InNUcastPkts                uint64
	InDiscards                  uint64
	InErrors                    uint64
	InUnknownProtos             uint64
	InUcastOctets               uint64
	InMulticastOctets           uint64
	InBroadcastOctets           uint64
	OutOctets                   uint64
	OutUcastPkts                uint64
	OutNUcastPkts               uint64
	OutDiscards                 uint64
	OutErrors                   uint64
	OutUcastOctets              uint64
	OutMulticastOctets          uint64
	OutBroadcastOctets          uint64
	OutQLen                     uint64
}

// windowsMibIfTable2 显式补齐 386 下 Table[0] 的 8 字节偏移（offset 8，总大小 1360 字节）。
type windowsMibIfTable2 struct {
	NumEntries uint32
	_          uint32
	Table      [1]windowsMibIfRow2
}

func utf16FixedToString(buf []uint16) string {
	end := len(buf)
	for i, v := range buf {
		if v == 0 {
			end = i
			break
		}
	}
	return strings.TrimSpace(string(utf16.Decode(buf[:end])))
}

func readCPUPercent() (float64, bool) {
	times, err := gopsutilCPU.Times(false)
	if err != nil || len(times) == 0 {
		return 0, false
	}
	t := times[0]
	return winCPUSampler.observe(time.Now(), windowsCPUSampleFromTimes(t.User, t.System, t.Idle))
}

func collectBasicStats() BasicStats {
	total, used := windowsMemoryMB()
	diskTotal, diskUsed := windowsDiskUsage()
	return BasicStats{
		MemTotalMB:  total,
		MemUsedMB:   used,
		SwapTotalMB: 0,
		SwapUsedMB:  0,
		DiskTotalMB: diskTotal,
		DiskUsedMB:  diskUsed,
		LoadAvg:     "0 0 0",
		BootTimeMS:  windowsBootTimeMS(),
		OSName:      windowsOSName(),
		Arch:        nativeArch(),
		Kernel:      windowsKernelVersion(),
		CPUInfo:     windowsCPUInfo(),
		CPUCores:    runtime.NumCPU(),
		GPUInfo:     windowsGPUInfo(),
		Processes:   windowsProcessCount(),
		TCPConn:     windowsConnCount(false),
		UDPConn:     windowsConnCount(true),
	}
}

func readMemoryStats() (MemoryStats, bool) {
	total, used := windowsMemoryMB()
	if total == 0 {
		return MemoryStats{}, false
	}
	return MemoryStats{MemTotalMB: total, MemUsedMB: used}, true
}

// readNetBytes 通过单次 GetIfTable2Ex(MibIfTableNormal) 返回的接口表快照汇总网络字节：
// 1. 不受无关虚拟接口在枚举与查询间隙消失的影响；
// 2. 自动模式优先在 OperStatus == Up 的活动接口中按三级回退筛选，兼顾物理与纯虚拟云主机；
// 3. 记录命中的稳定接口 GUID 摘要指纹，供流量账本与速率计算在集合变化时安全重建基线。
func readNetBytes(ifaces string) (NetBytes, error) {
	if err := procWinGetIfTable2Ex.Find(); err != nil {
		return NetBytes{}, err
	}

	var table *windowsMibIfTable2
	ret, _, _ := procWinGetIfTable2Ex.Call(
		uintptr(winMibIfTableNormal),
		uintptr(unsafe.Pointer(&table)),
	)
	if ret != 0 {
		return NetBytes{}, fmt.Errorf("GetIfTable2Ex failed: %w", syscall.Errno(ret))
	}
	if table == nil {
		return NetBytes{}, fmt.Errorf("GetIfTable2Ex returned nil table")
	}
	defer windows.FreeMibTable(unsafe.Pointer(table))

	if table.NumEntries == 0 || table.NumEntries > winMaxIfEntries {
		return NetBytes{}, fmt.Errorf("unexpected network interface count: %d", table.NumEntries)
	}

	rows := unsafe.Slice(&table.Table[0], int(table.NumEntries))
	candidates := make([]windowsIfCandidate, len(rows))
	for i := range rows {
		row := &rows[i]
		candidates[i] = windowsIfCandidate{
			Alias:      utf16FixedToString(row.Alias[:]),
			GUID:       row.InterfaceGuid.String(),
			Type:       row.Type,
			TunnelType: row.TunnelType,
			Flags:      row.InterfaceAndOperStatusFlags,
			OperStatus: row.OperStatus,
			InOctets:   row.InOctets,
			OutOctets:  row.OutOctets,
		}
	}

	matched := selectWindowsInterfaces(candidates, splitInterfaceSet(ifaces))
	if len(matched) == 0 {
		return NetBytes{}, fmt.Errorf("no matching network interfaces")
	}

	var total NetBytes
	matchedGUIDs := make([]string, 0, len(matched))
	for _, c := range matched {
		total.RX += c.InOctets
		total.TX += c.OutOctets
		matchedGUIDs = append(matchedGUIDs, c.GUID)
	}
	total.Fingerprint = formatWindowsInterfaceFingerprint(matchedGUIDs)
	return total, nil
}

func readDiskIOCounters(_ []DiskDeviceRef) DiskIOCounters {
	return DiskIOCounters{}
}

func windowsOSName() string {
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows NT\CurrentVersion`, registry.QUERY_VALUE)
	if err == nil {
		defer key.Close()
		if productName, _, err := key.GetStringValue("ProductName"); err == nil && strings.TrimSpace(productName) != "" {
			productName = strings.TrimSpace(productName)
			if strings.Contains(productName, "Server") || strings.Contains(productName, "Windows 11") {
				return productName
			}
			if build, ok := windowsCurrentBuild(key); ok && build >= 22000 && strings.Contains(productName, "Windows 10") {
				return strings.Replace(productName, "Windows 10", "Windows 11", 1)
			}
			return productName
		}
	}
	return "Microsoft Windows"
}

func windowsKernelVersion() string {
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows NT\CurrentVersion`, registry.QUERY_VALUE)
	if err == nil {
		defer key.Close()
		build, _ := windowsCurrentBuildString(key)
		major, _, majorErr := key.GetIntegerValue("CurrentMajorVersionNumber")
		minor, _, minorErr := key.GetIntegerValue("CurrentMinorVersionNumber")
		version := ""
		if majorErr == nil && minorErr == nil && build != "" {
			version = fmt.Sprintf("%d.%d.%s", major, minor, build)
		} else if curVer, _, curErr := key.GetStringValue("CurrentVersion"); curErr == nil && strings.TrimSpace(curVer) != "" {
			version = strings.TrimSpace(curVer)
			if build != "" && !strings.HasSuffix(version, "."+build) {
				version += "." + build
			}
		}
		if version != "" {
			if ubr, _, err := key.GetIntegerValue("UBR"); err == nil {
				return version + "." + strconv.FormatUint(ubr, 10)
			}
			return version
		}
	}
	if ver := windows.RtlGetVersion(); ver != nil && ver.MajorVersion > 0 {
		return fmt.Sprintf("%d.%d.%d", ver.MajorVersion, ver.MinorVersion, ver.BuildNumber)
	}
	return "Windows"
}

func windowsCPUInfo() string {
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, `HARDWARE\DESCRIPTION\System\CentralProcessor\0`, registry.QUERY_VALUE)
	if err == nil {
		defer key.Close()
		name, _, err := key.GetStringValue("ProcessorNameString")
		if err == nil && strings.TrimSpace(name) != "" {
			return strings.TrimSpace(name)
		}
	}
	return nativeArch()
}

func windowsCurrentBuild(key registry.Key) (int, bool) {
	raw, ok := windowsCurrentBuildString(key)
	if !ok {
		return 0, false
	}
	build, err := strconv.Atoi(raw)
	return build, err == nil
}

func windowsCurrentBuildString(key registry.Key) (string, bool) {
	for _, valueName := range []string{"CurrentBuildNumber", "CurrentBuild"} {
		value, _, err := key.GetStringValue(valueName)
		if err == nil && strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value), true
		}
	}
	return "", false
}

func windowsMemoryMB() (uint64, uint64) {
	vm, err := gopsutilMem.VirtualMemory()
	if err != nil || vm == nil || vm.Total == 0 {
		return 0, 0
	}
	avail := vm.Available
	if avail > vm.Total {
		avail = vm.Total
	}
	totalMB := vm.Total / bytesPerMiB
	usedMB := (vm.Total - avail) / bytesPerMiB
	return totalMB, usedMB
}

// 统计调用者可见的本地固定磁盘（DRIVE_FIXED），配对使用同口径配额参数 totalBytes 与 freeBytesAvailable。
func windowsDiskUsage() (uint64, uint64) {
	mask, err := windows.GetLogicalDrives()
	if err != nil || mask == 0 {
		return 0, 0
	}
	var totalMB, usedMB uint64
	for i := 0; i < 26; i++ {
		if mask&(1<<uint(i)) == 0 {
			continue
		}
		root := fmt.Sprintf("%c:\\", 'A'+i)
		rootPtr, err := windows.UTF16PtrFromString(root)
		if err != nil {
			continue
		}
		if windows.GetDriveType(rootPtr) != windows.DRIVE_FIXED {
			continue
		}
		var freeBytesAvailable, totalBytes uint64
		if err := windows.GetDiskFreeSpaceEx(rootPtr, &freeBytesAvailable, &totalBytes, nil); err != nil {
			continue
		}
		if sizeMB, used, ok := windowsDiskMBFromFreeSpace(totalBytes, freeBytesAvailable); ok {
			totalMB += sizeMB
			usedMB += used
		}
	}
	return totalMB, usedMB
}

// 直接调用 GetTickCount64 并显式组合 386 下 EDX:EAX 64 位结果，修复 49.7 天截断回绕。
func windowsBootTimeMS() int64 {
	nowMS := time.Now().UnixMilli()
	if nowMS <= 0 {
		return 0
	}
	if err := procWinGetTickCount64.Find(); err != nil {
		return nowMS
	}
	lo, hi, _ := procWinGetTickCount64.Call()
	uptimeMS := combineWindowsUint64Result(lo, hi, runtime.GOARCH == "386")
	if uptimeMS == 0 || uptimeMS >= uint64(nowMS) {
		return nowMS
	}
	return nowMS - int64(uptimeMS)
}

// 直接调用 Win32 EnumProcesses 统计进程数，不再导入 gopsutil/process 避免隐式开启 SeDebugPrivilege。
func windowsProcessCount() int {
	for size := 1024; size <= 65536; size *= 2 {
		pids := make([]uint32, size)
		var bytesReturned uint32
		if err := windows.EnumProcesses(pids, &bytesReturned); err != nil {
			return 0
		}
		maxBytes := uint32(size * 4)
		if bytesReturned > maxBytes || bytesReturned%4 != 0 {
			return 0
		}
		count := int(bytesReturned / 4)
		if count < size {
			return count
		}
	}
	return 0
}

// 直接通过 GetExtendedTcpTable (TCP_TABLE_OWNER_PID_ALL) / GetExtendedUdpTable (UDP_TABLE_BASIC)
// 读取表头 dwNumEntries 计数，同时支持 IPv4 与 IPv6，零连接对象分配。
func windowsConnCount(isUDP bool) int {
	total := 0
	for _, af := range []uint32{winAFInet, winAFInet6} {
		n, err := windowsTableEntryCount(isUDP, af)
		if err == nil {
			total += n
		}
	}
	return total
}

func windowsTableEntryCount(isUDP bool, af uint32) (int, error) {
	proc := procWinGetExtendedTcpTable
	tableClass := uintptr(winTCPTableOwnerPIDAll)
	if isUDP {
		proc = procWinGetExtendedUdpTable
		tableClass = uintptr(winUDPTableBasic)
	}
	if err := proc.Find(); err != nil {
		return 0, err
	}

	// 首次空缓冲探测所需字节数
	var size uint32
	ret, _, _ := proc.Call(
		0,
		uintptr(unsafe.Pointer(&size)),
		0, // bOrder = FALSE（仅计数无需内核排序）
		uintptr(af),
		tableClass,
		0,
	)
	if ret != 0 && syscall.Errno(ret) != windows.ERROR_INSUFFICIENT_BUFFER {
		return 0, syscall.Errno(ret)
	}

	for attempt := 0; attempt < 6; attempt++ {
		allocSize := uint64(size)
		if allocSize < 4 {
			allocSize = 4
		}
		// 预留 25% + 256 字节余量，避免并发新连接导致连续 ERROR_INSUFFICIENT_BUFFER
		allocSize += allocSize/4 + 256
		if allocSize > winMaxTableBufBytes {
			allocSize = winMaxTableBufBytes
		}
		buf := make([]byte, allocSize)
		reqSize := uint32(len(buf))
		// 严格遵守 Go unsafe.Pointer syscall 规则：指针转换直接内联在 Call 参数中
		ret, _, _ = proc.Call(
			uintptr(unsafe.Pointer(&buf[0])),
			uintptr(unsafe.Pointer(&reqSize)),
			0,
			uintptr(af),
			tableClass,
			0,
		)
		if ret == 0 {
			return int(binary.LittleEndian.Uint32(buf[:4])), nil
		}
		if syscall.Errno(ret) != windows.ERROR_INSUFFICIENT_BUFFER {
			return 0, syscall.Errno(ret)
		}
		if reqSize > size {
			size = reqSize
		} else {
			size = uint32(allocSize)
		}
		if size >= winMaxTableBufBytes {
			return 0, windows.ERROR_INSUFFICIENT_BUFFER
		}
	}
	return 0, windows.ERROR_INSUFFICIENT_BUFFER
}
