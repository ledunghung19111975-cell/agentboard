# AgentBoard

人建卡、分派、验收（原生 Mac App、终端看板或菜单栏确认框），Agent 经本地 MCP 回写进度的多 Agent 任务看板。

- **待验收闸门**：Agent 只能把任务推进到「待验收」，结项、打回、暂停只留给人操作。
- **跨平台任务书**：一份标准化任务书贴给任意支持 MCP 的 Agent，进度汇到同一块看板。
- **干净**：核心是单二进制、纯终端界面，没有 HTML / WebView / Electron；macOS 另有可选的原生 SwiftUI App（免 99 美元公证，见 [macos/README.md](macos/README.md)）；数据是本地 Markdown 文件，不联网、不写遥测。

**v1.6.0** 支持在对话里用 `通过：` 或 `通过 T-017` 验收任务。发送口令后会直接归档，请先核对产物。详见[聊天口令](#聊天口令)和[升级更新](#升级更新)。

本版也包含 v1.5 的任务卡复用、菜单栏分组与[同组批量验收](macos/README.md#快速验收一组任务)。查看 [v1.5～v1.6 更新日志](CHANGELOG.md)。

v1.4 新增长期主线与验收接力。按 `⌘⇧L` 打开主线抽屉，可以回看已归档阶段，或在验收时顺手创建下一张任务卡。主线本身不占用菜单栏提醒。

核心引擎（MCP 服务 + 命令行 + 四列终端看板）+ 独立原生 Mac App（顶栏 Popover + 一体化四列看板主窗口 + 详情 Inspector + 历史归档只读视图 + 卡片右键与轻量编辑 + 产物 QuickLook 预览 + 开机自启）+ 一键托管接入（`enable` / `status` / `disable`）与 Hook 感知闭环（开场摘要、验收/打回自动通知、聊天口令验收与打回）。架构与设计详解见 [项目介绍](docs/项目介绍.md)，macOS 客户端构建与使用见 [macos/README.md](macos/README.md)。

## 闭环

```text
① 人建任务：目标 + 项目目录 + 2~5 条验收清单
        ↓
② 人复制任务书，贴给 Agent
        ↓
③ Agent 经 MCP 登记开工、勾选清单、登记产物
        ↓
④ Agent 提交待验收（summary、artifacts、verification）
        ↓
⑤ 人在原生 Mac App、终端看板或菜单栏确认框里打开产物核验：通过则归档，不满意则填原因打回
```

## 安装

需要 Go 1.24 或更高版本。

```sh
go build -tags='' -o agentboard ./cmd/agentboard
```

产物是一个单文件可执行程序，放到 `PATH` 里任意位置即可。macOS 与 Linux 的系统能力调用都已实现，但只在 macOS 上实测过。

### 升级更新

已经克隆并安装过的用户，在原仓库更新并重新构建。升级沿用原来的任务目录和配置，无需重新建卡。

```sh
# 在原克隆目录的 main 分支执行
git pull --ff-only origin main
bash macos/build.sh --install-cli
"$HOME/.local/bin/agentboard" version
"$HOME/.local/bin/agentboard" status
```

仅使用 CLI、TUI 或 MCP 时，把上面的 `bash macos/build.sh --install-cli` 换成下列两行。原来安装在其他目录的用户请沿用原路径，确保客户端与终端指向同一份新程序。

```sh
mkdir -p "$HOME/.local/bin"
go build -tags='' -o "$HOME/.local/bin/agentboard" ./cmd/agentboard
```

本版 `version` 应显示 `agentboard 1.6.0`。`status` 只检查现有接入。已有配置指向原安装路径时可直接使用。

如需刷新受管配置，先用 `agentboard enable --dry-run` 预览，再运行 `agentboard enable`。两条命令都应沿用原来的 `--provider` 和 `--mcp-only` 选项。不指定平台时会探测所有支持的客户端，省略 `--mcp-only` 会同时安装 Hook。重复执行会保留手动配置。

更新后重新打开 Mac App，并重启使用 AgentBoard 的 MCP 客户端。运行 `agentboard main ls` 确认 CLI 已支持主线。旧版可能无法读取带 `main_id` 或 `from_task_id` 的卡片，请同步升级各个入口。Codex 首次启用 Hook 需在会话里运行 `/hooks` 信任。

## 五分钟上手

```sh
# 1. 配置（可省略，省略时数据放在 ~/.local/share/agentboard，只有一个覆盖主目录的分区）
mkdir -p ~/.config/agentboard && cp config.example.toml ~/.config/agentboard/config.toml

# 2. 建任务：项目目录必须真实存在并落在某个分区的 allow_roots 内；验收清单 2~5 条
agentboard new --title "补齐离线回归评测" --dir ~/Projects/personal/demo \
  --goal "完成固定回归并输出差异报告" \
  --check "跑通固定回归脚本" --check "核对错例并输出报告" --check "人工抽查核心指标"

# 3. 复制任务书，贴给任意平台的 Agent
agentboard brief T-001 --copy

# 4. Agent 干活期间随时看板：按 Enter 看详情，o 打开产物，a 通过，r 打回
agentboard ui

# 人自己做的任务不经 Agent：建卡后用命令行推进
agentboard new --title "整理笔记" --dir ~/Projects/personal/demo --check "归档旧笔记" --check "更新索引"
agentboard start T-002                        # 待开始 → 进行中
agentboard submit T-002 "做完了" "逐条核对过"   # 进行中 → 待验收
```

命令行同样可以验收：`agentboard accept T-001`（交互式终端里要输入任务编号确认；菜单栏调用加 `--dialog`，弹系统确认框）、`agentboard reject T-001 "<原因>"`。

## 长期主线与验收接力

同一项目可以有多条主线，也可以保留独立任务。下面以发布手册为例。在已配置的项目目录里运行，按实际输出替换示例编号。

```sh
agentboard main new --title "发布手册" --dir . --goal "交付可复现的安装说明"
agentboard new --main M-001 --title "整理手册" --dir . \
  --check "写出安装步骤" --check "复核示例"
agentboard main show M-001
```

当第一张卡已提交待验收，检查产物后可在交互式终端执行以下命令。核对摘要，再输入源卡编号确认。

```sh
agentboard accept T-001 --next-title "补充发布说明" --next-status todo --next-owner 用户
```

新卡继承源卡目录，并用 `from_task_id` 记录来源。默认接入原卡仍在推进的主线，原主线缺失或已完结时改建独立卡并提示。主线文件损坏会中止接力。用 `--next-main none` 明确建独立卡，或指定同分区的活跃主线。用 `--next-status paused` 可先暂缓，恢复后进入进行中。所有 `--next-*` 选项都要求提供 `--next-title`，且不能与 `--dialog` 同用。

## 命令

| 命令 | 作用 |
|---|---|
| `main new --title <标题> [--dir .] [--goal <目标>] [--zone <分区>]` | 建主线，默认项目目录为当前目录 |
| `main ls [--zone <分区>] [--all]` / `main show <M-NNN>` | 列出推进中的主线，`--all` 包含已完结主线。`show` 查看阶段链 |
| `main edit <M-NNN> [--title <标题>] [--goal <目标>]` | 修改标题或目标，目录固定 |
| `main finish <M-NNN>` / `main reopen <M-NNN>` | 完结或重新激活主线。保留原有子卡及历史，完结期间不能挂新卡 |
| `new --title --dir --check … [--zone --goal --owner --next --platform --main]` | 建任务。`--dir` 省略取当前目录，`--zone` 省略按目录自动判定 |
| `ls [--zone --status --owner --paused]` | 列出任务，默认不含已暂停 |
| `show <ID>` | 查看任务全文 |
| `brief <ID> [--copy]` | 输出标准化任务书；`--copy` 直接进剪贴板 |
| `open <ID> [序号] [--reveal]` | 用系统默认应用打开产物；`--reveal` 在文件管理器里定位 |
| `start <ID> [--platform <平台>] [--next "<下一步>"]` | 待开始 → 进行中。给了平台表示已派给该平台的 Agent，记录平台，责任方为用户时转为 Agent，显式指定的「外部」保持不变；不给则责任方不变 |
| `submit <ID> "<完成了什么>" "<已跑的检查与未覆盖项>" [--artifact <路径>] [--platform <平台>]` | 进行中 → 待验收。`--artifact` 可重复 |
| `accept <ID> --next-title <标题> [--next-status todo\|paused] [--next-owner 用户\|Agent\|外部] [--next-main M-NNN\|none]` | 验收并新建下一步。默认待开始，责任方为用户 |
| `accept <ID> [--dialog]` | 验收通过并归档。终端里必须交互输入任务编号确认；菜单栏调用加 `--dialog`，弹系统确认框 |
| `reject <ID> "<原因>"` 或 `reject <ID> --dialog` | 打回，任务回到「进行中」并交给 Agent；`--dialog` 弹窗填原因（菜单栏调用） |
| `pause <ID> "<原因>" "<恢复条件>"` | 暂停并归档到 `archive/paused/` |
| `resume <ID>` | 恢复已暂停的任务 |
| `void <ID> ["<原因>"]` | 作废误建的任务，编号不回收 |
| `ui` | 四列终端看板 |
| `bar [--zone <分区>]` | 输出 SwiftBar 菜单栏插件文本；通常由插件脚本定时调用 |
| `mcp --zone <分区>` 或 `mcp --auto-zone [--verbose]` | 启动 MCP 服务，两种模式必须且只能选一个；`--verbose` 把请求日志写到 stderr |
| `enable [--dry-run] [--mcp-only] [--provider <claude,codex,agy,zcode>] [--bin <路径>]` | 一键托管接入：自动探测本机已装的 Claude Code / Codex / Antigravity / ZCode，非破坏性写入 agentboard MCP 与感知 Hook；未安装的平台自动跳过，不建目录 |
| `disable [--dry-run] [--provider <…>]` | 精准撤回受管（`--managed-by agentboard`）的 MCP 与 Hook；手工配置、其他工具的 Hook 与通用设置文件一律不动 |
| `status [--provider <…>] [--json]` | 一屏体检：CLI、配置、数据目录与各平台托管状态；`--json` 供脚本消费 |
| `hook --provider <claude\|codex\|agy\|zcode> --managed-by agentboard` | Hook 感知入口，由 `enable` 写入的 Hook 配置自动调用，一般无需手动执行 |

全局参数放在子命令之前：`--config <配置文件>`、`--data-dir <数据目录>`、`-v` 或 `--version`。子命令自己的参数可以写在任务编号等位置参数的前面或后面，`agentboard brief T-001 --copy` 与 `agentboard brief --copy T-001` 等价。退出码：`0` 成功，`1` 业务失败，`2` 用法错误。

### 看板按键

| 按键 | 看板 | 详情 |
|---|---|---|
| `h` `l` `←` `→` | 切换泳道 | — |
| `j` `k` `↑` `↓` | 选择任务 | 切换产物 |
| `Enter` / 空格 | 查看详情 | 打开所选产物 |
| `c` | 复制任务书 | 复制任务书 |
| `o` / `f` | 打开 / 定位第一个产物 | 打开 / 定位所选产物 |
| `a` | 验收通过（再按 `y` 确认） | 同左 |
| `r` | 填原因打回 | 同左 |
| `Tab` | 宽终端切换分区，窄终端切换泳道 | — |
| `z` | 切换分区 | 切换分区 |
| `R` | 重新读取 | — |
| `?` | 帮助 | 帮助 |
| `q` `Ctrl+C` | 退出 | `q` 返回看板 |
| `Esc` | — | 返回看板 |

终端宽度不足 99 列时四列放不下，退化为一次显示一个泳道。帮助页高过屏幕时用 `j` `k` 滚动。

## 配置

配置文件是 `~/.config/agentboard/config.toml`（或 `$XDG_CONFIG_HOME/agentboard/config.toml`），完整样例见 [config.example.toml](config.example.toml)。没有这个文件时使用默认值。

```toml
data_dir = "~/.local/share/agentboard"

# 可选：写盘后自动刷新的 SwiftBar 插件名（本机实测 SwiftBar 2.1.1 按短名匹配）
# swiftbar_plugin = "agentboard"

[[zones]]
name = "personal"
allow_roots = ["~/Projects/personal"]
deny_roots = ["~/Projects/personal/.secrets"]

[[zones]]
name = "work"
allow_roots = ["~/Projects/work"]
deny_roots = []
```

- **分区**决定 Agent 经 MCP 能读写哪些目录下的任务：任务的项目目录必须落在某个分区的 `allow_roots` 内且不在 `deny_roots` 内。
- `allow_roots` 里的目录必须真实存在，写错会在启动时报错。分区之间不要重叠，一个路径同时命中多个分区时调用会被拒绝。
- 配置项只有字符串和字符串数组两种，数表只有 `[[zones]]`；写成别的类型或语法一律报错，不会被悄悄读错。

数据目录里的内容都是普通文件，可以直接放进 Git 或备份工具：

```text
<data_dir>/
├── .lock           # 写操作用的目录级排他锁
├── counter.txt     # 任务编号
├── main_counter.txt # 独立主线编号
├── mains/          # 进行中的主线 M-NNN.md
├── tasks/          # 活跃任务，每个任务一个 Markdown 文件
└── archive/
    ├── done/       # 已验收通过或已作废
    ├── paused/     # 已暂停
    └── mains/      # 已完结主线
```

## 原生 Mac App（macOS，可选）

除了终端看板与 SwiftBar 脚本之外，macOS 还提供独立的原生 SwiftUI 应用 `AgentBoard.app`（顶部菜单栏 Popover + 四列看板主窗口 + 详情操作面板 + `FSEventStream` 实时刷新，无需 Xcode、免 99 美元公证）：

```sh
bash macos/build.sh --install-cli
open -a AgentBoard
```

主窗口和 Popover 的 `···` 菜单都能切换「顶栏显示『待开始』计数」。默认仅有待开始卡时，系统菜单栏显示灰色「看板 0」，打开 App 仍可见待开始数量。主线和已暂停卡始终不计数。

构建、测试、签名与 SwiftBar 切换详见 [macos/README.md](macos/README.md)。App 内置的 `app-api` 子命令通过 Go 构建标签 `//go:build appapi` 隔离，公共 CLI/MCP 二进制默认不包含它。

## 菜单栏（macOS，轻选 SwiftBar 方案）

装好 SwiftBar（菜单栏插件宿主，开源软件，本机实测 2.1.1）后，菜单栏常驻显示与看板同口径的计数，下拉直达产物：

1. 安装并选定插件目录（本机 SwiftBar 2.1.1 的偏好键是 `com.ameba.SwiftBar`）；
2. 插件目录里放一个最薄的包装脚本（如 `agentboard.1h.sh`，权限 700）：

   ```bash
   #!/bin/bash
   export LANG="en_US.UTF-8"; export LC_ALL="en_US.UTF-8"
   "$HOME/.local/bin/agentboard" bar || printf '看板异常 | color=#ff3b30\n---\n错误：请在终端运行 agentboard ls 排查\n'
   ```

3. 在 `config.toml` 写 `swiftbar_plugin = "<插件名>"`。每次写盘（建卡、提交、验收……）都会自动刷新菜单栏，**SwiftBar 没在运行时绝不把它冷启动**；退出 SwiftBar 后任务照常写盘，只是没人刷新。

顶栏计数与看板一致：有待验收显示 `待验 R · 进行中 D`（橙色），否则显示进行中或待开始数量，空看板显示灰色的 `看板 0`。下拉分三组（待验收/进行中/待开始），行首 `[开]` 表示点击用默认应用打开第一个产物、`[复]` 表示点击复制任务书。待验收任务下方还有 `[收] 验收通过` 与 `[退] 打回` 两行：点击后弹系统确认框（打回同时填原因），确认才生效——不必回到终端。插件名只允许字母、数字、点、下划线、连字符；是否要用完整文件名，以你本机 SwiftBar 的实测为准（本机 2.1.1 用短名）。

## Agent 接入

### 一键接入（推荐）

多平台手工配 MCP 容易漏配，直接运行一次：

```bash
agentboard enable            # 自动探测本机已装客户端并托管写入；先看计划加 --dry-run
agentboard status            # 一屏体检各平台接入状态
agentboard disable           # 需要时精准撤回受管配置
```

- 自动探测 Claude Code / Codex / Antigravity / ZCode（支持 `$CLAUDE_CONFIG_DIR`、`$CODEX_HOME` 覆盖路径）；未安装的平台自动跳过，不替未装软件建目录。
- **非破坏性编辑**：JSON 用局部路径改写，未触及的字段保持原始字节；Codex 的 `config.toml` 只追加/替换 `# BEGIN agentboard managed` 注释锚点块；检测到手工配置的同名 `agentboard` MCP 时保守跳过，绝不覆盖。
- **绝不写入内置 Helper**：`.app/Contents/Helpers/` 内（含软链反查）或含 `app-api` 入口的二进制一律拒绝写进客户端配置。
- **Hook 通知**。会话开始时，`SessionStart` 提供与当前目录有关的任务摘要。在 App 或终端上验收、打回后，下次发话时会收到通知。Hook 的处理预算为 500 毫秒。分区外或禁区内的会话保持静默。Codex 首次启用需在会话里运行 `/hooks` 信任。ZCode 会在 `~/.zcode/cli/config.json` 中启用 `hooks.enabled: true` 并写入 `hooks.events`，保留用户显式设过的 `false`。
- 事件存于数据目录 `events.jsonl`（自动滚动裁剪），会话游标存于 `hook_cursors/`；两者都被 Mac App 的 FSEvent 白名单忽略，不触发多余刷新。

### 聊天口令

Claude Code、Codex 和 ZCode 启用 `UserPromptSubmit` 后，可在消息开头输入以下口令。Antigravity 的 `PreInvocation` 只接收通知，请在看板或终端验收。

| 输入示例 | 结果 |
|---|---|
| `通过：` | 先找当前目录的待验收卡。没有时再找上级项目。只在匹配到唯一一张时归档，不会自动验收子目录的卡。 |
| `通过 T-017` | 只验收当前分区的指定卡。`通过：T-017` 同样按编号处理。 |
| `通过 T-017：继续整理下一章` | 验收指定卡，并把后半句留给 Agent。后续需求不会写进旧卡，也不会自动创建接力卡。 |
| `通过：继续整理下一章` | 按目录匹配并验收。后续需求中如需提到其他卡，请在口令里明确写出要验收的编号。 |
| `打回：缺少示例` 或 `打回 T-017：缺少示例` | 将匹配的待验收卡退回「进行中」，记录原因并通知 Agent 返工。 |

**发送即生效，归档后不能撤销。** 全角、半角冒号均可。普通句子如「通过这个方法」不会触发验收。粘贴日志或讨论口令时，请在消息开头加说明，避免以口令开头。多卡或列表读取不完整时，请核对任务后明确指定编号。若有同号暂停副本，请先核对两份记录。

### 手工配置

Agent 通过本地 MCP 服务（stdio）读写任务。按你的 MCP 客户端支持的配置粒度选一种启动方式，把启动命令填进客户端的 MCP 配置即可（配置文件的位置与字段名以各客户端文档为准）：

```json
{
  "mcpServers": {
    "agentboard": {
      "command": "/absolute/path/to/agentboard",
      "args": ["mcp", "--zone", "personal"]
    }
  }
}
```

| 模式 | 适用 | 行为 |
|---|---|---|
| `mcp --zone <分区>` | 客户端支持按工作区配置 MCP | 整个进程锁定一个分区。`task_list` 和 `task_get` 可省略 `cwd`，写操作必须传 |
| `mcp --auto-zone` | 客户端只有一份全局 MCP 配置 | 每次调用都必须传 `cwd`，由它确定本次读写的分区。客户端声明了工作区根目录时，`cwd` 还必须落在根目录内；客户端不应答或查询失败时，退回只按入参 `cwd` 定区，分区这条硬边界不受影响 |

两种模式都是 **fail-closed**：`cwd` 缺失、落不进任何分区、同时命中多个分区，或者路径经符号链接越出分区，一律拒绝。

### 四个工具

| 工具 | 必填 | 可选 | 作用 |
|---|---|---|---|
| `task_list` | `cwd`（固定分区下可省略） | `status` `owner` | 列出当前分区的活跃任务，返回 `id`、`status`、`progress`、`checklist`、`artifacts`、`sha256` 等 |
| `task_upsert` | `cwd` | `task_id` `expected_sha256` `platform` `title` `next_step` `check_items` `add_artifacts` `checklist` `cross_session` `needs_review` `force_new` `force_new_reason` `note` `main_id` | 登记开工或上报进度；`task_id` 留空表示新建 |
| `task_submit_review` | `cwd` `task_id` `summary` `verification` | `platform` `artifacts` | 提交人工验收，任务转为「待验收」并交还用户；`platform` 省略时沿用登记开工时的平台 |
| `task_get` | `task_id`（auto-zone 下另有 `cwd`） | 无 | 只读查询单个任务的完整详情：活跃、已暂停或已归档均可查，含目标、验收记录与最终结论（验收通过/已作废）；越区或不存在的编号一律 `TASK_NOT_FOUND` |

- `task_list` 的 `main_lines` 只列当前分区推进中的主线，包含编号、标题和默认目录。`task_list` 和 `task_get` 按需返回 `main_id` 与 `main_title`。`task_get` 还能查到接力来源 `from_task_id`。
- `task_upsert` 可在新建时指定 `main_id`，也可为未归属的活跃卡补绑。省略或留空保留原绑定，同值重复提交无副作用。改绑和解绑由人操作。异区、损坏或已完结的目标统一返回 `MAIN_NOT_FOUND`。
- `SessionStart` 优先显示活跃任务。有余量时再提示最多两条相关主线，摘要最多 400 字。验收接力后，通知里会带上新卡编号。
- **建卡门槛**：`task_id` 留空时，必须 `cross_session` 或 `needs_review` 为 `true`，否则返回 `{"action": "skipped", "reason": "一次性会话内小事不建卡"}`。同一分区、同一目录已有活跃卡时，默认返回 `skipped` 并附候选。
- **按交付物复用任务卡**。同一文档或功能的续改沿用原卡。核对候选后，只有独立并行的新交付物才同时传 `force_new: true` 和 `force_new_reason`。理由合并空白后须为 4–200 字，写入新卡验收记录。过短时返回候选，超长返回 `INVALID_FIELD`。首卡无需理由。
- **防并发覆写**：`expected_sha256` 传 `task_list` 返回的 `sha256`，任务被改过就拒绝写入（`STALE_SHA256`）。
- **只在新建时生效的字段**：`title` 只在新建时使用，上报进度不改标题；`check_items` 只用于更新已有任务，新建时传入会被拒绝（`INVALID_ARGUMENTS`）。
- **产物路径**：相对项目目录或绝对路径都可以，文件必须已存在且位于项目目录内。
- **原卡补交**。对已是「待验收」的任务重复调用 `task_submit_review`，会刷新摘要、合并去重产物并追加验证记录。返工时沿用原卡，标题引用同目录待验收卡编号时，即使传入 `force_new: true` 也会跳过建卡。
- **防降级**：对「待验收」的任务调用 `task_upsert` 返回 `ALREADY_PENDING_REVIEW`。
- **只读回查**：`task_get` 无任何副作用；已归档与已暂停任务的 `sha256` 为空，不可用于写回。

业务失败以 `isError: true` 返回，内容是 `{"code": "...", "message": "...", "hint": "..."}`。`code` 是稳定字符串，例如 `TASK_NOT_FOUND`、`ZONE_DENIED`、`CHECK_ITEM_NOT_FOUND`、`ARTIFACT_PATH_REJECTED`，Agent 可据此决定下一步。

## 状态流转

| 当前状态 | 动作 | 谁可以做 | 结果 |
|---|---|---|---|
| （新建） | 建任务 | 人用 `new`；Agent 经 MCP 需满足建卡门槛 | `待开始`（人建）或 `进行中`（Agent 建） |
| `待开始` | 登记开工 | 人用 `start`；Agent 经 MCP | `进行中`。给了平台则记录平台，责任方为用户时转为 Agent，显式指定的「外部」保持不变 |
| `进行中` | 上报进度 | Agent 经 MCP | 保持 `进行中` |
| `进行中` | 提交验收 | 人用 `submit`；Agent 经 MCP | `待验收`，责任方变为用户 |
| `待验收` | 验收通过 | 仅人 | `已完成`，移入 `archive/done/` |
| `待验收` | 打回 | 仅人 | `进行中`，责任方变为 Agent，记录打回原因 |
| `待开始` `进行中` `待验收` | 暂停 | 仅人 | `已暂停`，移入 `archive/paused/` |
| `已暂停` | 恢复 | 仅人 | `进行中` |
| 任意活跃状态 | 作废 | 仅人 | 移入 `archive/done/`，编号不回收 |

Agent 经 MCP 开工必须带 `platform`；人不带平台开工表示自己或外部在做。

## 设计边界

- **MCP 不提供结项、打回、暂停、作废**，验收和打回可由人在 App、终端或支持口令的客户端发起。Hook 信任宿主传入的消息，不能验证输入者身份。这是一道工作流闸门，不是操作系统级沙箱：拥有完整 Shell 权限的 Agent 理论上仍能改数据文件，改动会改变文件指纹，之后带旧 `expected_sha256` 的调用会被拒绝。
- **`accept` 不带 `--dialog` 时拒绝非交互终端**并要求输入任务编号；菜单栏入口带 `--dialog`，改弹 macOS 系统确认框，同样要人点确认。两者都防止脚本批量误批和手滑。
- **并发安全**：编号在目录锁内按「编号文件与现有任务的最大值加一」分配；写入走临时文件加原子重命名；归档先写目标并校验，再删源文件。中断后若活跃任务与暂停归档出现同号副本，单卡验收、作废、批量验收和验收接力都会停止。验收接力还会创建新卡。若提示 `ARCHIVE_CONFLICT`，请先核对源卡、归档和带相同 `from_task_id` 的下一步卡，避免重复建卡。
- 本工具独立运行，不读写也不同步任何其他看板或工作台文件。

## 测试

```sh
gofmt -l .
go vet ./...
go vet -tags appapi ./...
go test ./... -count=1 -race
go test -tags appapi ./... -count=1 -race
bash macos/Tests/run_tests.sh
```

测试全部使用合成数据和临时目录，不碰真实剪贴板、不弹应用、不联网，也不读写真实的数据目录。

自动化测试覆盖独立建卡理由、菜单栏分组、批量验收预检与中断恢复、主线生命周期、同源接力防重、写入失败和删源失败、真实协议脱敏夹具、旧快照解码、文件监听与角标规则，也覆盖状态机全矩阵、10 协程并发建卡零撞号、指纹校验、分区与符号链接拦截、MCP 协议与两种启动模式、命令行生命周期、看板按键与版面、产物路径解析与写后刷新回调、菜单栏文本生成、`app-api` 20 个操作与隔离边界，以及 v1.3 的一键接入（非破坏性 JSON/TOML 编辑、Helper 路径拦截、并发修改检测、干净卸载）与 Hook 感知（分区 fail-closed 静默、跨区不投递、路径前缀陷阱、游标防重投递、口令验收与打回、分区变更复核、并发事件与损坏游标保护）。全部测试用临时目录与显式注入的主目录，不读写真实客户端配置。命令行由管道驱动并指定终端判定结果，看板在进程内直接接收按键消息，都不依赖真实终端。

下面几项是开发 M1 时在 macOS（Apple Silicon）上做的一次性人工验收，**脚本不在仓库里，记录不能从仓库复跑**：
- 用临时脚本在伪终端里运行真实二进制，41 项检查通过：`accept` 的终端判定与编号确认、宽窄两种看板的渲染与按键、帮助、中文加空格路径的打回原因输入、验收与打回落盘。
- 看板常驻内存（RSS）：空转约 8.1 MB，连续按键与切换分区的峰值 15.0 MB（120 列与 80 列）。仓库里的回归测试用的是堆占用口径，上限 12 MB。
- 中文加空格路径的产物能被系统默认应用打开，也能在访达里定位。

已真机验证：Codex、Antigravity、ZCode 三个真实 Agent 客户端完整闭环（建卡 → 任务书 → MCP 开工/勾清单/提交 → 打回 → 二次提交 → 验收归档）与反向校验。尚未验证：Linux、OpenCode。

## 已知限制

- 终端宽度不足 46 列时，帮助页里较长的说明会被截断。
- Linux 下的打开与剪贴板调用未经实测。
- 终端看板（TUI）里只能浏览、验收与打回；新建、编辑、开工、提交待验收用命令行或原生 Mac App。
- 打开产物时的软链与分区校验和打开动作之间存在固有窗口（校验后文件被换成本地单机威胁模型可接受）。
- 轻量菜单栏插件依赖 SwiftBar。独立 Mac App 通过文件事件自动刷新。
- 菜单栏的 `--dialog` 与终端里输入任务编号是同一道人工确认闸门，不是沙箱。
- Codex 首次启用新 Hook 需在会话里运行 `/hooks` 信任；ZCode 需确保 `~/.zcode/cli/config.json` 中 `hooks.enabled` 为 `true`（首次 `enable` 自动写入，不覆盖显式设过的 `false`）。
- Hook 感知依赖各客户端对 `SessionStart` / `UserPromptSubmit` / `PreInvocation` 的 Hook 协议；客户端升级改协议时以实测为准。

## 目录

```text
agentboard/
├── cmd/agentboard/        # 命令行入口（含 //go:build appapi 的 App Helper 入口）
├── internal/
│   ├── model/             # 任务、状态机、分区规则、任务文件读写
│   ├── store/             # 文件系统存储：目录锁、编号分配、原子写、归档
│   ├── board/             # 把读写编排成各入口共用的操作；同锁 Entry 与分区预检
│   ├── config/            # 配置文件加载与 TOML 子集解析
│   ├── mcp/               # stdio JSON-RPC 2.0 与四个工具
│   ├── tui/               # 四列终端看板
│   ├── bar/               # SwiftBar 菜单栏插件文本
│   ├── appapi/            # 原生 Mac App 用的短命 JSON 协议层（20 个操作）
│   ├── setup/             # enable/disable/status：4 平台探测与非破坏性配置托管
│   ├── events/            # events.jsonl 事件信箱与会话游标
│   ├── hook/              # Hook 感知入口：分区 fail-closed、摘要、通知投递与口令验收、打回
│   ├── native/            # 打开文件、定位、剪贴板、刷新 SwiftBar
│   └── version/           # 版本号，命令行与 MCP 共用
├── macos/                 # 可选独立原生 Mac App（AppKit + SwiftUI，纯 CLT 构建）
├── config.example.toml
├── CHANGELOG.md           # 版本更新日志
├── LICENSE                # MIT License
└── docs/                  # 项目介绍
```

## 许可证

[MIT License](LICENSE)
