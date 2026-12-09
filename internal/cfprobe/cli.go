package cfprobe

import (
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
)

func Execute(args []string, buildVersion string) error {
	if buildVersion == "" || buildVersion == "dev" {
		buildVersion = legacyAgentVersion
	}
	if len(args) == 0 {
		args = []string{"install"}
	}

	switch args[0] {
	case "install":
		opts, err := parseInstallOptions(args[1:])
		if err != nil {
			return err
		}
		return Install(opts, buildVersion)
	case "run", "start-foreground":
		instance, debug, configFile, err := parseRunOptions(args[1:])
		if err != nil {
			return err
		}
		return Run(instance, configFile, debug, buildVersion)
	case "uninstall", "remove", "delete", "purge":
		opts, err := parseUninstallArgs(args[1:])
		if err != nil {
			printUsage(os.Stderr)
			return err
		}
		return Uninstall(opts, buildVersion)
	case "upgrade-apply":
		instance, err := parseUpgradeApplyOptions(args[1:])
		if err != nil {
			return err
		}
		return ApplyScheduledUpdate(instance, buildVersion)
	case "version", "-v", "--version":
		fmt.Printf("CF-Server-Monitor Go Probe %s\n", buildVersion)
		return nil
	case "help", "-h", "--help":
		printUsage(os.Stdout)
		return nil
	default:
		return fmt.Errorf("未知指令 %q，可选命令: install | run | uninstall | version", args[0])
	}
}

