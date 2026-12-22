package cfprobe

import "time"

const (
	serviceNameDefault          = "cf-probe"
	legacyAgentVersion          = "1.0.0"
	maxTrafficCorrectionGB      = 1000000
	autoUpdateDelay             = 60 * time.Second
	configSchemaVersion         = "7"
	defaultReportIntervalSec    = 60
	defaultWSSReportIntervalSec = 2
	// 单个上报窗口的硬上限：正常 60s/2s 窗口约 30 条，只有 REPORT_INTERVAL 远大于
	// COLLECT_INTERVAL 时才会触顶；数值与服务端 UPDATE_MAX_BATCH_SAMPLES 保持一致。
	maxBufferedMetricSamples = 300
	minWSSReportIntervalSec  = 1
	maxWSSReportIntervalSec  = 5
	connectionModeAuto       = "auto"
	connectionModeHTTP       = "http"
	pingModeTCP              = "tcp"
	pingModeICMP             = "icmp"
	defaultUserAgent         = "cfsm"
	maxUserAgentLength       = 100
)

type Config struct {
	ServerID        string
	Secret          string
	WorkerURL       string
	Name            string // 仅在自动发现阶段使用：未绑定 server id 时作为新建服务器的名称。
	CollectInterval int
	ReportInterval  int
	CTNode          string
	CUNode          string
	CMNode          string
	BDNode          string
	Node1           string
	Node2           string
	Node3           string
	Node4           string
	Interface       string
	ResetDay        int
	ConnectionMode  string
	PingMode        string
	// PingSource 是探测使用的源 IP，本地安装参数 -ping_source 独占：
	// 服务端下发的配置不能设置它，也不参与 ConfigMD5 比对。
	PingSource string
	// UA 是上报请求的自定义 User-Agent，由服务端通过独立通道下发（不参与 ConfigMD5 比对），
	// 本地安装参数 -ua 只作为初值。
	UA         string
	AutoUpdate bool
	// AccountScope 是资源口径：auto/on/off，本地安装参数 -account_scope 独占，
	// 服务端下发的配置不能设置它，也不参与 ConfigMD5 比对。
	AccountScope string
	UpdateProxy  string
	// ConfigMD5 mirrors the worker dynamic config version; local fields like
	// AutoUpdate and UpdateProxy are intentionally outside that comparison.
	ConfigMD5 string
}

type Paths struct {
	// Instance 为空表示默认实例（历史行为，路径与服务名保持 cf-probe 不变）。
	Instance        string
	ServiceName     string
	BinaryFile      string
	ConfigDir       string
	ConfigFile      string
	TrafficFile     string
	OldTrafficFile  string
	PIDFile         string
	LogFile         string
	ServiceFile     string
	DebugEnvFile    string
	LaunchdLabel    string
	LaunchdUserFile string
	LaunchdRootFile string
	UserMode        bool
	RunUser         string
	RunUID          int
	HomeDir         string
}

type InstallOptions struct {
	Config
	Instance       string
	Debug          bool
	RXCorrectionGB string
	TXCorrectionGB string
	Explicit       map[string]bool
}

type UninstallOptions struct {
	Instance string
	All      bool
}

type ProbeResult struct {
	RTTMs int
	Loss  int
	OK    bool
}

type ProbeSnapshot struct {
	IPv4  string
	IPv6  string
	CT    ProbeResult
	CU    ProbeResult
	CM    ProbeResult
	BD    ProbeResult
	Node1 ProbeResult
	Node2 ProbeResult
	Node3 ProbeResult
	Node4 ProbeResult
}

type Metrics struct {
	CPU      string
	RAMTotal string
	RAMUsed  string
	// Scope 是本次上报的资源口径，与服务端约定为 machine / account。
	Scope        string
	SwapTotal    string
	SwapUsed     string
	DiskTotal    string
	DiskUsed     string
	Disk         DiskIOStats
	LoadAvg      string
	BootTime     string
	NetRX        string
	NetTX        string
	NetRXMonthly string
	NetTXMonthly string
	NetInSpeed   string
	NetOutSpeed  string
	OS           string
	Arch         string
	Kernel       string
	CPUInfo      string
	CPUCores     string
	GPUInfo      any
	Processes    string
	TCPConn      string
	UDPConn      string
	IPv4         string
	IPv6         string
	PingCT       any
	PingCU       any
	PingCM       any
	PingBD       any
	PingNode1    any
	PingNode2    any
	PingNode3    any
	PingNode4    any
	LossCT       any
	LossCU       any
	LossCM       any
	LossBD       any
	LossNode1    any
	LossNode2    any
	LossNode3    any
	LossNode4    any
}

func (m Metrics) scope() string {
	if m.Scope != "" {
		return m.Scope
	}
	return resourceScopeMach
}

type BasicStats struct {
	MemTotalMB  uint64
	MemUsedMB   uint64
	SwapTotalMB uint64
	SwapUsedMB  uint64
	DiskTotalMB uint64
	DiskUsedMB  uint64
	// Scope 是本次采集的口径：machine（整机）或 account（cgroup/quota）。
	Scope       string
	DiskDevices []DiskDeviceRef
	LoadAvg     string
	BootTimeMS  int64
	OSName      string
	Arch        string
	Kernel      string
	CPUInfo     string
	CPUCores    int
	GPUInfo     any
	Processes   int
	TCPConn     int
	UDPConn     int
}

type MemoryStats struct {
	MemTotalMB  uint64
	MemUsedMB   uint64
	SwapTotalMB uint64
	SwapUsedMB  uint64
}

type NetBytes struct {
	RX          uint64
	TX          uint64
	Fingerprint string
}

type DiskDeviceRef struct {
	Key   string
	Major uint64
	Minor uint64
}

type DiskIOCounters struct {
	ReadBytes   uint64
	WriteBytes  uint64
	ReadOps     uint64
	WriteOps    uint64
	ReadTimeMS  uint64
	WriteTimeMS uint64
	IOTicksMS   uint64
	DeviceCount int
	Fingerprint string
}

type DiskIOStats struct {
	ReadBps   uint64  `json:"read_bps"`
	WriteBps  uint64  `json:"write_bps"`
	ReadIOPS  float64 `json:"read_iops"`
	WriteIOPS float64 `json:"write_iops"`
	AwaitMS   float64 `json:"await_ms"`
	Util      float64 `json:"util"`
}
