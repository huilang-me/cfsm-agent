# cfsm-agent

`cfsm-agent` 是 CF-Server-Monitor 的 Go Probe Agent，安装后会以 `cf-probe` 服务运行，定时采集服务器资源、网络流量和探测数据，并上报到指定的 Worker 地址。

## 快速安装

从面板或后台获取以下 3 个参数：

- `SERVER_ID`：服务器 ID
- `SECRET`：服务器密钥
- `WORKER_URL`：Worker 上报地址，例如 `https://example.com/update`

Linux、OpenWrt、Synology DSM、FreeBSD、macOS 可使用安装脚本自动下载当前系统对应的最新 release：

```bash
curl -fsSL https://raw.githubusercontent.com/huilang-me/cfsm-agent/main/install.sh | sh -s -- install -id=SERVER_ID -secret=SECRET -url=WORKER_URL
```

如果系统没有 `curl`，可使用 `wget`：

```bash
wget -O- https://raw.githubusercontent.com/huilang-me/cfsm-agent/main/install.sh | sh -s -- install -id=SERVER_ID -secret=SECRET -url=WORKER_URL
```

### 普通用户安装（非 root）

支持 `systemd --user` 的 Linux 可使用非 root 安装；执行安装时会使用当前用户，不会新建用户；二进制、配置和流量文件会写入 `~/.cf-probe/`，自启动使用 `systemd --user`。Synology DSM、OpenWrt、Alpine/OpenRC 以及其他不支持 `systemd --user` 的系统请使用 root 权限安装。部分 Linux 系统从旧的 root Go 版切换到非 root 安装时，需要先在 root 下卸载旧版 agent.

## 自动发现安装（不传 `-id`）

服务端在「设置 → 站点设置」开启**自动发现**后，安装时可以省略 `-id`，由服务端在首次上报时自动建号。

Linux、OpenWrt、Synology DSM、FreeBSD、macOS：

```bash
curl -fsSL https://raw.githubusercontent.com/huilang-me/cfsm-agent/main/install.sh | sh -s -- install -secret=SECRET -url=WORKER_URL
```

指定服务器名称（不传则使用本机公网 IPv4，没有 IPv4 时使用 IPv6）：

```bash
curl -fsSL https://raw.githubusercontent.com/huilang-me/cfsm-agent/main/install.sh | sh -s -- install -secret=SECRET -url=WORKER_URL -name=hk-1
```

Windows（管理员 PowerShell）：

```powershell
$script = "$env:TEMP\install-cf-probe.ps1"
Invoke-WebRequest -Uri "https://raw.githubusercontent.com/huilang-me/cfsm-agent/main/install.ps1" -OutFile $script -UseBasicParsing
PowerShell -ExecutionPolicy Bypass -File $script install -secret=SECRET -url=WORKER_URL -name=hk-1
```

不传 `-id` 时，Agent 启动后只走 POST 上报：首次上报由服务端创建服务器并返回 ID，Agent 立即写入配置文件（`SERVER_ID`），随后按服务端下发的 `connection_mode` 决定是否切换到 WSS。建号成功的日志为「自动发现已创建服务器」，约 2 分钟后面板才会显示该服务器。若写入配置失败，ID 仍会在本次运行内生效，Agent 会在后续上报中持续重试写入；若始终写不进去，重启后会重新走建号流程——同名会中止退出，名称变化（例如公网 IP 改变）则会建出一台重复服务器，请及时修复配置目录权限。服务端已存在同名服务器（`reused`）、建号失败（`failed`），或服务端未开启自动发现（空 `id` 上报只收到普通 404）时，Agent 只输出一条提示便直接退出：既不复用同名服务器、也不重试，磁盘上不会留下任何标记文件；服务管理器的重启策略已改为仅在异常退出时重启，因此不会被自动拉起（`systemctl status cf-probe` 显示为已停止）。修复后重新执行 `install` 并传入 `-id` 即可恢复。

## Windows 安装

支持 Windows 8 / Windows Server 2012 R2 及以上。Go 1.21 起官方不再支持这两个系统，因此发布的 Windows 产物会把 PE 头的最低系统版本从 10.0 降到 6.02（`cmd/winsubsys`），并校验导入表只使用 NT 6.2 提供的 API（`cmd/wincompat`）。自行编译的二进制需要同样处理，否则会提示“此应用无法在你的电脑上运行”。Windows 7 / Server 2008 R2 不在支持范围。

请使用管理员权限打开 PowerShell，然后执行：

```powershell
# Windows 8 / Server 2012 R2 默认只启用 TLS 1.0，GitHub 要求 TLS 1.2+
[Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12
$script = "$env:TEMP\install-cf-probe.ps1"
Invoke-WebRequest -Uri "https://raw.githubusercontent.com/huilang-me/cfsm-agent/main/install.ps1" -OutFile $script -UseBasicParsing
PowerShell -ExecutionPolicy Bypass -File $script install -id=SERVER_ID -secret=SECRET -url=WORKER_URL
```

