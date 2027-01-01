# ZWRT U-Boot 一键刷机工具 · Windows x64

> 开源仓库：https://github.com/1948067484/zwrt-uboot-oneclick  
> 直接下载已编译的 Windows x64 版：https://github.com/1948067484/zwrt-uboot-oneclick/releases/latest

## 功能
- **全新深色界面（v1.0.25）**：界面升级为 WebView2 深色现代风格（左侧状态与 5 步流程 + 右侧状态 / 连接 / 刷机素材 / 运行日志 + 底部主操作栏，自定义标题栏支持拖动与最小化 / 关闭），所有刷机、校验与安装器逻辑保持不变。运行需要系统已安装 Microsoft Edge WebView2 Runtime（Windows 11 及大多数 Windows 10 已自带）。
- 内嵌 `zwrt-uboot` 最新构建 `165827ec`（GitHub Actions Run `51747037294`）的 **全部 30 款量产机型**单文件安装器（`assets/installers/`，含新增 ZTE G100）。
- 支持 **SSH / Telnet 两个按钮切换连接**：切换时自动在 22 / 23 端口间切换；Telnet 为明文，仅建议在可信局域网使用。切换到 Telnet 时会询问“当前设备是否运行原厂固件？”：
  - 选择“是”：强制从“原厂固件模式机型”下拉框手动选择机型，不自动猜测；未选择时点击“一键刷入 U-Boot”会被拦截，选择机型后点击“原厂固件刷 U-Boot”或“一键刷入 U-Boot”都会执行原厂固件刷写流程。
  - 选择“否”：按 ZWRT / OpenWrt 固件继续正常自动检测与一键刷入流程。
