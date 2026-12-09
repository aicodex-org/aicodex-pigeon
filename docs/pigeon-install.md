# aicodex-pigeon 本地打包与安装

安装包以 `aicodex-pigeon` 命名，应用界面显示「联软信鸽」。在仓库根目录使用 `go.mod` 指定的 Go 版本构建。Make 默认读取 [`release/version.yaml`](../release/version.yaml) 中的版本号，应用和安装包会使用同一个版本。要临时指定版本，可以运行 `make package-macos VERSION=0.1.1`。`dist/` 存放安装包。

## macOS

在 macOS 上安装好 Xcode 命令行工具后打包。构建机的 Go 架构决定 DMG 文件名中的 `arm64` 或 `amd64`。

```sh
make package-macos
open "dist/aicodex-pigeon-0.1.0-macos-$(go env GOARCH).dmg"
```

打开 DMG 后，将 `aicodex-pigeon.app` 拖入「Applications」。本地应用包使用临时签名。分发给其他人时，需要用自己的签名和公证流程处理。

如果装过名为 `Pigeon.app` 的内测版，请退出旧版并从「应用程序」移走旧包，再安装新包。它们使用同一个 Bundle ID 和 Pigeon 数据目录。如果你曾把命令行入口链接到旧应用路径，可以在新版「设置 → 关于」重新启用命令行入口。

## Windows

在具备 `make`、Go、POSIX shell 和 NSIS 3.11 或更新版本的环境中构建。macOS 可通过 `brew install makensis` 获取 NSIS 并交叉打包。首次构建会下载 Go 依赖和固定版本的 ConPTY 组件。默认同时生成 `amd64` 与 `arm64` 安装程序。只需要其中一种时，可以设定 `WINDOWS_ARCHES`。

```sh
make package-windows WINDOWS_ARCHES=amd64
```

在 Windows 上运行 `dist/aicodex-pigeon-0.1.0-windows-amd64-setup.exe`。安装程序为当前用户安装应用并提供开始菜单和卸载入口。升级前先退出联软信鸽。桌面运行依赖 Microsoft Edge WebView2。

从 Pigeon 的 `release` 分支构建单文件便携版。

```sh
make release-windows-portable WINDOWS_ARCHES=amd64
```

在 Windows 上打开 `dist/pigeon-windows-amd64-portable.exe`。便携版直接运行，与安装版共用用户数据目录。文件属性中的公司名应为 `Leagsoft`，文件说明为「联软信鸽」。`main` 分支的 `magpie.exe` 来自上游 Magpie 构建，仍使用原来的黑白图标。

从旧便携版升级时，先退出旧 EXE，再从原目录运行新版 EXE。如果当前用户还没有共享数据目录，新版会把旁边的 `pigeon-data` 复制到 `%USERPROFILE%\.pigeon`。原目录会保留。如果已有共享数据目录，新版优先使用它，旧便携版的数据可从旧版本导出备份后按需恢复。旧版通过自建 `.pigeon-portable` 使用独立资料目录的其他发行版，也可通过备份恢复资料。

从 Windows「已安装的应用」卸载时会保留共享数据。如果通过信鸽移动过数据目录，请先在「同步与备份」中将数据移回，再执行应用内的完整卸载。

## Linux（Debian / Ubuntu）

在与目标机器同架构、兼容的 Debian 或 Ubuntu 环境中构建。选择带 GTK 3 和 WebKitGTK 4.1 开发包的发行版。使用目标部署环境中最旧的发行版构建，生成包的依赖将反映该构建环境。

```sh
sudo apt install build-essential pkg-config dpkg-dev libgtk-3-dev libwebkit2gtk-4.1-dev libwayland-dev
make package-linux
sudo apt install "./dist/aicodex-pigeon-0.1.0-linux-$(dpkg --print-architecture).deb"
```

包名是 `aicodex-pigeon`，应用可从桌面菜单打开，也可用 `pigeon app` 启动。卸载时先退出应用。如果需要解除已接入的 Agent 和登录项，可以用当前用户运行 `pigeon uninstall --keep-data`，再运行 `sudo apt remove aicodex-pigeon` 移除系统安装包。

## 与 Magpie 同时运行

Pigeon 的 Bundle ID 是 `com.leagsoft.pigeon`，可执行文件是 `pigeon`，链接协议是 `pigeon://`。Windows、macOS 和 Linux 的各发行版默认使用 `~/.pigeon` 保存主数据，Windows 对应 `%USERPROFILE%\.pigeon`。缓存和桌面日志默认在其 `cache` 和 `logs` 子目录，Windows 的主窗口 WebView2 数据在 `webview2` 子目录。网关使用 `127.0.0.1:9545`。按需启动 Web 模式时，默认监听 `127.0.0.1:9550`。启用了 XDG 路径的环境使用相应的 `pigeon` 子目录。

从旧安装版升级且尚无 `~/.pigeon` 时，信鸽继续使用 `~/.config/pigeon` 和 `~/.cache/pigeon`，保留已有 Agent 路径、数据目录链接及系统凭据关联。运行 `pigeon data where` 可确认实际路径。

设置中显式指定的端口和 `PIGEON_ADDR` 仍优先于默认值。客户端或容器端口映射如果写死了旧端口，请与实际监听地址保持一致。

1. 保持 Magpie 运行，再打开 Pigeon。菜单栏应出现独立的信鸽图标，打开后可以看到「联软信鸽」。
2. 两个应用均运行时，用 `lsof -nP -iTCP:3425 -iTCP:9545 -sTCP:LISTEN` 核对各自的默认网关端口。退出 Pigeon 后确认 Magpie 仍在监听。
3. 通过 `pigeon data where` 检查 Pigeon 的数据目录。外部 Agent 的配置由该 Agent 共用。已经由 Magpie 接管的同一套配置，须先在 Magpie 中断开，或为 Pigeon 选用独立的 Agent 配置。

## 其他构建目标

| 目标 | 命令 |
| --- | --- |
| Windows 便携版 | `make release-windows-portable` |
| Linux 便携版 | `make release-linux` |
| 多平台 CLI、TUI 与 Web | `make release-cli` |
| 容器镜像 | `docker build --build-arg VERSION=0.1.0 -t pigeon:0.1.0 .` |

更新图标源文件 `build/icon/pigeon.png` 后，运行 `make icons` 重新生成 macOS、Windows、托盘、浏览器及扩展使用的资源。

## 图标源稿

源稿由内置图像生成工具生成，保留透明外沿。生成时使用以下提示词。

> Use case: logo-brand. Asset type: original square application icon for Pigeon (联软信鸽), an enterprise desktop AI gateway. One clean white carrier pigeon in upward-right flight, seen in profile, with a small vivid light mint-cyan wing accent that subtly suggests the flap of an envelope. Strong continuous silhouettes, each feature broad and friendly, with a full chest and short beak so the bird reads as pigeon rather than a gull. Center the mark within a solid deep indigo-blue squircle, very subtle tonal depth, with a clear negative space margin and fully transparent pixels outside the rounded corners. Calm, modern enterprise icon. One single composition on a square canvas. Squircle centered approximately 88% of the full canvas, bird approximately 63% of squircle. Crisp flat vector-like finish, no thin strokes, legible at 16 pixels, suitable for a macOS Dock and Windows desktop. No typography, lettering, watermark, app mockup, extra objects or external shadows.