Windows 上如果安装时开启 `-auto_update=1`，自动更新会下载并执行 `C:\ProgramData\cf-probe\cf-probe-update.exe`，部分杀毒软件或安全策略可能拦截。被拦截时请将 `C:\Program Files\cf-probe\cf-probe.exe`、`C:\ProgramData\cf-probe\cf-probe-update.exe`、`C:\ProgramData\cf-probe\cf-probe.cmd` 加入白名单；如环境不允许放行，建议保持 `-auto_update=0`，需要升级时手动指定版本安装。使用 `-instance=NAME` 时对应路径为 `cf-probe-NAME.exe`、`%ProgramData%\cf-probe-NAME\`。

## 指定版本或 GitHub 代理

默认安装最新 release。需要指定版本时：

```bash
curl -fsSL https://raw.githubusercontent.com/huilang-me/cfsm-agent/main/install.sh | sh -s -- install --install-version=v1.0.10 -id=SERVER_ID -secret=SECRET -url=WORKER_URL
```

GitHub 下载较慢时，可以配置代理前缀：

```bash
curl -fsSL https://raw.githubusercontent.com/huilang-me/cfsm-agent/main/install.sh | sh -s -- install --install-ghproxy=https://gh-proxy.example.com -id=SERVER_ID -secret=SECRET -url=WORKER_URL
```

## 常用安装参数

| 参数 | 说明 | 默认值 |
| --- | --- | --- |
| `-id=SERVER_ID` | 服务器 ID，首次安装必填；服务端开启自动发现时可省略 | 无 |
| `-instance=NAME` | 安装为独立实例（如 `eth1`），可与默认实例及其他命名实例并存；不传则覆盖默认实例 | 空 |
| `-name=NAME` | 自动建号时的服务器名称，未传则使用本机公网 IPv4（无 IPv4 时用 IPv6） | 公网 IP |
| `-secret=SECRET` | 服务器密钥，首次安装必填 | 无 |
| `-url=WORKER_URL` | Worker 上报地址，首次安装必填 | 无 |
| `-interval=N` | 上报间隔，单位秒 | `60` |
| `-collect_interval=N` | 采样间隔，单位秒；WSS auto 开启时为 `0` 或大于 `WSS_REPORT_INTERVAL` 会按 `WSS_REPORT_INTERVAL` 采样 | `0` |
| `-ct=HOST` | 电信测试节点，可写 `host` 或 `host:port` | 空 |
| `-cu=HOST` | 联通测试节点，可写 `host` 或 `host:port` | 空 |
| `-cm=HOST` | 移动测试节点，可写 `host` 或 `host:port` | 空 |
| `-bgp=HOST` | BGP 节点测试节点，可写 `host` 或 `host:port` | 空 |
| `-interface=IFACES` | 指定统计网卡，多个用英文逗号分隔 | 自动汇总 |
| `-reset_day=N` | 每月流量重置日，`1-31`；`0` 表示不重置 | `1` |
| `-connection_mode=auto\|http` | 连接模式；`auto` 优先 WSS 实时上报并在不可用时 POST 兜底，`http` 仅按上报间隔 POST | `auto` |
| `-ping_mode=tcp\|icmp` | Ping 探测模式；`tcp` 使用 TCP 连接探测，`icmp` 使用 ICMP 探测；两者均每 20 秒采样一次并按 2 分钟窗口聚合 | `tcp` |
| `-ping_source=IP` | Ping 探测使用的源 IP（如 `192.168.1.10`）；仅安装参数指定，服务端下发的配置不会覆盖它，也不参与配置 MD5 比对 | 空（系统路由选择） |
| `-ua=UA` | 上报请求使用的 User-Agent；仅允许字母、数字、空格与 `. _ - / , : ; ( ) + = @ # * ? ~`，≤100 字符。服务端可通过 `X-Ua`（HTTP）或 WSS ack 的 `ua` 字段覆盖，以面板设置为准 | `cfsm` |
| `-account_scope=off\|auto\|on` | 资源口径；`on`（别名 `account`）上报本账户的 cgroup 限额与磁盘配额，`auto` 只在检测到真实限制时启用，`off`（别名 `machine`）保持整机口径 | `off` |
| `-auto_update=0\|1` | 是否开启自动检查更新 | `0` |
| `-rx_correction=N` | 下行流量校正，单位 GB | 空 |
| `-tx_correction=N` | 上行流量校正，单位 GB | 空 |
| `-debug=0\|1` | 是否开启调试日志 | `0` |

`-ping_source` 指定的 IP 必须是本机已配置的地址，且协议族需与探测目标一致（IPv4 源对应 IPv4 目标）；留空时由系统路由自动选择源 IP。该字段只写本地配置，不参与服务端配置 MD5 比对，面板下发配置不会改变它。

指定 `-ping_source` 后，上报的公网 IP 直接使用该地址（跳过公网 IP 查询），避免上报地址与实际探测源不一致；此时只上报该地址对应的协议族，另一协议族为空（面板显示 `0`）。未指定时仍按原有方式分别查询公网 IPv4/IPv6。

`-account_scope` 决定 CPU、内存、磁盘三个指标取自哪个口径。默认 `off` 与历史行为一致，上报整机值；`on` 读当前用户所在 cgroup 的 CPU 配额、内存上限与用量，以及 `quota -s` 的磁盘配额，共享主机上报的就是“我这个账户被分配了多少、用了多少”；`auto` 在内存上限小于整机内存或 CPU 配额小于整机核数时启用。`/proc/meminfo`、`/proc/stat` 与磁盘容量在 Linux 上都不按用户隔离，这是唯一的区别所在：流量（`-interface`）和负载仍来自整机，内核不按用户统计网络字节与 loadavg。上报带 `scope` 字段说明本次口径，同一台机器的历史数据在切换口径处不可直接比较。