- 支持填写账号、密码，以及 **无密码登录**（勾选“无密码登录”或密码留空）；Telnet 同时兼容需要密码、空密码、以及免登录直接进入 shell 的设备。Telnet 使用普通账号（如 `admin`）登录后若当前不是 root，会自动执行 `su -` 提权（若提示密码则使用登录密码）；root 登录会直接通过 UID 判定跳过 `su`，且对无法关闭 tty 回显的原厂固件做了命令回显过滤和 BusyBox `stty` 兜底。
- 自动读取 `/proc/device-tree/compatible`、DT model、`/tmp/sysinfo/*`、`ubus system board`、`/proc/mtd`，自动匹配机型并校验 ARM64 架构与 boot 分区大小；型号不匹配或存在歧义时拒绝刷写。识别 `DISTRIB_ID='ZWRT'` 的 ZWRT 固件（并回退读取 `/etc/os-release`），不再将 ZWRT 误判为原厂固件；`uname -m` 偶发空输出时自动重试并回退到 `/bin/uname`、BusyBox `uname`、`uname -a`；若原厂固件 `uname` 完全失效，则从 `/proc/cpuinfo`（ARM64 `CPU architecture: 8` / `AArch64`）及 `/bin/busybox` ELF 头 `e_machine` 识别架构。
- Telnet 上传安装器采用 HF3 方案：每行不超过 200 字符、每 4 行用会话随机标记与批次号确认；先以 256 字节全字节值样本自检，再依次尝试 base64、xxd、awk 十六进制和 printf 八进制，最终以远端 SHA256 校验通过后才提交正式文件，并支持「仅测试上传」只读排查。
- 原厂 G7615 V1 的通用 DT model `ZTE 132S` 会在同时匹配到 `mtd1 (u-boot)=3072 KiB` 和完整 G7615 V1 原厂分区布局时自动识别为 `g7615`；不满足完整布局时仍要求手动选择。
- 即使原厂设备缺少 `base64`、`xxd`、`awk`，也可回退到 POSIX `printf` 八进制写法完成传输；临时文件位于 `/tmp/.zwrt-*`，校验失败自动清理。
- **原厂固件刷 U-Boot**：设备当前运行原厂固件（无 OpenWrt release）时自动启用 `--force-board` 原厂强刷模式；若只读体检报告原厂 Stage-2 含 `bootzpon=1`，刷写前会二次确认并自动附加 `--force-bootzpon` 以通过安装器 FAIL-CLOSED 门禁；也可点击“原厂固件刷 U-Boot”按钮，在下拉框手动指定机型（适用于原厂 DT compatible 为 `zte,133` 等通用值、无法自动识别的情况）。强刷模式强制要求已确认 boot/u-boot 分区并与机型 `mtd1_size` 完全一致。
- 成功判定同时兼容普通分支与 bootzpon hook 分支的安装器输出（`DONE! ZWRT U-Boot installed safely` 与 `DONE! ZWRT U-Boot + 22B bootzpon hook + env ... installed!`），避免原厂 hook 机型已成功刷入却被误报“未检测到 DONE 标记”；卸载/还原成功判定同样兼容两种原厂引导恢复文案。
- **安装器来源可切换**：默认使用内嵌 30 款安装器；可点击“选择本地安装器…”临时选用本地 ARM64 单文件安装器，或点击“远程获取最新安装器”按目标机型（优先使用“原厂固件模式机型”下拉框，其次上次自动检测结果）从 GitHub `1948067484/zwrt-uboot` 最新 Release 下载 `zwrt-uboot-install-<slug>`，核对 Release 的 `SHA256SUMS` 并校验 ARM64 ELF 后启用，同时缓存到 EXE 同目录 `installers/<release-tag>/`。若远程 Release 早于当前内置构建、缺少目标机型安装器或缺少校验文件，会拒绝替换并保留当前安装器；点击“恢复内置安装器”可立即还原。本地/远程覆盖仅影响本次运行。
- **未知机型自定义安装器模式（v1.0.24 新增）**：选择本地 ARM64 安装器并勾选“自定义安装器模式（未知机型）”后，工具允许跳过内置机型匹配，将目标机型标记为自定义并强制附加 `--force-board`（跳过 DT compatible 校验）；但仍必须先通过安装器自身的 `--check` 只读体检（MTD 分区大小、擦除块、boot 镜像布局）才会继续刷写，且刷写前会弹出高风险确认。
- 一键流程：上传安装器 → 远端 SHA256 校验 → `--check` 只读体检 → 只读时自动加载 `mtd-rw` → `--flash`（Slot B → Slot A → Env + 全分区回读校验）→ 自动下载原厂引导备份到 EXE 同目录 `backups/`。
- 支持“仅做只读体检 (--check)”与“卸载/还原原厂引导 (--uninstall)”。
- 仅在 `--check` 报告 boot 分区 `rw=NO`（例如 ZWRT/OpenWrt 下由 DTS 锁只读）时才加载 `mtd-rw.ko`：优先加载设备已有模块，其次读取 EXE 同目录覆盖文件，最后使用工具箱内置的 `mtd-rw.ko`（适配 ZWRT `7.3.10` 内核，校验 `uname -r` 与模块 `vermagic` 一致后才上传）。**原厂固件 boot/mtd1 本身可写，不需要解锁，也不会尝试加载 `mtd-rw.ko`。**
- 默认不自动重启设备；不修改原厂 Stage-1/Stage-2。
- 注意：`g100s_17n3` 默认锁死 mtd1 写入，仅支持 TTL 纯内存测试，界面会拒绝一键刷入。

