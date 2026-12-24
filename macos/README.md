# AgentBoard 原生 Mac App（可选）

面向 macOS 14.2+ 的独立原生客户端（AppKit + SwiftUI），**零 HTML / 零 WebView / 零 Electron / 免 99 美元 Apple 公证费**。底层 100% 复用同仓 Go `agentboard` 引擎，数据目录与终端版完全互通。

- **顶部菜单栏 Popover**：SF Symbol + 5 态彩色计数角标（含红色 `看板异常` 自救条），一键打开产物、复制任务书、内联验收/打回（默认勾选「打回后自动复制返工任务书」）、`+ 新建`、`打开看板`；底栏 `···` 菜单含复制 MCP 配置、开机自动启动开关与退出。
- **独立四列看板主窗口**：`待开始 / 进行中 / 待验收 / 已暂停` 四列泳道、分区/责任方筛选与关键词搜索；右侧详情 Inspector 支持清单、产物打开/访达定位/QuickLook 快速预览、完整验收与打回记录及全状态人类操作（开工、提交、验收、打回、暂停、恢复、作废）。
- **卡片右键菜单**：按当前状态严格对齐状态机（已暂停只露「恢复到进行中」），常用动作一键选中卡片并直接展开对应内联表单。
- **基础字段轻量编辑**：活跃任务的标题、目标、下一步与验收清单文本可在详情页内联编辑（CAS 指纹校验防覆写；已勾选条款只能继承、绝不能人工改勾，新增条款一律未勾——人定条款、Agent 勾进度、人把验收关）。
- **历史归档只读视图**：顶栏时钟按钮或 `⌘⇧A` 打开「历史归档」面板（`860×580` Sheet），支持全部/已通过/已作废筛选、关键词搜索、键盘上下选择；右侧只读详情可打开 / 访达定位 / QuickLook 预览历史产物。`archive/done/` 只读不可变，无任何编辑或反归档入口。
- **产物安全预览**：QuickLook 前必须先过 Go 引擎 `resolve_artifact` 七步校验 + 本地可执行/脚本/安装包风险检查，命中风险一律不预览不打开，降级为访达定位。
- **开机自启**：基于 `SMAppService.mainApp` 的登录项开关（主窗口与 Popover 的 `···` 菜单）；注册后需在「系统设置 → 通用 → 登录项」批准。注意 ad-hoc 签名每次重编 CDHash 都会变，可能使已注册登录项失效——长期使用请按上文配置 `AGENTBOARD_SIGN_IDENTITY` 自签证书。
- **实时自动刷新**：原生 `FSEventStream`（只放行 `tasks/`、`archive/done/`、`archive/paused/` 的规范任务文件，`mains/`、`archive/mains/` 的规范主线文件及 `config.toml`。忽略计数器、临时文件与锁）+ 30 秒兜底。v1.3 的 Hook 感知在数据目录新增 `events.jsonl` 与 `hook_cursors/`，两者天然不在白名单内，不会触发多余刷新。
- **一键接入**：在终端运行 `agentboard enable` 即可把公共 CLI 的 MCP 与感知 Hook 托管接入 Claude Code / Codex / Antigravity / ZCode（`agentboard status` 体检、`disable` 撤回）；绝不要把本 App 内置的 `Contents/Helpers/agentboard` 写进任何客户端配置——`enable` 会自动拦截该路径。
- **构建隔离**：`AgentBoard.app/Contents/Helpers/agentboard` 单独使用 `-tags appapi` 编译；公共 CLI/MCP（`~/.local/bin/agentboard`）默认不编入 `app-api` 及批量验收能力，CLI `accept` 维持 TTY 确认闸门，`hook` 仅限宿主对话口令接入。

## 长期主线与验收接力