func parseInstallOptions(args []string) (InstallOptions, error) {
	opts := InstallOptions{Config: defaultConfig()}
	fs := flag.NewFlagSet("install", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	var autoUpdate, debug string
	var ignoredInstallVersion string
	fs.StringVar(&opts.ServerID, "id", "", "")
	fs.StringVar(&opts.Instance, "instance", "", "")
	fs.StringVar(&opts.Name, "name", "", "")
	fs.StringVar(&opts.Secret, "secret", "", "")
	fs.StringVar(&opts.WorkerURL, "url", "", "")
	fs.IntVar(&opts.ReportInterval, "interval", defaultReportIntervalSec, "")
	fs.IntVar(&opts.CollectInterval, "collect_interval", 0, "")
	fs.IntVar(&opts.CollectInterval, "collect", 0, "")
	fs.StringVar(&opts.CTNode, "ct", "", "")
	fs.StringVar(&opts.CUNode, "cu", "", "")
	fs.StringVar(&opts.CMNode, "cm", "", "")
	fs.StringVar(&opts.BDNode, "bd", "", "")
	fs.StringVar(&opts.Node1, "node_1", "", "")
	fs.StringVar(&opts.Node2, "node_2", "", "")
	fs.StringVar(&opts.Node3, "node_3", "", "")
	fs.StringVar(&opts.Node4, "node_4", "", "")
	fs.StringVar(&opts.Interface, "interface", "", "")
	fs.StringVar(&opts.Interface, "interfaces", "", "")
	fs.StringVar(&opts.Interface, "iface", "", "")
	fs.IntVar(&opts.ResetDay, "reset_day", 1, "")
	fs.StringVar(&opts.ConnectionMode, "connection_mode", connectionModeAuto, "")
	fs.StringVar(&opts.ConnectionMode, "connection-mode", connectionModeAuto, "")
	fs.StringVar(&opts.PingMode, "ping_mode", pingModeTCP, "")
	fs.StringVar(&opts.PingMode, "ping-mode", pingModeTCP, "")
	fs.StringVar(&opts.PingSource, "ping_source", "", "")
	fs.StringVar(&opts.PingSource, "ping-source", "", "")
	fs.StringVar(&opts.UA, "ua", defaultUserAgent, "")
	fs.StringVar(&opts.AccountScope, "account_scope", accountScopeOff, "")
	fs.StringVar(&opts.AccountScope, "account-scope", accountScopeOff, "")
	fs.StringVar(&autoUpdate, "auto_update", "", "")
	fs.StringVar(&autoUpdate, "auto-update", "", "")
	fs.StringVar(&opts.RXCorrectionGB, "rx_correction", "", "")
	fs.StringVar(&opts.TXCorrectionGB, "tx_correction", "", "")
	fs.StringVar(&debug, "debug", "", "")
	fs.StringVar(&opts.UpdateProxy, "install-ghproxy", "", "")
	fs.StringVar(&ignoredInstallVersion, "install-version", "", "")

	if err := fs.Parse(args); err != nil {
		printUsage(os.Stderr)
		return opts, err
	}
	opts.Explicit = map[string]bool{}
	fs.Visit(func(f *flag.Flag) {
		opts.Explicit[canonicalInstallFlag(f.Name)] = true
	})
	var err error
	opts.Instance, err = normalizeInstanceName(opts.Instance)
	if err != nil {
		return opts, err
	}
	opts.AutoUpdate, err = normalizeBinaryValue(autoUpdate, false)
	if err != nil {
		return opts, fmt.Errorf("auto_update 参数非法: %w", err)
	}
	opts.Debug, err = normalizeBinaryValue(debug, false)
	if err != nil {
		return opts, fmt.Errorf("debug 参数非法: %w", err)
	}
	opts.Interface, err = normalizeInterfaceList(opts.Interface)
	if err != nil {
		return opts, err
	}
	opts.ConnectionMode, err = normalizeConnectionMode(opts.ConnectionMode)
	if err != nil {
		return opts, err
	}
	opts.PingMode, err = normalizePingMode(opts.PingMode)
	if err != nil {
		return opts, err
	}
	opts.PingSource, err = normalizePingSource(opts.PingSource)
	if err != nil {
		return opts, err
	}
	opts.AccountScope, err = normalizeAccountScope(opts.AccountScope)
	if err != nil {
		return opts, err
	}
	normalizeConfigIntervals(&opts.Config)
	return opts, nil
}

func canonicalInstallFlag(name string) string {
	name = strings.ReplaceAll(name, "-", "_")
	switch name {
	case "collect":
		return "collect_interval"
	case "interfaces", "iface":
		return "interface"
	case "connection-mode":
		return "connection_mode"
	case "ping-mode":
		return "ping_mode"
	case "ping-source":
		return "ping_source"
	default:
		return name
	}
}

func parseRunOptions(args []string) (string, bool, string, error) {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var debugRaw string
	var configFile string
	var instance string
	fs.StringVar(&debugRaw, "debug", "0", "")
	fs.StringVar(&configFile, "config", "", "")
	fs.StringVar(&instance, "instance", "", "")
	if err := fs.Parse(args); err != nil {
		return "", false, "", err
	}
	instance, err := normalizeInstanceName(instance)
	if err != nil {
		return "", false, "", err
	}
	debug, err := normalizeBinaryValue(debugRaw, false)
	return instance, debug, configFile, err
}

func parseUninstallArgs(args []string) (UninstallOptions, error) {
	var opts UninstallOptions
	fs := flag.NewFlagSet("uninstall", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&opts.Instance, "instance", "", "")
	fs.BoolVar(&opts.All, "all", false, "")
	// 安装脚本会把 bootstrap 专用的参数原样透传给载荷；卸载时忽略即可，
	// 否则 uninstall --install-version=... 会报 flag provided but not defined。
	var ignoredInstallVersion, ignoredInstallProxy string
	fs.StringVar(&ignoredInstallVersion, "install-version", "", "")
	fs.StringVar(&ignoredInstallProxy, "install-ghproxy", "", "")
	if err := fs.Parse(args); err != nil {
		return opts, err
	}
	if fs.NArg() > 0 {
		return opts, fmt.Errorf("uninstall 不支持参数: %s", strings.Join(fs.Args(), " "))
	}
	instance, err := normalizeInstanceName(opts.Instance)
	if err != nil {
		return opts, err
	}
	opts.Instance = instance
	if opts.Instance != "" && opts.All {
		return opts, fmt.Errorf("-instance 与 --all 不能同时使用")
	}
	return opts, nil
}

func parseUpgradeApplyOptions(args []string) (string, error) {
	fs := flag.NewFlagSet("upgrade-apply", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var instance string
	fs.StringVar(&instance, "instance", "", "")
	if err := fs.Parse(args); err != nil {
		return "", err
	}
	return normalizeInstanceName(instance)
}

func printUsage(w io.Writer) {
	fmt.Fprintln(w, "用法:")
	fmt.Fprintln(w, "  cf-probe install -id=SERVER_ID -secret=SECRET -url=WORKER_URL [选项]")
	fmt.Fprintln(w, "  cf-probe install -secret=SECRET -url=WORKER_URL [-name=NAME]   # 不传 -id，由服务端自动建号")
	fmt.Fprintln(w, "  cf-probe run [-debug=0|1]")
	fmt.Fprintln(w, "  cf-probe uninstall [-instance=NAME|--all]")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "安装选项:")
	fmt.Fprintln(w, "  -instance=NAME       安装为独立实例，可与默认实例并存（如 eth1）；名称会转为小写，不传则覆盖默认实例")
	fmt.Fprintln(w, "  -id=SERVER_ID        服务器 ID；服务端开启自动发现时可省略")
	fmt.Fprintln(w, "  -name=NAME           自动建号时的服务器名称，默认使用公网 IP")
	fmt.Fprintln(w, "  -secret=SECRET       服务器密钥（首次安装必填）")
	fmt.Fprintln(w, "  -url=WORKER_URL      上报地址（首次安装必填）")
	fmt.Fprintln(w, "  -interval=N          上报间隔(秒)，默认60")
	fmt.Fprintln(w, "  -collect_interval=N  采样间隔(秒)，默认0")
	fmt.Fprintln(w, "  -ct/-cu/-cm/-bd=HOST 自定义测试节点，可写 host 或 host:port")
	fmt.Fprintln(w, "  -interface=IFACES    指定网卡，多个用英文逗号分隔")
	fmt.Fprintln(w, "  -reset_day=N         流量重置日(1-31, 0=不重置)，默认1")
	fmt.Fprintln(w, "  -connection_mode=MODE 连接模式 auto|http，默认auto")
	fmt.Fprintln(w, "  -ping_mode=MODE      Ping 模式 tcp|icmp，默认tcp")
	fmt.Fprintln(w, "  -ping_source=IP      Ping 探测使用的源 IP，仅安装参数指定，不受服务端配置覆盖")
	fmt.Fprintln(w, "  -ua=UA               上报请求的 User-Agent，默认cfsm；服务端会按站点设置覆盖")
	fmt.Fprintln(w, "  -auto_update=0|1     开启自动检查更新，默认0")
	fmt.Fprintln(w, "  -install-ghproxy=URL 自动更新下载代理")
	fmt.Fprintln(w, "  -rx_correction=N     下行流量校正(GB)")
	fmt.Fprintln(w, "  -tx_correction=N     上行流量校正(GB)")
	fmt.Fprintln(w, "  -debug=0|1           输出调试日志，默认0")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "再次执行 install 会沿用已有配置，只覆盖本次显式传入的参数。")
}

func atoi64Default(raw string, def int64) int64 {
	n, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil {
		return def
	}
	return n
}