## 使用
1. 双击 `ZWRT-U-Boot-OneClick-Windows-x64.exe`。
2. 选择连接方式：`● SSH（加密）` 或 `● Telnet（明文）`；端口默认 22 / 23，可手动改。选择 Telnet 时会先询问是否为原厂固件；若选“是”，必须在“原厂固件模式机型”下拉框手动选择机型，再点击“原厂固件刷 U-Boot”（或点击“一键刷入 U-Boot”转入原厂流程）。
3. 填写设备 IP（默认 `192.168.1.1`）、端口、用户名、密码；无密码设备勾选“无密码登录”。
4. 如需使用新安装器，在“安装器来源”中点击“选择本地安装器…”选择本地文件，或点击“远程获取最新安装器”按目标机型从 GitHub 最新 Release 下载并校验；不需要时点击“恢复内置安装器”。未知机型请先选择本地安装器，再勾选“自定义安装器模式（未知机型）”；工具会强制 `--force-board`，最终仍以安装器 `--check` 校验结果为准。
5. 点击“自动检测型号”确认匹配结果，或直接点击“一键刷入 U-Boot”。若 Telnet 传输出错，可先点击“仅测试上传”验证传输链路。
6. 原厂固件（例如 DT compatible 为 `zte,133`、型号无法自动识别）请点击“原厂固件刷 U-Boot”，必要时在“原厂固件模式机型”下拉框手动指定机型；工具会校验 boot 分区大小并要求二次确认。
7. 刷写成功后按提示重启设备；原厂引导备份保存在 EXE 同目录的 `backups/`。

## 重新构建（Linux 交叉编译）
```bash
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -buildvcs=false \
  -ldflags "-H=windowsgui -buildid=" -o zwrt-uboot-oneclick.exe .
```
界面为 `ui/index.html`（通过 `go:embed` 内嵌，逻辑桥接见 `ui_web.go`）。图标/清单资源位于 `app.ico`、`app.manifest`、`rsrc_windows_amd64.syso`。

## 单元/模拟测试
```bash
go test boards.go device.go mtdrw.go sshclient.go telnetclient.go transfer.go installersource.go telnetflow.go \
  boards_test.go ssh_integration_test.go telnet_integration_test.go transfer_test.go installersource_test.go telnetflow_test.go
```
包含 30 款最新安装器内嵌校验、内置 `mtd-rw.ko` 内核匹配校验、型号匹配歧义/大小校验、模拟 SSH 全流程、模拟 Telnet（有密码/无密码/免登录/原厂固件模式）全流程、本地安装器格式/机型匹配校验，以及远程 Release 下载、`SHA256SUMS` 校验、拒绝旧 Release、Telnet 原厂固件流程路由测试。

## 免责声明与注意事项
- 本工具会写入设备 Flash 引导分区，存在变砖风险；请仅在**你拥有或已获授权**的设备上使用，并自行承担刷机风险。
- 使用前请确认设备型号、boot 分区大小与所选安装器完全一致；不确定时先点击“自动检测型号”或“只读体检”。
- “自定义安装器模式（未知机型）”仅用于你已确认安装器与硬件布局匹配的未知机型：它跳过内置机型表与 DT compatible 校验，只依赖安装器自身的 `--check` 布局审计；选错安装器仍可能变砖。
- 原厂固件强刷模式（`--force-board`）会绕过 DT compatible 校验，必须人工核对机型与 boot 分区大小。
- Telnet 为明文传输，仅建议在可信局域网内使用；优先使用 SSH。

## 致谢

- 特别致谢 **禹城西** 提供原厂上传思路。

## 第三方组件与许可
- 本项目源代码采用 [MIT License](LICENSE)。
- `assets/installers/` 中的单文件安装器由 [zwrt-uboot](https://github.com/1948067484/zwrt-uboot) 构建（构建标识 `165827ec`），其中 U-Boot 相关代码遵循其上游许可证（见 zwrt-uboot 仓库中的 `COPYING`）。
- 内置 `assets/mtd-rw.ko` 为 GPL 内核模块（适用于 ZWRT 7.3.10 内核，解锁只读 MTD 分区用于刷写）。
- GUI 使用 [github.com/lxn/walk](https://github.com/lxn/walk)，SSH 使用 [golang.org/x/crypto/ssh](https://pkg.go.dev/golang.org/x/crypto/ssh)。