1. 主窗口默认只显示四列。点左上角侧栏按钮或按 `⌘⇧L` 展开 224pt 抽屉。选择全部任务、未归属卡或一条主线。收起抽屉后，画布上方仍可退出筛选。搜索支持主线编号和标题。
2. 点「+ 主线」打开 440pt 表单。填标题，选择分区允许的项目目录，目标可留空。编辑时目录只读。点「新建下一步子卡」会预填主线和目录，也可以在现有活跃卡详情里改绑或解绑。
3. 选中主线后，右侧显示已完成、作废、活跃及暂停阶段。点击历史节点原地查看只读详情，支持 QuickLook 和访达定位。按 Esc 返回阶段链，再按一次收起详情。完结主线保留子卡，需要时可重新激活。
4. 点击通过后，可直接确认归档，也可勾选「顺手建下一步任务」。填标题并选择待开始或先暂缓。主窗口还能选责任方、主线及是否复制任务书。新卡继承源卡目录，成功后自动选中。Popover 只显示接力开关、标题与去向，按 Esc 先取消表单，再按关闭。
5. 主窗口和 Popover 两处 `···` 菜单共用「顶栏显示『待开始』计数」设置。默认关闭时，仅有待开始卡的系统菜单栏显示灰色「看板 0」。打开工作区仍会看到实际待开始数。主线与暂停卡均不占顶栏提醒。

## 快速验收一组任务

待验收超过 4 张且至少两张同组时，菜单栏自动折叠。已有主线的任务按主线分组，其余按项目目录分组。组间按最大编号从大到小排列，展开后按编号从小到大阅读。待验收超过 1 张时，刷新按钮左侧可以切换平铺和分组，本次运行期间保留选择。

- 展开组头可逐项查看、通过、打回或复制任务书。点标题进入主窗口。组头的文档按钮打开编号最大那张卡的首个产物。
- 点「全过」先看总数和前四个编号，悬停可查看完整编号。只有再点左侧的「确认全部通过」才会归档。单次最多 50 张，归档后不可撤销。需要接力时单独验收该卡。
- 点「取消」、按 Esc、切换布局或关闭弹窗均可撤销确认。同组成员或指纹变动也会自动取消。预检失败时整批保持原样。遇到磁盘故障，先查看已归档数，悬停查看错误详情，再刷新核对剩余任务。

## 环境要求

- macOS 14.2 或更高版本（Apple Silicon 与 Intel 均动态适配 `uname -m`）
- Go 1.24+
- Xcode Command Line Tools（**无需安装 Xcode.app**）

> 注：本机无 Xcode 时缺失 `SwiftUIMacros`，源码全部禁用 `@State` 与 `@Observable`，状态统一由 `@MainActor ObservableObject` + `@Published` 管理。

## 构建、测试与安装

在仓库根目录执行：

```sh
# 1. 运行纯 CLT 无 XCTest 逻辑测试
bash macos/Tests/run_tests.sh
swiftc -typecheck -swift-version 5 -target "$(uname -m)-apple-macosx14.2" \
  macos/Sources/Core/*.swift macos/Sources/UI/*.swift

# 2. 构建并安装到 ~/Applications/AgentBoard.app（默认 ad-hoc 签名；若 ~/.local/bin/agentboard 已存在会同步重编无 app-api 的公共 CLI）
bash macos/build.sh

# 首次安装或强制重装公共无 app-api 的 ~/.local/bin/agentboard（供 MCP 客户端调用）
bash macos/build.sh --install-cli
```

### 跨重编保留文件夹授权（可选，免 99 美元）

ad-hoc 签名每次重编指纹都会变化；如需固定签名身份，可在「钥匙串访问」创建本机代码签名证书并设为「始终信任」，然后执行：

```sh
AGENTBOARD_SIGN_IDENTITY="你的证书名" bash macos/build.sh
```

脚本会取证书 SHA-1 哈希由内向外先签 Helper 再签 `.app`，并逐层执行 `codesign --verify --strict`。证书缺失或未信任时直接报错退出，不会悄悄降级。

## 与 SwiftBar 插件切换

若此前使用过 SwiftBar 的 `agentboard` 插件，安装脚本会在末尾打印两步只读下线提示（不会擅自修改你的配置）：

1. 注释掉 `${XDG_CONFIG_HOME:-$HOME/.config}/agentboard/config.toml` 中的 `swiftbar_plugin`；
2. 执行 `open -g "swiftbar://disableplugin?name=<插件名>"` 停用旧顶栏插件，避免顶栏出现双角标。

## 卸载

1. 退出 `AgentBoard.app`；
2. 删除 `~/Applications/AgentBoard.app`（任务数据仍在 `~/.local/share/agentboard/`，不会被删除）。