再次执行 `install` 时，如果本机已有配置文件，程序会以已有配置为基础，只覆盖本次显式传入的参数，未传入的参数保留旧值（例如只传 `-auto_update=1` 就只修改自动更新开关）。首次安装（本机无已有配置）时 `-secret`、`-url` 必填；`-id` 在服务端开启自动发现时可省略，具体见[自动发现安装](#自动发现安装不传--id)。

### 多实例（同一用户监控不同网卡）

默认一个用户只运行一份 agent，重复 `install` 会覆盖默认实例。需要同时监控多张网卡时，用 `-instance=NAME` 安装独立实例，例如：

```bash
# 默认实例监控 eth0
curl -fsSL https://raw.githubusercontent.com/huilang-me/cfsm-agent/main/install.sh | sh -s -- install -id=ID1 -secret=SECRET -url=WORKER_URL -interface=eth0

# 命名实例监控 eth1，与默认实例并存
curl -fsSL https://raw.githubusercontent.com/huilang-me/cfsm-agent/main/install.sh | sh -s -- install -instance=eth1 -id=ID2 -secret=SECRET -url=WORKER_URL -interface=eth1
```

命名实例会使用独立的服务名（`cf-probe-NAME`）、配置目录（`~/.cf-probe-NAME` 或 `/etc/config/cf-probe-NAME`）、二进制、pid/日志、启动项和运行锁；安装、重装或卸载一个实例不会影响其他实例。`NAME` 只允许字母、数字、下划线、连字符，1-32 位，且必须以字母或数字开头；名称会统一转为小写（macOS/Windows 文件系统大小写不敏感，避免 `eth1` 与 `ETH1` 映射到同一套路径）。该能力以 Linux 为主要验证目标，macOS/Windows 使用相同的命名后缀机制。

每个实例都会作为独立服务器上报，必须使用不同的 `SERVER_ID`；使用自动发现时请为每个实例传不同的 `-name`，否则同名建号会失败。除 `-interface` 指定的网卡流量外，CPU、内存、磁盘等系统指标会被各实例分别上报一份。

自动更新默认关闭。安装时传入 `-auto_update=1` 后，Agent 启动时会检查 GitHub release，之后每 6 小时检查一次；稳定版按版本号更新，`Snapshot-` 版本会跟随最新可用 Snapshot prerelease。自动更新只由本地 `AUTO_UPDATE` 配置控制，不依赖面板返回 `update=1`。如果安装时配置了 `--install-ghproxy`，代理会写入本地配置并用于后续自动更新；该本地字段不参与远端配置 MD5 对比。自动更新的检查结果、调度结果和失败原因始终以 info 级日志输出，无需开启 debug；系统级 nohup 环境下安装过程的输出会追加到 `/var/log/cf-probe.log`，systemd 环境可通过 `journalctl -u 'cf-probe-auto-update-*'` 查看。

自动更新要求目标 release 提供 `checksums.txt`，且其中包含对应资产的 SHA-256；校验文件不可用、校验不符、下载为空或超出 512 MiB 时会停止本次更新，继续运行当前版本。Linux ARM32 按当前二进制构建时的 `GOARM` 选择 `armv5`、`armv6` 或 `armv7` 资产；无法确定兼容级别时跳过自动更新。ARMv6/v7 的软浮点构建也会跳过自动更新，避免替换为需要硬件浮点的发布资产。

普通用户安装时，自动更新会在 `~/.cf-probe/`（命名实例为 `~/.cf-probe-NAME/`）内下载并替换当前用户的二进制，随后退出当前进程，由 `systemd --user` 或 macOS LaunchAgent 按服务重启策略拉起新版本；不会触碰 root 路径或系统级服务。

更新检查（`api.github.com`）、新二进制下载（`github.com`）和指标上报的 DNS 解析默认使用系统原生 DNS；仅在配置了 `--install-ghproxy`（通常为系统 DNS 被污染的国内服务器）或通过环境变量 `CF_PROBE_UPDATE_DNS` 显式指定 DNS 服务器时，才启用 Agent 内置的公共 DNS 轮询解析（阿里、DNSPod、114、Cloudflare、Google，UDP 53），此时不依赖系统 DNS，内置 DNS 全部不可用时回退系统 DNS。公网 IP 查询是例外：始终走系统 DNS 并直连，不使用代理环境变量，也不使用内置公共 DNS（走代理会取到代理出口地址而非本机公网 IP）。`CF_PROBE_UPDATE_DNS` 会自动补全 `:53` 端口（如 `CF_PROBE_UPDATE_DNS=223.5.5.5`）。root/system 模式更新时 Agent 会把新二进制下载到配置目录，再调度新二进制执行自身的 `install` 完成替换并重启服务；普通用户模式按上一段直接自替换。两种模式都不经过 install.sh 和 curl；下载或调度失败时旧版本不受影响，下次检查自动重试。如 `github.com` 完全不可达，可配置 `--install-ghproxy` 代理（仅用于二进制文件下载；`api.github.com` 的版本检查始终直连，gh-proxy 类服务不支持 API 转发）。

## 支持的架构

安装脚本根据 `uname -m` 选择对应的 release 资产（资产名形如 `cf-probe-linux-<后缀>`）：

| `uname -m` | 资产后缀 |
| --- | --- |
| `x86_64` / `amd64` | `amd64` |
| `aarch64` / `arm64` | `arm64` |
| `i386` / `i686` | `386` |
| `armv5*` / `armv6*` / `armv7*` / `armv8l` | `armv5` / `armv6` / `armv7`；FreeBSD 统一为 `arm` |
| `mips*` / `mipsel` / `lmips`（32 位） | `mips`（大端） / `mipsle`（小端），字节序见下 |
| `mips64*` / `mips64el`（64 位） | `mips64`（大端） / `mips64le`（小端），字节序见下 |
| `loongarch64` | `loong64` |

MIPS 的字节序**不能**靠 `uname -m` 判断：现代 OpenWrt 内核在大端（ath79/ar71xx）和小端（ramips MT762x）设备上都返回 `mips`。安装脚本改为读取设备自身 shell 这个原生 ELF 的 `e_ident[EI_DATA]` 字节来确定字节序（探测目标不是刚下载的二进制，因为它可能正是错的那一个），据此在 `mips`/`mipsle`（及 `mips64`/`mips64le`）间选择；无法探测时按小端处理（OpenWrt 最常见的情形）。若选错字节序，内核会拒绝执行、BusyBox `sh` 会退回来把二进制当脚本报 `syntax error: unexpected "("`。

MIPS（常见于 OpenWrt 路由器）资产统一使用 `GOMIPS=softfloat` 构建：softfloat 二进制不依赖 CPU 的浮点单元，在没有 FPU 的路由器上同样可以运行，在 hardfloat 用户态上也能正常工作。`uname -m` 无法区分浮点 ABI，因此只发布这一种变体；MIPS 及其他非主流架构的 CPU 使用率使用 `/proc/stat` 采样。

未列出的架构（如 `riscv64`、`s390x`、`ppc64le`）没有发布资产，安装脚本会直接报 `unsupported architecture: <arch>`，请按 [从源码构建](#从源码构建) 自行编译。

## 安装位置

| 系统 | 二进制默认位置 | 配置文件 | 日志 |
| --- | --- | --- | --- |
| Linux non-root (`systemd --user`) | `~/.cf-probe/bin/cf-probe` | `~/.cf-probe/config.conf` | `journalctl --user -u cf-probe -f` |
| Linux / Synology DSM | `/usr/local/bin/cf-probe` | `/etc/config/cf-probe/config.conf` | `journalctl -u cf-probe -f` |
| OpenWrt | `/usr/bin/cf-probe` | `/etc/config/cf-probe/config.conf` | `/var/log/cf-probe.log` |
| FreeBSD | `/usr/local/bin/cf-probe` | `/etc/config/cf-probe/config.conf` | `/var/log/cf-probe.log` |
| macOS (`LaunchAgent`) | `~/.cf-probe/bin/cf-probe` | `~/.cf-probe/config.conf` | `~/.cf-probe/cf-probe.log` |
| Windows | `C:\Program Files\cf-probe\cf-probe.exe` | `C:\ProgramData\cf-probe\config.conf` | `C:\ProgramData\cf-probe\cf-probe.log` |

服务名默认为 `cf-probe`；使用 `-instance=NAME` 安装时服务名、配置目录、二进制和日志都带 `-NAME` 后缀（如 `cf-probe-eth1`、`~/.cf-probe-eth1`、`/usr/local/bin/cf-probe-eth1`）。服务会根据系统自动注册为 `systemd`、`OpenRC`、`procd`、`launchd`、Synology rc、Windows 计划任务，或在不支持服务管理器的环境中后台运行。

Linux 普通用户安装固定使用 `systemd --user`；root 安装仍使用系统级服务。macOS 固定使用当前用户 LaunchAgent，不再安装 root/system 版。同一实例名仍会阻止与其他用户或 root 版重复运行，但不同实例名（包括默认实例与命名实例）可以并存；重装同一实例会覆盖当前用户自己的运行实例。

## 查看状态和日志

Linux non-root (`systemd --user`)：

```bash
systemctl --user status cf-probe
journalctl --user -u cf-probe -f
```

systemd 系统：

```bash
sudo systemctl status cf-probe
sudo journalctl -u cf-probe -f
```

OpenRC（Alpine 等）：

```bash
rc-service cf-probe status
tail -f /var/log/cf-probe.log
```

OpenWrt：

```bash
/etc/init.d/cf-probe status
logread -f
```

FreeBSD：

```bash
ps aux | grep cf-probe
tail -f /var/log/cf-probe.log
```

macOS：

```bash
launchctl print gui/$(id -u)/com.cfsm.cf-probe
tail -f ~/.cf-probe/cf-probe.log
```

Windows：

```powershell
Get-ScheduledTask -TaskName cf-probe
Get-Content "C:\ProgramData\cf-probe\cf-probe.log" -Wait
```

## 卸载

推荐使用安装脚本触发卸载。脚本会下载临时 `cf-probe` 执行卸载，避免 Windows 下运行中的已安装程序无法删除自身。

Linux、OpenWrt、Synology DSM、FreeBSD、macOS：

```bash
curl -fsSL https://raw.githubusercontent.com/huilang-me/cfsm-agent/main/install.sh | sh -s -- uninstall
```

普通用户执行卸载只清理当前用户的 `~/.cf-probe/`、支持 `systemd --user` 的 Linux 用户服务或 macOS LaunchAgent 自启动项；Synology DSM、OpenWrt、Alpine/OpenRC 以及其他系统级安装请使用 root 权限卸载。root 执行卸载清理系统级安装。macOS root 卸载会同时清理 sudo 调用者对应的用户版安装；旧 root/system 版请先执行 `sudo /usr/local/bin/cf-probe uninstall` 清理，再以普通用户安装。

使用 `-instance=NAME` 安装的实例需要指定实例名卸载；`--all` 会卸载默认实例和当前权限范围内的所有命名实例：

```bash
curl -fsSL https://raw.githubusercontent.com/huilang-me/cfsm-agent/main/install.sh | sh -s -- uninstall -instance=eth1
curl -fsSL https://raw.githubusercontent.com/huilang-me/cfsm-agent/main/install.sh | sh -s -- uninstall --all
```

不带参数卸载只清理默认实例，不会影响命名实例。

Windows 请使用管理员权限打开 PowerShell：

```powershell
$script = "$env:TEMP\install-cf-probe.ps1"
Invoke-WebRequest -Uri "https://raw.githubusercontent.com/huilang-me/cfsm-agent/main/install.ps1" -OutFile $script -UseBasicParsing
PowerShell -ExecutionPolicy Bypass -File $script uninstall
```

卸载会清理当前 Go 版默认安装创建的固定位置和自启动项，不处理旧脚本或手动放置到其他路径的文件。

## 上报数据说明

Agent 优先使用 WebSocket 上报，并保留旧版 `POST` fallback。配置中的 `WORKER_URL` 仍填写 HTTP(S) 上报地址，例如 `https://example.com/update`；Agent 会把 `https://` 转为 `wss://`、把 `http://` 转为 `ws://`，路径和查询参数保持不变。WebSocket 握手使用标准 `GET + Upgrade`。

WSS 建连成功后，Agent 会等待服务端 hello：

```json
{ "type": "hello", "ts": 1720000000000, "protocol": "update" }
```

第一条有效 WSS 上报发送的就是旧 POST body，不改变 payload 结构；后续同一连接内也继续发送相同结构。旧版接收端仍可按 `REPORT_INTERVAL` 接收 `POST` fallback，`Content-Type` 为 `application/json`。为了兼容旧版接收端，`metrics` 内大多数基础指标仍以字符串上报；新增的 `disk` 磁盘 IO 对象使用数值类型。

WSS 可用且 `CONNECTION_MODE=auto` 时，Agent 使用服务端配置的 `WSS_REPORT_INTERVAL` 发送实时上报，默认 2 秒，可配置为 1-5 秒；当 `COLLECT_INTERVAL=0` 或大于该值时，实际采样间隔同步使用 `WSS_REPORT_INTERVAL`。服务端 ack 可通过 `nextWssReportAfterMs` 动态调整下一次 WSS 上报间隔，前端有实时订阅时使用该配置值；无前端访问时改用 `REPORT_INTERVAL`，但最低为 60 秒。`CONNECTION_MODE=http` 时不启动 WSS，只按 `REPORT_INTERVAL` 走 `POST /update`。服务端 `/update` WSS 使用 Durable Object 标准 WebSocket API 接收 Agent 上报，让高频业务帧按 WebSocket incoming messages 口径计量；代价是 Agent 长连接存在时 DO 会保持非休眠状态并产生 duration（GB-s）。Agent 不根据服务端 D1 写入节流丢弃实时样本，持久化频率由服务端按 `server.report_interval` 控制。WSS 高频发送只刷新 CPU、内存、网卡累计流量和网速这些轻量实时字段；磁盘容量、磁盘 IO、GPU、进程数、连接数、月流量文件统计等完整指标仍按 `REPORT_INTERVAL` 或原有探测周期刷新，并在 WSS 实时包中复用最近一次缓存值。WSS 不可用时才 fallback 到 POST；WSS 写失败会立即尝试一次 POST fallback，后续 POST 失败重试按 `REPORT_INTERVAL` 限流，避免弱网时打爆 Worker。WSS 握手整体受 10 秒 deadline 约束，连接建立后如果超过当前 WSS 上报间隔加 15 秒仍未收到服务端帧，会主动关闭连接并触发兜底流程。普通 WSS 网络错误使用指数退避重连，最小 60 秒、最大 5 分钟；认证或配置类错误（HTTP `401`/`403`/`404`、WebSocket close code `1008`、服务端 `error` 帧）会同时暂停 WSS 和 POST fallback 120 秒，避免持续消耗服务端额度。WSS 时段关闭是例外：服务端会返回 `409` 和 `wss_schedule_inactive`，Agent 临时改用 POST，不写入本地 `CONNECTION_MODE`，并在后续正常 POST 响应提示 `X-Agent-Wss-Mode: active` 时立即恢复 WSS。该能力要求 Agent `v1.0.10+`。相关日志会明确使用 `WSS connected`、`WSS ack`、`WSS error`、`WSS retry delayed`、`POST fallback delayed` 等关键字区分状态。

服务端 ack 示例：

```json
{ "type": "ack", "ts": 1720000000000, "persisted": false, "nextD1WriteAfterMs": 30000, "nextWssReportAfterMs": 60000 }
```

收到 ack 后 Agent 继续下一轮采集/发送；`persisted=false` 表示服务端未执行持久化写入，Agent 不会因此重试。服务端 error 示例：

```json
{ "type": "error", "ts": 1720000000000, "error": "unauthorized", "code": 401 }
```

收到 error 后 Agent 会立即关闭当前 WSS，并暂停 WSS 和 POST fallback 120 秒后再重试。

WSS 也支持服务端下发动态配置，配置内容复用旧 POST 响应里的 query-string body；Agent 侧最短每 1 分钟处理一次 WSS 配置下发，服务端不需要在每个 ack 中都携带配置。`configMd5` 可选，带上时会按旧 `X-Agent-Config-Md5` 逻辑更新本地配置版本；不带时 Agent 会按配置字段是否变化决定是否写入本地配置。

```json
{
  "type": "config",
  "body": "collect_interval=2&report_interval=60&reset_day=1&schema_version=6&interface=&connection_mode=auto&wss_report_interval=2&ping_mode=tcp"
}
```

也可以把配置放在 `payload` 对象中：

```json
{
  "type": "config",
  "payload": {
    "collect_interval": 2,
    "report_interval": 60,
    "reset_day": 1,
    "schema_version": 6,
    "interface": "",
    "connection_mode": "auto",
    "wss_report_interval": 2,
    "ping_mode": "tcp"
  }
}
```

完整上报结构如下：

```json
{
  "id": "SERVER_ID",
  "secret": "SECRET",
  "time": {
    "local_ts": 1754300060123,
    "accurate_ts": 1754300060000,
    "offset_ms": -123,
    "source": "date",
    "round_trip_ms": 18,
    "sample_age_ms": 29982
  },
  "metrics": {
    "cpu": "0.00",
    "ram_total": "0",
    "ram_used": "0",
    "swap_total": "0",
    "swap_used": "0",
    "disk_total": "0",
    "disk_used": "0",
    "disk": {
      "read_bps": 0,
      "write_bps": 0,
      "read_iops": 0,
      "write_iops": 0,
      "await_ms": 0,
      "util": 0
    },
    "load_avg": "0 0 0",
    "boot_time": "0",
    "net_rx": "0",
    "net_tx": "0",
    "net_rx_monthly": "0",
    "net_tx_monthly": "0",
    "net_in_speed": "0",
    "net_out_speed": "0",
    "os": "Linux",
    "arch": "amd64",
    "kernel_version": "",
    "cpu_info": "",
    "cpu_cores": "0",
    "gpu_info": null,
    "processes": "0",
    "tcp_conn": "0",
    "udp_conn": "0",
    "ip_v4": "0",
    "ip_v6": "0",
    "ping_ct": false,
    "ping_cu": false,
    "ping_cm": false,
    "ping_bd": false,
    "loss_ct": false,
    "loss_cu": false,
    "loss_cm": false,
    "loss_bd": false
  },
  "collect_interval": 0,
  "report_interval": 60
}
```

当 `COLLECT_INTERVAL > 0` 时，上报体会额外包含 `samples`。`samples` 中只包含高频采样需要的轻量字段，不包含磁盘 IO：

```json
{
  "samples": [
    {
      "ts": 1720000000000,
      "metrics": {
        "cpu": "0.00",
        "ram_total": "0",
        "ram_used": "0",
        "swap_total": "0",
        "swap_used": "0",
        "net_in_speed": "0",
        "net_out_speed": "0"
      }
    }
  ]
}
```

顶层字段：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | string | 服务器 ID，对应本地 `SERVER_ID` |
| `secret` | string | 服务器密钥，对应本地 `SECRET` |
| `time` | object | 本机墙钟与独立时间校准状态；字段见下表 |
| `metrics` | object | 当前上报周期的完整监控指标 |
| `samples` | array | 可选，仅 `COLLECT_INTERVAL > 0` 时存在 |
| `collect_interval` | number | 高频采样间隔，单位秒；`0` 表示不启用高频采样 |
| `report_interval` | number | 上报间隔，单位秒 |
| `config_schema` | string | 动态配置协议版本，当前为 `6`；WSS 建连 query、首次上报、约每 60 秒或 MD5 变化时携带 |
| `config_md5` | string | 本地保存的远端配置 MD5；首次或为空时为 `none`，WSS 建连 query 与消息字段携带，POST 保留 `X-Agent-Config-Md5` Header |

`time` 字段：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `local_ts` | number | 本次组包时的本机 Unix 毫秒墙钟 |
| `accurate_ts` | number/null | 根据最近一次 Worker 响应头 `Date` 时间样本，以单调时钟推算的 Unix 毫秒时间；首次校准前为 `null` |
| `offset_ms` | number/null | `accurate_ts - local_ts`；正数表示本机慢，负数表示本机快 |
| `source` | string/null | 成功校准后为 `date` |
| `round_trip_ms` | number/null | 最近一次成功校准请求的往返耗时 |
| `sample_age_ms` | number/null | 最近校准样本到本次组包的单调时钟年龄 |

Agent 只使用 Worker 成功 HTTP 响应里的 `Date` 头做时间校准，包括 POST 响应和 WSS 握手响应。响应头示例：`Date: Thu, 13 Aug 2026 00:23:22 GMT`。Agent 会按该格式解析为 Unix 毫秒时间戳，并结合本次请求 RTT 锚定到单调时钟。若新 `Date` 样本与当前已校准时间的差值在 20 秒内，则跳过更新；首次校准、校准过期或差值超过 20 秒时才覆盖。校准样本最长使用 24 小时。上报前会用同一锚点换算 `samples[].ts`，并校正 `metrics.boot_time`。Agent 不修改系统时间。

`metrics` 字段：

| 字段 | 类型 | 单位/取值 | 说明 |
| --- | --- | --- | --- |
| `cpu` | string | `%` | CPU 使用率，保留 2 位小数 |
| `ram_total` | string | MiB | 物理内存总量 |
| `ram_used` | string | MiB | 物理内存已用量 |
| `swap_total` | string | MiB | Swap 总量；不支持的平台为 `0` |
| `swap_used` | string | MiB | Swap 已用量；不支持的平台为 `0` |
| `disk_total` | string | MiB | 过滤并去重后的本地磁盘总容量 |
| `disk_used` | string | MiB | 过滤并去重后的本地磁盘已用容量 |
| `disk` | object | 见下表 | 磁盘总 IO 信息，采样频率跟随 `REPORT_INTERVAL` |
| `load_avg` | string | `1m 5m 15m` | 系统负载；Windows 为 `0 0 0` |
| `boot_time` | string | ms | 系统启动时间，Unix 毫秒时间戳 |
| `net_rx` | string | bytes | 当前网卡累计接收字节数 |
| `net_tx` | string | bytes | 当前网卡累计发送字节数 |
| `net_rx_monthly` | string | bytes | 当前统计周期内累计下行流量 |
| `net_tx_monthly` | string | bytes | 当前统计周期内累计上行流量 |
| `net_in_speed` | string | bytes/s | 上报周期内平均下行速度 |
| `net_out_speed` | string | bytes/s | 上报周期内平均上行速度 |
| `os` | string | - | 操作系统名称 |
| `arch` | string | - | CPU 架构 |
| `kernel_version` | string | - | 内核或系统版本 |
| `cpu_info` | string | - | CPU 型号或架构兜底值 |
| `cpu_cores` | string | count | CPU 逻辑核心数 |
| `gpu_info` | array/null | - | GPU 信息数组；不可获取时为 `null` |
| `processes` | string | count | 进程数量 |
| `tcp_conn` | string | count | TCP 已建立连接数 |
| `udp_conn` | string | count | UDP 连接或端点数量 |
| `ip_v4` | string | IP/`0` | 公网 IPv4；优先用 `WORKER_URL` 的 `/cdn-cgi/trace` 获取，失败后回退内置公共源 |
| `ip_v6` | string | IP/`0` | 公网 IPv6；优先用 `WORKER_URL` 的 `/cdn-cgi/trace` 获取，失败后回退内置公共源 |
| `ping_ct` / `ping_cu` / `ping_cm` / `ping_bgp` | string/boolean | ms/`false`/`"null"` | 电信、联通、移动、BGP 节点探测 RTT；节点未配置为 `false`，探测失败为字符串 `"null"` |
| `loss_ct` / `loss_cu` / `loss_cm` / `loss_bd` | string/boolean | `%`/`false` | 对应探测丢包率；节点未配置为 `false` |

`disk` 字段：

| 字段 | 类型 | 单位 | 说明 |
| --- | --- | --- | --- |
| `read_bps` | number | bytes/s | 上报周期内平均读取速率 |
| `write_bps` | number | bytes/s | 上报周期内平均写入速率 |
| `read_iops` | number | ops/s | 上报周期内平均读 IOPS |
| `write_iops` | number | ops/s | 上报周期内平均写 IOPS |
| `await_ms` | number | ms | 读写请求平均等待时间 |
| `util` | number | `%` | 过滤后磁盘集合的平均繁忙度，范围 `0-100` |

Linux 下磁盘 IO 使用 `/proc/diskstats` 计算，并复用磁盘容量统计的过滤和去重规则；Windows、macOS、FreeBSD 以及其他平台暂不上报复杂磁盘 IO，字段保留为 `0`。

`gpu_info` 数组元素结构如下：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `name` | string | GPU 名称 |
| `info` | number/null | GPU 使用率或平台兜底值 |
| `id` | string | GPU 序号或平台标识 |
| `mem_used` | number/省略 | 已用显存，MiB |
| `mem_total` | number/省略 | 显存总量，MiB |
| `sm_clock` | number/省略 | SM 频率，MHz |
| `power` | number/省略 | 功耗，W |

`mem_used`、`mem_total`、`sm_clock`、`power` 来自 `nvidia-smi` 详情查询（`memory.used`、`memory.total`、`clocks.sm`、`power.draw`），仅在可获取时上报，单位不支持时为 `[N/A]` 会直接省略该字段；旧驱动不支持上述字段时回退为仅上报使用率。ARM/SoC 集成 GPU 的 `sm_clock` 来自 devfreq 的 `cur_freq`（Hz 换算为 MHz），无对应数据源的字段直接省略。

POST fallback 会携带以下 HTTP 头：

| Header | 说明 |
| --- | --- |
| `Content-Type: application/json` | 请求体格式 |
| `Accept: */*` | 接收任意响应格式 |
| `User-Agent: cfsm` | Agent 标识 |
| `X-Agent-Config-Schema` | 当前配置协议版本 |
| `X-Agent-Version` | 当前 Agent 版本 |
| `X-Agent-Config-Md5` | 本地保存的远端配置 MD5；为空时为 `none` |

WSS 握手会携带标准 WebSocket Upgrade 头，并附带以下 Agent 头：

| Header | 说明 |
| --- | --- |
| `Accept: */*` | 接收任意响应格式 |
| `User-Agent: cfsm` | Agent 标识 |
| `X-Agent-Config-Schema` | 当前配置协议版本 |
| `X-Agent-Version` | 当前 Agent 版本 |
| `X-Agent-Config-Md5` | 本地保存的远端配置 MD5；为空时为 `none` |

当 Worker 下发 `rx_correction` 或 `tx_correction` 后，Agent 会额外发送一次流量校正确认：

```json
{
  "id": "SERVER_ID",
  "secret": "SECRET",
  "rx_correction": 0,
  "tx_correction": 0
}
```

其中 `rx_correction` 和 `tx_correction` 为 number，单位 GB。该确认请求只携带 `Content-Type`、`Accept` 和 `User-Agent` 头。

## Docker 部署

除安装脚本外，也可以把 Agent 以容器方式运行。镜像以 `cf-probe run` 前台模式启动，后台常驻、开机自启和崩溃重启都交给 Docker 的重启策略；容器内不使用 systemd/launchd，也不会触碰裸机安装路径。

镜像发布在 `ghcr.io/<owner>/cfsm-agent`，提供 `latest`、版本号和 commit sha 标签（多架构 `linux/amd64`、`linux/arm64`）。预发布通道为 `:snapshot`，始终指向最新一次 `main` 构建；同一镜像另带与 GitHub 预发布同名的 `Snapshot-<YYMMDDHHMM>` 时间戳标签，便于固定版本，旧的时间戳镜像只保留最新一份。

推荐以 host 网络模式运行，这样网卡流量、月流量和 TCP/UDP 连接数才是宿主机的真实数据：

```bash
docker run -d --name cf-probe \
  --restart=unless-stopped \
  --network=host \
  -v cf-probe-data:/data \
  -e SERVER_ID=SERVER_ID \
  -e SECRET=SECRET \
  -e WORKER_URL=https://example.com/update \
  ghcr.io/<owner>/cfsm-agent:latest
```

配置通过环境变量传入，名称与安装参数一致，`entrypoint.sh` 会把它们写入 `/data/config.conf`。若 `/data` 已存在配置文件，则只覆盖本次显式设置的环境变量，保留其余字段（包括服务端动态下发的 `INTERFACE`、`COLLECT_INTERVAL`、`CONNECTION_MODE`、`CONFIG_MD5` 等），因此重启不会丢失下发配置。

| 环境变量 | 说明 | 默认值 |
| --- | --- | --- |
| `SERVER_ID` | 服务器 ID，首次启动必填 | 无 |
| `SECRET` | 服务器密钥，首次启动必填 | 无 |
| `WORKER_URL` | Worker 上报地址，首次启动必填 | 无 |
| `REPORT_INTERVAL` | 上报间隔，单位秒 | `60` |
| `COLLECT_INTERVAL` | 采样间隔，单位秒 | `0` |
| `CT_NODE` / `CU_NODE` / `CM_NODE` / `BD_NODE` | 电信/联通/移动/BGP 测试节点 | 空 |
| `INTERFACE` | 指定统计网卡，多个用英文逗号分隔 | 自动汇总 |
| `RESET_DAY` | 每月流量重置日 `1-31`，`0` 表示不重置 | `1` |
| `CONNECTION_MODE` | 连接模式 `auto`/`http` | `auto` |
| `PING_MODE` | Ping 模式 `tcp`/`icmp`；`icmp` 需追加 `--cap-add=NET_RAW` | `tcp` |
| `PING_SOURCE` | Ping 探测使用的源 IP；仅安装时指定，不受服务端配置覆盖 | 空（系统路由选择） |
| `UA` | 上报请求的 User-Agent。仅在配置中尚无该键时写入（首次引导）；之后以服务端 `X-Ua` / WSS ack 下发值为准，重启不会回滚 | `cfsm` |
| `UPDATE_PROXY` | 二进制下载的 GitHub 代理前缀 | 空 |
| `CF_PROBE_DEBUG` | 设为 `1` 开启调试日志 | 空 |

修改配置：`docker rm -f cf-probe` 后用新的 `-e` 参数重新 `docker run`（挂载卷会保留，只覆盖显式传入项）。

**升级方式**：`docker pull` 新镜像后重建容器。容器内 `AUTO_UPDATE` 恒为 `0`，禁用二进制自更新——因为自替换的二进制只存在于容器可写层，重建容器或更新镜像时会被镜像内的版本重新覆盖，导致版本回退。请通过更新镜像而非容器内自更新来升级。

**与宿主安装共存**：同一台机器可以同时运行容器实例和宿主安装（root 或普通用户）。安装时会识别并跳过容器内的 `cf-probe` 实例，既不报错也不停止容器；宿主侧原有的 root 与普通用户互斥规则保持不变。多个容器之间同样互不影响。共存时必须保证每个实例使用不同的 `SERVER_ID` 和独立的数据卷，否则服务端会收到互相覆盖的数据；容器未加 `--network=host` 时流量口径也与宿主机不同。

**容器视角的监控边界**：

- 开箱即准确：CPU、内存/Swap、负载、启动时间、操作系统/内核/CPU 信息、公网 IPv4/IPv6、Ping 探测（需容器可出网）。
- 依赖 `--network=host`：网卡累计流量与网速、月流量、TCP/UDP 连接数。不加时只能看到容器自身 `eth0` 的少量流量，且容器重启后计数归零、`-interface` 指定宿主网卡会匹配为空。
- 磁盘容量：容器内先按 `statfs` 的 `f_fsid` 去重 bind mount，再把 overlay 根（overlayfs 会透传底层块数但自造 `f_fsid`）按「总容量 + 已用」合并到同盘的真实块设备，因此不会把同一块盘算两次；对**单盘宿主**，容器总/已用容量与宿主机一致。ZFS 例外：每个 dataset 的 `f_fsid` 各不相同，改按 pool 名去重，避免 Incus/LXD、TrueNAS、Proxmox 等宿主把几十个容器数据集累加成数倍容量。但**未挂载进容器的其它独立数据盘**仍无法看到（受 mount namespace 限制）。
- 本期容器方式不覆盖（值会缺失或不准）：磁盘 IO、进程数（受 pid/mount namespace 限制）、GPU（需驱动与设备透传进镜像）。这些指标在裸机安装方式下不受影响。

### 本地构建镜像

镜像不在容器内编译，需先产出静态二进制到 `dist/`：

```bash
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath \
  -ldflags "-s -w -X main.version=dev" -o dist/cf-probe-linux-amd64 ./cmd/cf-probe
docker build -t cfsm-agent:local .
```

多架构构建：

```bash
docker buildx build --platform linux/amd64,linux/arm64 -t cfsm-agent:local --load .
```

## 从源码构建

需要 Go `1.27.3` 或更新版本。

```bash
git clone https://github.com/huilang-me/cfsm-agent.git
cd cfsm-agent
go build -trimpath -ldflags "-s -w -X main.version=$(git describe --tags --always --dirty)" -o cf-probe ./cmd/cf-probe
```

构建后可直接安装：

```bash
./cf-probe install -id=SERVER_ID -secret=SECRET -url=WORKER_URL
```

前台调试运行：

```bash
./cf-probe run -config ./config.conf -debug=1
```

查看帮助：

```bash
./cf-probe help
```

## 致谢

- [komari-agent](https://github.com/komari-monitor/komari-agent)：本项目的部分监控指标统计口径参考了该项目的实现。
