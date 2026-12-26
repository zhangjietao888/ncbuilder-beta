# nc 1.0.2 beta4

本版修复 beta3 实验性批量导入的严重断线处理缺陷，新增每条 `load` 命令行内选择是否执行预清空，并修正同一进程内批次统计残留。beta3 的批量对话框、`-dev` 异常日志、普通导入不自动导出等行为继续保留。

---

## 一、重点修复：断线不再把当前建筑判失败并跳过整批

### beta3 的问题

beta3 的 `fatalImportError` 把“连接已断开 / 登录 / 鉴权 / token”等归为永久错误，`cmdLoad1` 遇到断线立即返回；批量调度器又把返回错误一律当作“本栋异常”，于是取下一栋。下一栋在无会话时立即返回同一个错误，形成高速连续误跳过。

实机日志中一次连接静默后：

```text
[批量] (8/2636) 开始：Build Battle Lobby.schematic @ 56496,-60,23984
... 43.5% ...
导入期间连接静默 37s -- 判定已被踢下线
[批量] 异常：Build Battle Lobby... —— 第 8 片下发中断：连接已断开；继续下一条
[批量] (9/2636) 开始：c+主城.bdx @ 37152,-60,67888
[批量] 异常：c+主城.bdx ... —— 连接已断开（当前没有可用会话）...继续下一条
```

从原清单 `#7` 到 `#391`，共 **385 栋**被计为异常；其中首栋真实断线，后续384栋为无会话误跳过。`#392 Sayama City.schem` 在用户 `stop` 时取消，未完成也未计入异常。此前 `#1–#6` 已完成，保留成功。

### beta4 的行为

- `fatalImportError` 不再将断线、网络异常、鉴权刷新、token 过期等归类为永久失败。
- 永久错误仅限缺少账号或凭据、文件缺失、格式不支持、解析失败、NBT 损坏、非法尺寸等。
- 批量队列调用 `cmdLoad1Policy(..., true)`：连接异常时保留**同一栋建筑、同一队列位置和断点**，自动重连后继续；不再进入下一栋。
- 重试退避沿用原有机制，最高5分钟；用户 `stop` 或批次取消信号仍立即终止。
- 普通导入错误（格式解析等永久问题）与意外 panic 才记录为本栋异常并继续下一栋。
- 重连后每片仍遵守该任务的预清空选择。

终端新增明确回执：

```text
[批量] 当前建筑不跳过：连接异常，自动重连后续导（第 1 次重试）：...
```

开发者日志：

| 类别 | 内容 |
|---|---|
| `IMPORT_RETRY` | `load1` 每次连接重试 |
| `BATCH_RETRY` | 批量保留当前建筑的重试，`keep_current=true` |
| `BATCH ERROR_SKIP` | 仅永久异常返回队列后跳过 |

### 实机验证

1. **强制断线测试**：在热修复客户端单栋批量导入时执行 `simdead`：

```text
[批量] 当前建筑不跳过：连接异常，自动重连后续导（第 1 次重试）：第 1 片下发中断：连接已断开
...
已重新进服
导入完成：153069 块，16.6 秒，9206 块/秒
[批量] 成功：65_生存城堡主城.bdx @ 56784,-60,15872 [不预清空]
[批量] 队列完成：共 1 个，成功 1，异常 0
```

2. **真实服务器静默测试**：恢复队列第7项原清理点 `Factions spawn.schem` 导入中实际静默31秒被判定踢下线；新客户端打印 `当前建筑不跳过`，自动重新登录，同一 `(7/2629)` 任务在44.2%继续。随后用户主动 `stop`，终端回执已停止、剩余任务不再执行。
3. **恢复队列起步**：从原清单 `#7 Build Battle Lobby.schematic @ 56496,-60,23984` 重新开始；旧失败首项完成 `1373032 块，96.5 秒，14230 块/秒`，后续 `c+主城.bdx`、`CastiaMC Lobby Platform.schematic` 等继续成功，未再出现断线连锁跳过。恢复批次未跑完全部2629栋；本次发布不把整批完成作为已验证结论。

---

## 二、新增：每条导入命令行内选择是否预清空

此前每片导入会先对整个区域填 `stone`，再用 `air replace stone` 清理。beta4 保留默认行为，同时允许在输入 `load` 的同一行选择，不在开始后追问。

### 命令语法

```text
load <文件> <x> <y> <z> [速度] [--prefill=on|off]
load --no-prefill <文件> <x> <y> <z> [速度]
```

同一套选项也适用于 `load1` 和 `batch` 对话框的每条加入行；`reload1` 续导旧断点时沿用断点保存的选择。

| 写法 | 效果 |
|---|---|
| 不写选项 | 默认开启，兼容旧命令 |
| `--no-prefill` | 关闭本栋的 stone→air 预清空 |
| `--prefill=off` / `--prefill=0` / `--prefill=false` / `--prefill=no` | 同上，大小写不敏感 |
| `--prefill` / `--prefill=on` / `--prefill=1` / `--prefill=true` / `--prefill=yes` | 显式开启 |
| `--prefill=其他值` | 直接报参数错误，不开始导入 |
| 启动参数 `nc -no-prefill` | 全局默认关闭；行内显式 `--prefill=on` 可覆盖 |

选项可位于命令前部或末尾；带引号路径仍按原方式解析。

### 每栋独立、可检查、可续导

- 每个批量任务保存各自的规范化参数，A 栋关闭不影响 B 栋。
- 批量加入回执和 `list` 标签显示 `[不预清空]` 或显式 `[预清空]`。
- 断点新增 `prefill_off` 字段；旧断点没有该字段时按 `false` 处理，仍默认预清空。
- 中途重连、进程重试、`reload1` 沿用该栋保存的选择，不会重连后改变行为。
- 实际跳过位置在 `load1` 每片调用预清空之前；不是导入完成后才提示。
- 开发者日志记录每片的预清空开关状态。

---

## 三、修正批次统计残留

beta3 的统计在同进程 `stop` 后残留，导致下一批第一次确认可能显示累计计划 `2`，批次结束显示 `2636/2636` 而非 `2635/2635`。

- 正常完成输出本轮汇总后清零 `total/done/success/fail`；
- `stop` 取消时清空当前与剩余队列，并清零本轮统计；
- 同一 nc 下一次打开 `batch` 从 `#1`、待执行0、累计计划0重新计数；
- 实机重新载入2629条后最后显示 `已加入 #2629 ... 当前待执行2629，累计计划2629`。

---

## 四、测试

| 项目 | 结果 |
|---|---|
| `go test -count=1 ./...` | 全部通过 |
| `go test -race` 批量解析/队列/开发日志/预清空选项 | 通过 |
| 行内预清空解析 | 默认、off/on 及别名、位于前部/尾部、拒绝非法值 |
| 批量保留选项 | 规范参数末尾保留选项，标签显示 `[不预清空]` |
| 错误分类 | 断线/鉴权刷新可重试，解析/格式/缺凭据为永久 |
| 新客户端断线实机 | `simdead` 后同一建筑自动重连并成功完成，异常0 |
| 新客户端真实静默 | 同一批量项重连续导，无后续连锁跳过 |
| 批次计数清零 | 实机新队列最后到 `#2629/2629` |
| 行内选项实机 | `load ... --prefill=off` 批量标签 `[不预清空]`，导入完成并计成功 |

---

## 五、构建与产物

```text
版本：1.0.2 beta4
构建时间：2026-12-26T17:44:43+08:00
```

| 文件 | 说明 |
|---|---|
| `nc-windows-amd64.exe` | Windows x64 |
| `nc-linux-amd64` | Linux x64 |
| `nc-linux-arm64` | Linux arm64 |
| `nc-linux-amd64.tar.gz` | Linux x64 压缩包 |
| `nc-linux-arm64.tar.gz` | Linux arm64 压缩包 |
| `nc-source-1.0.2-beta4.tar.gz` | 对应本次提交的源码 |
| `nc-source-1.0.2-beta4.zip` | 对应本次提交的源码 |
| `SHA256.txt` | 本次二进制和源码包校验 |
| `release-report-1.0.2-beta4.md` | 本报告 |

Windows SHA-256：

```text
6515DE58DBD1F5BCB55DA3DC8CD39BE276C2E69AC5DD5FC0CA93EA863592C70A
```

## 六、升级说明

- beta3 客户端应立即升级；beta3 的断线批量行为会误跳过队列。
- 普通单栋 `load` 默认流程不变；需要跳过预清空的命令显式加 `--prefill=off` 或 `--no-prefill`。
- 已用 beta3 被误跳过并标记失败的建筑不能靠 beta4 自动撤销；需从原始队列恢复清单重新入队。beta4 不声称自动回滚旧进程已记录的结果。
- 用户 `stop` 仍是整批主动取消：中止当前栋并丢弃剩余内存队列；它不等同于断线重试，也不会回滚已放置方块。
- 队列只在当前 nc 进程内存中；退出进程会丢失尚未执行的队列。断线自动重连保留同一进程内的当前任务。
- 所有格式普通导入、批量完成后仍不自动导出。


---

# nc 1.0.2 beta3

本次新增实验性内置批量导入对话框，并对批量异常实行“记录后跳过、继续下一栋”；同时新增 `-dev`、`-log-dir`、`-log-file` 启动选项，把导入和导出的异常持续记录到独立日志文件。

---

## 修复/完善

### 批量导入自动跳过异常

| 情形 | beta3 行为 |
|---|---|
| 某栋返回普通导入错误 | 记录 `[批量] 异常：建筑 —— 错误；继续下一条`，计入异常数，队列不停 |
| 某栋运行中意外 panic | `runBatchOne` 捕获恢复为错误，写入日志并继续下一栋，不让整个 nc 退出 |
| 某栋解析失败/重连重试耗尽 | `cmdLoad1` 返回错误后由队列记为异常并跳过该栋 |
| 用户主动 `stop` | 属于主动取消，不算普通异常继续：中止当前任务并清除剩余队列 |
| 成功 | 队列计数成功，继续下一项 |

队列完成输出：

```text
[批量] 队列完成：共 N 个，成功 X，异常 Y
```

---

## 新增

### 1. 内置批量导入对话框 `batch`

公开帮助新增：

```text
batch     实验：打开批量导入对话框，逐行排队，同一连接按顺序导入
```

在 `nc>` 输入 `batch` 打开带边框的独立对话框。每行加入一栋，语法与 `load` 完全相同：

```text
<文件> [set] <x> <y> <z> [速度]
load <文件> <x> <y> <z> [速度]
```

- 路径含空格使用双引号。
- 加入时检查文件存在、不是目录、坐标合法。
- 对话框内 `list` 查看待执行列表和统计。
- `clear` 清空尚未执行任务。
- `start` 收起对话框并开始后台顺序导入。
- `cancel` 关闭对话框，保留已排队任务。
- 队列只保存在当前 nc 进程内，属于实验功能。

执行方式：

- 全程复用同一个 nc 进程、同一条连接，不逐栋重新登录。
- 只调用现有 `cmdLoad1`，不会另开后台 nc。
- 当前建筑完全返回（包含 NBT 补写）后才开始下一栋。
- `status` 增加批量状态：运行状态、已完成/计划、成功数、异常数、待执行数。
- 普通单栋 `load/export` 的公开行为不变，仍不自动导出。

### 2. 干净独立的对话框渲染

- 进入 `batch` 对话框时清除当前进度行并暂停进度刷新。
- 批量导入成功后不显示自动导出检查。
- 后台 `uiEndLine` 完成行在对话框期间暂存，退出对话框后统一补出。
- 后台自动重画 `nc>` 在对话框期间暂不插入，避免破坏输入区。
- 对话框有固定的标题、用法、边框和单独 `批量导入>` 提示符，不与进度条共用一行。

### 3. 开发者异常日志启动选项

| 启动参数 | 作用 |
|---|---|
| `-dev` | 开启开发者异常日志，使用默认路径 |
| `-log-dir DIR` | 指定日志目录，设置后启用日志；文件名 `nc-dev-日期-时间-PID.log` |
| `-log-file FILE` | 指定完整日志文件路径，设置后启用日志 |

默认位置：

```text
%APPDATA%\nc\logs\nc-dev-YYYYMMDD-HHMMSS-PID.log
```

启动时会在终端打印一行：

```text
[dev] 开发者异常日志：<路径>
```

未带这三个参数时不创建日志，普通用户界面保持干净。

日志格式：

```text
2026-12-26T16:25:59.123+08:00 [IMPORT] ERROR task="..." err=...
```

每行带本地时间、类别和级别；写入后立即 `Sync` 到磁盘。日志只记录任务、错误和构建信息，不记录密码、服务器密码或 token。

---

## 日志覆盖范围

| 类别 | 记录内容 |
|---|---|
| `START` | nc 版本、构建时间、PID |
| `IMPORT OK` | 单栋导入成功及任务名 |
| `IMPORT ERROR` | 导入最终失败，包括断线重试耗尽、解析失败等 |
| `IMPORT CANCELLED` | 用户停止单栋导入 |
| `IMPORT_RETRY` | load1 单次连接中断及第几次重试 |
| `EXPORT OK` | 手动导出成功 |
| `EXPORT ERROR` | 导出执行失败 |
| `EXPORT CANCELLED` | 用户停止导出 |
| `EXPORT INVALID_ARGS` | 导出参数校验失败 |
| `BATCH START/OK` | 批量第几项开始、成功 |
| `BATCH ERROR_SKIP` | 批量某栋异常将被跳过并继续 |
| `BATCH PANIC` | 批量项意外 panic 与堆栈 |
| `BATCH CANCELLED` | 批量停止及放弃的待执行数 |
| `STOP` | 正常退出时关闭日志 |

---

## 验证

| 项目 | 结果 |
|---|---|
| `go test ./cmd/a` | 通过 |
| `go test ./internal/dial` | 通过 |
| 批量解析/队列测试 | 通过 |
| `-race`：批量解析、队列、开发日志 | 通过 |
| 对话框实测 | 真实加入 `小别墅(1).schematic` 与 `转手指的六花.bdx` 两栋，同一 nc 连续导入成功 2，异常 0 |
| 对话框显示 | 标题、边框、用法、队列确认独立显示，无进度条覆盖输入区 |
| 自动跳过逻辑 | 普通错误与 panic 均转为异常计数并继续；主动 stop 停止整批 |
| 自动导出 | 批量完成后没有执行 export |

---

## 构建与产物

```text
版本：1.0.2 beta3
构建时间：2026-12-26T16:25:59+08:00
```

| 文件 | 说明 |
|---|---|
| `nc-windows-amd64.exe` | Windows x64 |
| `nc-linux-amd64` | Linux x64 |
| `nc-linux-arm64` | Linux arm64 |
| `nc-linux-amd64.tar.gz` | Linux x64 压缩包 |
| `nc-linux-arm64.tar.gz` | Linux arm64 压缩包 |
| `nc-source-1.0.2-beta3.tar.gz` | 当前提交源码 tar.gz |
| `nc-source-1.0.2-beta3.zip` | 当前提交源码 zip |
| `SHA256.txt` | 二进制与源码包校验值 |
| `release-report-1.0.2-beta3.md` | 本报告 |

## 升级注意

| 项目 | 说明 |
|---|---|
| 普通用户 | 继续使用 `load` / `export`；无需打开 `batch` 或 `-dev` |
| 批量 | `nc` 登录后在 `nc>` 输入 `batch`，逐行加入，`start` 开始 |
| 日志排障 | 启动加 `-dev`；自定义目录/文件用 `-log-dir` / `-log-file` |
| 队列持久化 | 实验对话框队列仅在内存中，进程退出后不保留；掉线自动重连在同一进程内仍保留队列 |
| 批量停止 | `stop` 停止当前批次并丢弃剩余队列，不当作普通异常继续 |
| 自动导出 | 所有格式导入完成及批量完成后均不自动导出 |


---

# nc 1.0.2 beta2

本次主要改动是**导入算法**：统一导入入口，重写分片、预取、依赖分组、并发下发、双层限速、分片清理和完成判定，并删除导入后的自动导出校验。版本仍为测试版，以下描述与当前构建源码一致。

---

## 一、导入入口统一

| 项目 | 调整 |
|---|---|
| `load` | 不再是旧 16×20 实验路径，直接委托 `cmdLoad1` |
| `load1` | 与 `load` 共用同一实现、同一断点键和同一套进度统计 |
| CLI `-load` | 同样调用 `runLoad1`，不再进入旧 `runLoad` |
| 旧实验算法 | 删除 `load_fast16.go` 的 16×8×16 实验实现，不再保留两套正常导入行为 |
| 续导 | `reload1` 对旧断点也强制使用 `load1`；旧片数与新切法不一致时作废旧片号，从安全位置重导 |
| 帮助 | 只保留一份 `load` 说明，不再暴露算法代号或两套命令差异 |

---

## 二、建筑切分：中线切 64×64、Y 整列

1. 读取建筑尺寸后，只在 X/Z 平面切分。
2. 使用**中线切分**把 X/Z 两边持续对半切，直到每片 X、Z 都不超过 `64`。
3. Y 方向不切段，每片保留建筑整列高度，减少片数和反复加载。
4. 每片记录绝对世界包围盒，后续常加载区、预清空和方块放置都使用同一包围盒。
5. 片数由 `MidSplitRects(w, l, 64)` 统一生成，`load` 与 `reload1` 使用同一结果。

例如横向 200×200 的建筑切成不超过 64×64 的中线片，而不是再拆成大量 16×8×16 小任务；纵向始终整列处理。

---

## 三、按片预取，避免整座建筑一次性进内存

| 步骤 | 行为 |
|---|---|
| 预取窗口 | 内存最多保留约 10 片 |
| 补窗阈值 | 当前片之后只剩不超过 2 片时，再向后解析最多 10 片 |
| 当前片 | 从预取表取出后立即删除；缺失时才现场解析该片 |
| 失败处理 | 某片解析或预取失败，错误归属具体片号并终止本栋，断点保留已完成片 |

这样大建筑不会开工前一次解析整个体积，也不会每片都重新读盘。

---

## 四、片内分组：同类方块压成连续命令

1. 对当前片按方块类型分组，而不是逐方块发一条命令。
2. 同一类型的连续状态/位置压成尽量长的 `fill` 命令。
3. 每条命令记录覆盖的方块数量 `Blocks`，用于限速、进度和完成统计。
4. 分组按依赖关系拆成两阶段：
   - **普通方块组**先执行；
   - **依附型方块组**后执行，包括比较器、中继器、拉杆、告示牌、按钮等需要支撑面的方块。
5. 不能只对分组排序：worker 并发拿任务时后面的组可能被其他 worker 先取走。现在先让全部普通组完成并等待 worker 退出，再启动依附组，确保支撑面已经落地。

---

## 五、片内并发：按方块类型调度 worker

| 参数 | 默认 / 行为 |
|---|---|
| worker 数 | 默认 `8`，可用 `NC_LOAD1_WORKERS` 调整 |
| 任务单位 | 一个方块类型的命令组 |
| 实际并发 | 不超过组数；空组不启动 worker |
| 发送保护 | 命令真正写入连接前加互斥锁，保证并发 worker 不交叉写坏同一条命令/批次 |
| 进度统计 | 每成功下发一条命令后原子累加覆盖块数与进度条 |
| 取消检查 | 每条命令发送前检查取消标志，`stop` 后最多再发一条即停 |
| 错误传播 | worker 首个发送错误进入错误通道，停止该阶段并带上已发块数 |
| 可选节拍 | `NC_LOAD1_PACE_MS` 可给每条命令增加固定间隔 |

并发发生在“不同方块类型的组”之间；同一条压缩命令仍是一次完整有序下发，不拆散。

---

## 六、双层限速与动态降速

| 层级 | 控制对象 | 默认 |
|---|---|---|
| 方块配额 | 每次命令覆盖的方块数，限制总体铺设速度 | `18000 块/秒` |
| 命令配额 | 每秒发送的命令条数，防 flooding | 由命令速率配置决定 |
| 覆盖顺序 | 命令行参数 > 环境变量 > 默认值 > 断点保存值 | — |
| 断点记录 | 速度上限写入断点，下次 `reload1` 沿用 |

每个命令执行前先领命令配额，再领方块配额，两者都满足才发送。

每片开始前根据当前连接延迟重新计算速度上限，并同步刷新命令速率；被服务端因速度中断时，将下次续导上限降为当前值的 `0.7` 倍并设下限，写回断点，避免再次撞同一阈值。

---

## 七、每片生命周期

每个分片严格按以下顺序执行：

1. **旧区清理**：发送 `tickingarea remove ncbuild`，只按名字清本工具的区域，不碰其他玩家的常加载区。
2. **建立本片常加载区**：`tickingarea add` 覆盖当前片实际 X/Z 范围，高度 `0..200`，名称固定 `ncbuild`。
3. **传送到片中心**：目标高度默认在建筑顶部上方 8 格，限制在安全高度内；若会落在建筑内部则改到建筑下方安全位置。传送失败不立即终止，沿用当前站位继续尝试。
4. **等待到达**：轮询本地位置，最多约 2 秒进入片中心 ±2 格。
5. **等待区块稳定**：默认 `1000ms`，可用 `NC_LOAD1_TP_SETTLE_MS` 调整。
6. **片内预清空**：对整片包围盒执行两遍 `fill`，见下节。
7. **第一阶段**：并发下发全部普通方块组。
8. **第二阶段**：普通组全部完成后，再并发下发依附型方块组。
9. **结束本片**：可选片间缓冲；发送 `tickingarea remove ncbuild`；前移片进度并保存断点。

---

## 八、新增片级预清空

`prefillLoad1Tile` 在真实放置前处理整片包围盒：

| 项目 | 规则 |
|---|---|
| 高度裁剪 | 世界允许范围 `-64..319`，超出部分不发送 |
| 分批大小 | X 每批最多 16、Z 每批最多 16、Y 每批最多 20，即 `16×20×16` |
| 第一遍 | `fill x1 y1 z1 x2 y2 z2 stone`，把该片包围盒临时填成石头 |
| 第二遍 | `fill x1 y1 z1 x2 y2 z2 air replace stone`，只清除第一遍填入的石头 |
| 限速 | 每个 fill 批次发送前同样领命令配额 |
| 等待 | 第二遍发完后再等 `120ms`，让服务端处理完最终清空，再开始真实方块命令 |

目的：先统一清掉预置片区已有方块，避免旧建筑残留混入新建筑；只替换 `stone`，不会把周围天然石头当成本次临时填充误删。

---

## 九、进度、完成与断点

| 项目 | 调整 |
|---|---|
| 进度总量 | 使用解析得到的非空气方块数 |
| 实际完成量 | 使用成功下发命令所覆盖的块数；两者天然可能不同，收尾时把进度条补到 100% |
| 面向用户汇总 | 方块阶段结束输出“导入完成：N 块，T 秒，R 块/秒” |
| 对外清理 | 汇总后清掉动态进度行，再自动重画 `nc>`；不再打印旧“导入结束” |
| 断点清理时机 | 必须等方块阶段、NBT 补写阶段全部成功后才清除片进度和断点 |
| 失败保留 | 中途掉线、停止或 NBT 失败时保留断点，避免下次从头重导已成功片 |
| `stop` | 片之间及每条命令前检查，已成功片数向前提交 |

注意：**方块阶段汇总行会先出现，随后仍可能执行 NBT 补写。** 此时任务仍处于“导入进行中”，要等 NBT 趟完成才释放并允许下一条 `load`。

---

## 十、删除自动导出检查

本次把导入后的自检链路整体删除：

- 删除 `verifyrepair.go` 中 `verifyEnabled / verifyRounds / verifyAndRepair / compareForRepair` 实现；
- `load1` 仅保留一个空的 `pendingTiles` 兼容变量供旧断点分片逻辑读取，正常导入始终为 `nil`；
- 方块全部完成后只保留 NBT 补写趟，不再导出区域、不解析导出结果、不比较缺失块、不自动补导；
- 旧导出 NEMC 状态表不会再导致“导入成功却被自检判失败”或循环补导；
- 手动 `export` 命令仍保留，自动行为彻底删除。

---

## 十一、批量验证用例中的算法表现

| 场景 | 表现 |
|---|---|
| 单会话连续导入 | 批处理只启动一次 nc，后续全部在同一会话连续发 `load`，不每栋重开进程或重登 |
| 大建筑首片静止期 | 体量大时解析/预清空可能几十秒没有任何终端进度，这是构建命令组与片预处理阶段，进程 CPU 仍在工作 |
| 完成行与下一条 | 批处理主机必须继续轮询 `status`，看到“导入进行中”消失后才发下一条，否则会在 NBT 收尾期误撞“已有任务在进行” |
| 连接中断 | 当前片记为异常并保存断点；同进程自动重连恢复后继续下一条，异常只入清单，不阻塞整批 |
| 无自动导出 | 所有格式导入后导出目录保持 0 个文件 |

---

## 构建与产物

```
版本：1.0.2 beta2
构建时间：2026-12-25T17:23:47+08:00
```

| 文件 | 说明 |
|---|---|
| `nc-windows-amd64.exe` | Windows x64 |
| `nc-linux-amd64` | Linux x64 |
| `nc-linux-arm64` | Linux arm64 |
| `nc-linux-amd64.tar.gz` | Linux x64 压缩包 |
| `nc-linux-arm64.tar.gz` | Linux arm64 压缩包 |
| `SHA256.txt` | 三平台二进制校验值 |
| `release-report-1.0.2-beta2.md` | 本更新报告 |

**SHA-256**

```
nc.exe
509F9570C4A1278219D91B2E640E65F6E3E94371C91503A90F29486D96649566

nc-linux-amd64
E6ECED70F748F3F4176E9D2238DDB71B6275A1053510772D62D4565DA6B4CD0F

nc-linux-arm64
866E0BC31E5DD9E5110AE0CFD454EFBF3FFAABC7874BFA270EA47F5D5AE1E4E4
```

---

## 升级注意

| 项目 | 说明 |
|---|---|
| 导入命令 | 直接用 `load <文件> <x> <y> <z> [速度]`；与 `load1` 完全等价 |
| 续导 | 用 `reload1`；统一走新算法，旧断点片数不匹配会回到安全位置重导 |
| 高级调参 | `NC_LOAD1_WORKERS`、`NC_LOAD1_PACE_MS`、`NC_LOAD1_TP_SETTLE_MS`、`NC_LOAD1_TILE_GAP_MS`、`NC_LOAD1_MAX_CPS` 仅供排障 |
| 导出 | 导入后不自动导出；需要备份时手动执行 `export` |
| 等待完成 | 看到“导入完成”不等于 NBT 已完成；交互终端会自行重画提示符，自动批处理应检查 `status` 的任务释放 |


---

# nc 1.0.1 beta6 更新报告

版本号：`nc 1.0.1 beta6`
发布日期：2026-12-14
基线版本：`nc 1.0.1 beta5`
适用环境：网易《我的世界》中国版租赁服，服务端版本 1.21.130

---

## 摘要

这一版做两件事：把 NEMC 运行时方块表从 1.19 补到 1.21.130，以及修掉导入过程中的四个交互问题。

方块表是这一版的主体。它决定了 `.bdx` 能认出哪些方块——旧表停在 1.19，1.20/1.21 新增的方块（`copper_bulb`、`crafter`、`trial_spawner` 等）一律解析失败，方块被跳过。补全后覆盖率从 54.6% 提到 99.3%。

同时修掉了 BDX 导入时状态名不转换的问题：`dirt_type`、`stone_type`、`color` 这类在 1.20 被扁平化的状态，会被原样塞进 `setblock`，服务端判成非法方块直接丢弃。这个问题的表现是「彩色陶瓦全变白」「花岗岩变普通石头」，肉眼很难发现。

四个交互问题：解析进度条停在 99%、进服期间输入被缓冲却不提示、导入时提示符被进度条覆盖、清理掉落物的失败被计入失败数。

---

## 1. 方块表补到 1.21.130

### 1.1 现状

`mapping.gob.brotli` 里存的是 `NEMC 运行时 ID → 方块名 + 状态` 的双向映射，原本来自 PhoenixBuilder 的 `blockmapping_nemc_2_5_15_mc_1_19`：

```
RIDToMCBlock      8289 条
NEMCRidToMCRid    8230 条
```

1.21.130 实际有 **16913 个方块状态**，缺一半以上。

### 1.2 做法

新数据来自 pmmp 的 `canonical_block_states.nbt`（16913 条，按 runtimeId 顺序）。但**不能直接替换**——查表发现两边的顺序完全不同：

```
旧表 [0] = blue_candle candles:0 lit:0
新表 [0] = cyan_terracotta
新表 [2] = blue_candle candles:0 lit:0
```

新表开头多 2 条，之后每插入一个新方块就整体后移，差值范围 `+2 ~ +12166`。

所以用**旧表的降射关系反推**：

```
旧表 NEMCRidToMCRid[i] = j，RIDToMCBlock[j] 是方块 X
新表里 X 的 key 匹配到下标 k
→ NEMCRidToMCRid_new[i] = k
```

这样得到的是**实测映射**，不是「假设恒等」。

### 1.3 状态名不是全局改名

初版按「`facing_direction` → `minecraft:cardinal_direction`」统一转换，结果告示牌解析失败：

```
新表 darkoak_wall_sign: facing_direction:0
旧表 darkoak_wall_sign: facing_direction:0
```

两边一模一样，转换后反而对不上——说明**告示牌的 `facing_direction` 没改名**，只有门、栅栏门、熔炉这类改了。

改成**多候选匹配**：每个方块同时试几种写法（原样、全转换、只转 `direction`、只转 `facing_direction`、只转 `top_slot_bit`），任意一种命中即算成功。这一条把匹配数从 6820 提到 7666。

### 1.4 NEMC 和 MC 是两套命名体系

剩下的缺口不是状态问题，是方块名本身不同：

```
wood                  → oak_wood / stripped_oak_wood
stained_hardened_clay → white_terracotta / lime_terracotta …
stone_block_slab      → smooth_stone_slab / oak_slab / …
lava_cauldron         → cauldron（液态靠状态区分）
coral_fan_hang        → tube_coral_wall_fan（靠方块名后缀 + type_bit 区分五种珊瑚）
colored_torch_rg      → colored_torch_red（不是 red_torch）
```

补了一套拆名规则（`nemc_states.go`），覆盖颜色、木材、原木、树叶、石头、砂岩、珊瑚、花草、台阶、化学台、炼药锅、TNT、彩色火把等 20 类。

### 1.5 结果

```
低点   4524 / 8289    54.6%
终点   8175 / 8230    99.3%
```

文件从 387 KB 降到 89 KB（压缩率更高）。

剩余 57 条（0.7%）是 `stone_block_slab4 + stone_slab_type_4=stone`、`chain`（pmmp 数据里没有这个方块）、`sculk_sensor` 这类边缘情况。

### 1.6 两个查表 bug

换表后暴露的：

**一、查不到的方块返回 NEMC id 0**

```
dirt -> nemc 0 -> blue_candle
```

`MCRidToNEMCRid` 里「未映射」的位置填的是 0，而新表的 NEMC id 0 是 `blue_candle`——合法方块。两者混在一起，所有映射失败的方块都会拿到蓝蜡烛的 ID。

修法：加 `invalidNEMC = 0xFFFFFFFF` 哨兵，`load()` 时反向扫一遍把没被引用的位置改成哨兵。

**二、`legacyName` 把新名倒回旧名**

```
oak_planks -> NEMCRuntimeID 查不到
```

`NEMCRuntimeID` 先调 `legacyName(n)` 把新名转回旧名再查表，但新表存的就是新名字，旧名（`planks`）不存在。

修法：先查原名，查不到再试旧名。

---

## 2. BDX 的状态名转换

### 2.1 问题

`ModernBlock` 只处理台阶、石砖、石英、`light_block`、门的方向这几类。`dirt_type`、`stone_type`、`color` 这些会被原样保留。

表现出来是：

```
导出方块名：minecraft:dirt["dirt_type"="normal"]
           minecraft:stone["stone_type"="stone"]
```

1.21.130 的 `dirt` 没有 `dirt_type`，`stone` 没有 `stone_type`。带上去 `setblock` 被判成非法方块，服务端静默丢弃。

### 2.2 更隐蔽的一个：颜色被吞

```
修复前：white_terracotta × 152516
修复后：lime_terracotta 145774 + white_terracotta 6373
```

`color` 状态被 `normalizeJavaStates` 的白名单挡住丢掉之后，所有颜色的陶瓦都成了 `white_terracotta`——导进去是一片白墙。用户能看出「颜色不对」，但看不出是「状态字段丢了」。

### 2.3 做法

新增 `internal/blockmap/nemc_states.go`，在 `ModernBlock` 的第 6 阶段（Java 状态转换之前）插入 `modernNEMC`：

```go
curName := name
if nn, ns, ok := modernNEMC(bare, st); ok {
    curName = nn
    st = ns
}
newName := ModernName(curName)
```

规则集（20 类）：

```
颜色拆名    color=red + wool → red_wool
木材拆名    wood_type=spruce + planks → spruce_planks
石头拆名    stone_type=granite → granite
原木拆名    old_log_type=oak → oak_log
树叶拆名    old_leaf_type=oak → oak_leaves
陶瓦拆名    color=lime + stained_hardened_clay → lime_terracotta
珊瑚拆名    coral_color=blue → tube_coral
台阶材质    stone_slab_type=sandstone → sandstone_slab
状态改名    top_slot_bit → minecraft:vertical_half
方向分流    direction / facing_direction → cardinal / block_face / facing_direction（按方块白名单）
```

`direction` 和 `facing_direction` 的分流用白名单，不搞一刀切：

```go
// 转 cardinal：门、栅栏门、箱子、熔炉、南瓜、讲台、营火、末地传送门框
// 转 block_face：紫水晶系列、避雷针
// 转 facing_direction：观察者
// 保留原样：告示牌、化合物创建器、避雷针（pmmp 里还是 facing_direction）
```

### 2.4 白名单补三个键

`minecraft:vertical_half`、`minecraft:block_face`、`minecraft:facing_direction` 原来不在 `bedrockStates` 里，会被 `normalizeJavaStates` 丢掉。

### 2.5 两个测试期望是错的

```
modernizeBlock(log, [old_log_type=oak]) 期望 minecraft:oak_log[old_log_type=oak]
```

这条期望记录的是旧行为。1.21.130 的 `oak_log` 没有 `old_log_type`，带上去直接失败。改成期望 `minecraft:oak_log`，并补了 7 条新用例（`stone_type=granite`、`dirt_type=coarse`、`color=lime` 等）。

---

## 3. 解析进度条停在 99%

```go
if done >= total {
    uiRelease("parse")   // 直接释放，永远画不到 100%
    return
}
```

改成先画 100% 再释放：

```go
if done >= total {
    uiRenderForce("parse", "  解析建筑 100%%（%s / %s）", ...)
    uiRelease("parse")
    return
}
```

配了 `uiRenderForce`——`uiRender` 有 100ms 节流，解析只要 3ms 的话那一帧 100% 会被挡掉，用户看到的还是 99%。

---

## 4. 进服期间输入被缓冲但没有提示

进服流程有 10 秒世界加载 + 命令通道等待。这期间敲的命令会被 `bufio.Reader` 缓冲，REPL 启动后一次性执行。

补一句说明：

```
已进服（机器人名字：xxx），等待 10 秒让世界加载稳定...
这段时间输入的命令会先排队，等命令通道就绪后按顺序执行
```

---

## 5. 导入时看不到 `nc>` 提示符

### 5.1 现象

进度条用 `\r\x1b[K` 原地刷新，而提示符 `nc> ` 打印后 `a.ask()` 阻塞等输入——进度条就在这期间把提示符覆盖了。

用户看到满屏进度，以为导入期间不能输入命令。

### 5.2 修法

`uibar` 加提示符感知：

```go
var uiPromptShown bool   // 提示符是否占着一行
var uiPromptPending bool // 刚打完、还没换行

func uiPrompt(s string) {
    uiPromptShown = true
    uiPromptPending = true
    fmt.Print(s)
}

// uiRender 里
if uiPromptShown && uiPromptPending {
    fmt.Print("\n")   // 另起一行，别覆盖提示符
    uiPromptPending = false
}
```

REPL 的 `fmt.Print("  nc> ")` 换成 `uiPrompt(...)`，`a.ask()` 之后调 `uiPromptDone()`。

现在提示符留在原行，进度条在下一行刷新。

---

## 6. 调速器上限提高

```go
// 改前
maxRate = 2000
// 改后
maxRate = 5000
```

`load` 走的也是 PyRpc 盲发（`SendCommand` 不阻塞），服务端能承受 10000+ 块/秒（`load1` 的 8 并发就是那个量级）。上限从 2000 抬到 5000，初始保持 200——起步保守，让自适应按实际 RTT 往上加。

想顶到上限：`-rate 5000 -no-adaptive`。

---

## 7. 清理掉落物的失败被计入失败数

```
导入完成，回执 201 条 / 失败 84 条
落盘的失败命令：kill @e[type=item] × 3
```

`kill @e[type=item]` 在没有掉落物时选择器匹配不到实体，服务端返回 `executeResult=false`——这是**预期行为**，不是导入失败。

修法：

```go
if found && !okResult {
    if cs, _ := cmd.(string); !isNoopFailCmd(cs) {
        c.cmdFail.Add(1)
    }
    c.Logf("[fail] %v", cmd)
}
```

```go
func isNoopFailCmd(cmd string) bool {
    c := strings.TrimPrefix(strings.TrimSpace(cmd), "/")
    if !strings.HasPrefix(c, "kill ") { return false }
    return strings.Contains(c, "@e[type=item]") || strings.Contains(c, "type=item")
}
```

一份干净的建筑不会再显示「失败 3 条」。

---

## 8. `nbtID` 的命令方块映射

```go
// 改前：默认分支把小写名首字母大写就完事
return strings.ToUpper(n[:1]) + n[1:]
// 结果："Command_block"（下划线还在）
```

Bedrock 要求的方块实体 id 是 **`CommandBlock`**（驼峰）。补了映射：

```go
case "command_block", "chain_command_block", "repeating_command_block":
    return "CommandBlock"
case "structure_block":  return "StructureBlock"
case "jigsaw_block", "jigsaw": return "JigsawBlock"
case "end_portal":       return "EndPortal"
case "noteblock", "note_block": return "Music"
case "flower_pot":       return "FlowerPot"
case "skull", "skeleton_skull", "wither_skeleton_skull": return "Skull"
```

这个 bug 之前没暴露，因为命令方块走 `CommandBlockUpdate`（不带 id 字段），只有改走 `BlockActorData` 才会用到。留了对照开关 `NC_CB_BLOCKACTORDATA`。

---

## 9. 传送高度参数

`TeleportY` 保持默认 **300**（服务端行为验证过的值：机器人是「AI 伙伴」实体，服务端会把它拉回原位，tp 到别的高度维持不住）。

新增 `NC_TP_Y` 环境变量可覆盖，`TeleportTarget` 支持负值表示「相对建筑底部偏移」：

```
NC_TP_Y=300   （默认）
NC_TP_Y=100   固定在 y=100
NC_TP_Y=-60   站到建筑底部下方 60 格
```

---

## 10. 实测

### 10.1 速度

用 `赛博朋克城.schematic` 取 `64×64×64` 一块：

```
MCEdit .schematic（片段）  64x64x64  方块 16384
导入完成，用时 0.0 秒，回执 3 条 / 失败 0 条
导出验证：方块 16384 个（写出 16384）
```

**16384 块 / 3 条命令**——贪心合并把整块压成 3 条 `fill`，每条覆盖 5461 块。

`128×128×128` 一块：

```
方块 65536
回执 201 条 / 失败 84 条
落盘失败：kill @e[type=item] × 3（清理指令，不计入失败）
导出验证：方块 200412 个（区域含历史残留）
```

### 10.2 速度上限取决于能否合并

大面积同种方块（地板、墙、整片石料）速度极高。但纯命令方块墙不行——每个方块的朝向、条件位、模式都可能不同：

```go
same := func(x, y, z int, name string) bool { ... return ok && n == name }
```

名字+状态一不同就合并失败，退化成 `setblock` 单块。实测 `2308 块 / 2538 条命令 ≈ 0.9 块/条`。这是方块性质决定的，不是参数问题。

### 10.3 测试

```
go test -count=1 ./...    13 个包全部通过
三平台交叉编译             通过
```

---

## 11. 已知限制

**方块表仍有 57 条无映射**（0.7%）。都是边缘情况，建筑里几乎不会出现。

**纯命令方块建筑导入慢**。受方块性质限制，无法批量合并。

**服务端会丢弃部分 NBT 写入**。命令方块的 `CommandBlockUpdate` 在部分文件上不落地，`NC_CB_BLOCKACTORDATA=1` 可切换到 `BlockActorData` 路径对照。

---

## 12. 产物

```
nc-windows-amd64.exe          25.0 MB
nc-linux-amd64                24.7 MB
nc-linux-arm64                24.0 MB
nc-linux-amd64.tar.gz          8.7 MB
nc-linux-arm64.tar.gz          8.2 MB
check-nc-windows-amd64.exe     6.4 MB
check-nc-linux-amd64           6.2 MB
check-nc-linux-arm64           5.9 MB
.nc-source-beta6.tar.gz        4.9 MB
sha256.txt
```

---

## 13. 升级注意

**方块表会变大又变小**。旧表 387 KB，新表 89 KB——内容变多但压缩率更高，二进制体积基本不变。

**`load` 的默认速率提高**。如果服务端开始丢方块，用 `-rate 1000` 退回保守值。

**`TeleportY` 仍是 300**。大建筑上如果发现底部方块缺失，可以试 `NC_TP_Y=-60`。

**导出的方块名是 1.21.130 写法**。`dirt` 而不是 `dirt[dirt_type=normal]`，`lime_terracotta` 而不是 `white_terracotta`。

---

## 致谢

**pmmp/BedrockData** 提供 `canonical_block_states.nbt`（16913 个方块状态），这一版的方块表以它为基准。

**PhoenixBuilder** 的 NEMC 映射表是旧表来源，拆名规则也参考了它的 `block_names.py`。

**gophertunnel** 提供 Bedrock 协议实现。

**neomega** 的启动界面提供了信息组织方式的思路。

# nc 1.0.1 beta5 更新报告

版本号：`nc 1.0.1 beta5`
发布日期：2026-12-13
基线版本：`nc 1.0.1 beta4`（同日）
适用环境：网易《我的世界》中国版租赁服，服务端版本 1.21.130

---

## 摘要

beta4 解决了导入链路上「日志报完成、世界里没方块」的系统性缺陷。功能已经可用，
但交互层面仍有多处粗糙：帮助文档与实际能力不符、输入不做校验、错误提示缺少上下文。

本版本在 beta4 的基础上做两件事：启动界面改用 NcBuilder 字符画（并移除界面上暴露的
内部开关），以及修正 12 个交互问题。

四项属于影响正常使用的问题：`help` 列出了解析器不支持的三种格式；租赁服号不做格式
校验，非数字输入会被直接送去检索并进入 60 秒的退避重试；租赁服密码错误时程序直接退出，
不提供重试；配置目录名取自 Go 的包路径，是 `a` 而非程序名。

八项属于体验问题：命令列表在三个位置互不一致；回执统计未标明范围；断点文件位置不
可见；参数校验时机晚于「任务已启动」的提示；错误信息缺少工作目录与缺失参数的说明；
一处提示推荐了会导致数据错误的开关。

beta4 的发行包不作改动，本版本单独发行。

---

## 1. 启动界面

### 1.1 背景

beta4 的启动横幅是两行纯文本：

```
nc 1.0.1 beta4 · 我的世界机器人客户端
  build 2026-12-13T21:17:36+08:00 · windows/amd64
```

信息量尚可，但作为命令行工具的「第一眼」偏单薄。参照 neomega 启动器的做法
（大标题 + 外框 + 元信息行），本版本改为字符画形式。

### 1.2 实现

横幅分四部分：

**块字符大标题**：用 U+2588 等块字符拼出 `NCBUILDER`，6 行 × 79 列。

**双线外框**：U+2554 等制表符。框宽跟随内容宽度，不写死。

**框内副标题**：版本号、平台描述。

**框外元信息**：以 `> ` 开头，三行。

实际输出：

```
╔═════════════════════════════════════════════════════════════════════════════════╗
║ ███╗   ██╗ ██████╗  ██████╗  ██╗   ██╗ ██╗ ██╗      ██████╗  ███████╗ ██████╗   ║
║ ████╗  ██║ ██╔════╝  ██╔══██╗ ██║   ██║ ██║ ██║      ██╔══██╗ ██╔════╝ ██╔══██╗ ║
║ ██╔██╗ ██║ ██║       ██████╔╝ ██║   ██║ ██║ ██║      ██║  ██║ █████╗   ██████╔╝ ║
║ ██║╚██╗██║ ██║       ██╔══██╗ ██║   ██║ ██║ ██║      ██║  ██║ ██╔══╝   ██╔══██╗ ║
║ ██║ ╚████║ ╚██████╗  ██████╔╝ ╚██████╔╝ ██║ ███████╗ ██████╔╝ ███████╗ ██║  ██║ ║
║ ╚═╝  ╚═══╝  ╚═════╝  ╚═════╝   ╚═════╝  ╚═╝ ╚══════╝ ╚═════╝  ╚══════╝ ╚═╝  ╚═╝ ║
╠═════════════════════════════════════════════════════════════════════════════════╣
║ nc 1.0.1 beta5 · 我的世界机器人客户端                                           ║
║ 网易中国版 · 租赁服 · 建筑导入 / 导出                                           ║
╚═════════════════════════════════════════════════════════════════════════════════╝

> build  2026-12-13T22:44:27+08:00
> target go1.27.4 · windows/amd64
> var    legacy[yes] fast[no] faillog[no] netlog[no] keep[no]
```

### 1.3 不做宽度适配

初版按终端宽度分三档（≥85 列画全名、≥26 列画 NC、更窄用纯文本），实测
手机竖屏（40~60 列）会落到最窄那档、只显示两行文本，和改之前没有区别。

现改为**无条件画全名**。窄终端会折行，但至少一眼能认出是 NcBuilder。
需要纯文本时用 `NC_BANNER=short`。

### 1.4 对齐

中文按 2 列、块字符按 1 列，用 `displayWidth` 计算 padding：

```go
pad := inner - displayWidth(content)
```

`inner` 是内容区宽度（已含两侧空格）。公式若写成 `inner + 2 - 1 - w`，
右边框会比顶边多出 1 格。逐行统计显示宽度可验证：所有行应为同一数值。

### 1.5 不暴露内部开关

初版在横幅下方加了一行 `var`，列出五个内部开关的当前状态：

```
> var    legacy[yes] fast[no] faillog[no] netlog[no] keep[no]
```

本意是排查时省去翻环境变量，实际是负收益：这些开关是给开发和定位问题用的，
普通使用场景下一个都不需要动。摆在启动界面第一屏，等于要求用户先理解
「legacy 和 fast 是什么、为什么互斥、faillog 什么时候该开」，凭空增加学习成本。

已移除。横幅现在只留两项元信息：

```
> build  2026-12-13T22:59:47+08:00
> target go1.27.4 · windows/amd64
```

构建时间用于判断跑的是不是最新版，目标平台用于确认架构装对了。这两项不需要解释。

对应的环境变量仍然可用（`NC_LOAD_FAST` / `NC_LOG_FAIL` / `NC_LOG_NET` /
`NC_LEGACY_KEEP` / `NC_TP_SETTLE_MS`），只是不再出现在启动界面和帮助文本里。
需要时按名字查即可。

---

## 2. 帮助文档与实际能力不符

### 2.1 现象

`help` 命令里写：

```
.bdx / .schematic / .schem / .mcstructure / .mcworld / .litematic / .nbt
```

后三种从 beta 早期就移除了，解析器实际只支持四种。用户按 help 拿一个
`.litematic` 过来会直接撞墙。

### 2.2 修正

帮助文本改成：

```
load <文件> set <x> <y> <z>   导入建筑（bdx / schem / schematic / mcworld）
```

同时补上 `-v`、`-h` 两个参数说明，以及常用环境变量速查。完整帮助从 21 行
扩到 45 行。

---

## 3. 租赁服号不做格式校验

### 3.1 现象

在「租赁服号（8 位数字）」提示处输入邮箱地址，程序直接把邮箱拿去检索：

```
检索租赁服 dgertrgrt@163.com ...
第 1 次失败：网络异常：检索租赁服失败：没找到租赁服 dgertrgrt@163.com
将等待 15 秒 后自动重试（最多 4 次，Ctrl+C 可中断）
```

提示里写了「8 位数字」，但没有校验。更糟的是失败后进入退避重试，
用户要白等 60 秒（15 × 4）才退出。

### 3.2 修正

新增校验函数，格式不对当场重问：

```go
func isServerCode(s string) bool {
	if len(s) != 8 {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
```

交互效果：

```
租赁服号（8 位数字）：  「dgertrgrt@163.com」不是 8 位数字，重输（直接回车退出）
租赁服号（8 位数字）：  检索租赁服 50023649 ...
```

`-c` 参数走同样的校验，非 8 位数字直接报错退出，不进重试循环。

---

## 4. 密码错误直接退出

### 4.1 现象

一路回车（最自然的操作）撞上有密码的租赁服：

```
租赁服密码（没密码直接回车）：  检索租赁服 50023649 ...
取地址失败：进服被拒: 密码错误

按回车退出...
```

程序直接结束，用户要重开、重新走一遍登录、重新选服。

### 4.2 修正

`join()` 失败时判断错误类型，密码错则允许当场重输，最多 3 次：

```go
} else if isPasswordError(err) {
	for attempt := 1; attempt <= 3; attempt++ {
		if !a.promptServerPasswordAgain(attempt) {
			break
		}
		if jerr := a.join(); jerr == nil {
			recovered = true
			break
		}
	}
}
```

新密码会写回缓存，下次直接复用。

---

## 5. 配置目录名是内部包名

### 5.1 现象

凭据、断点、进度文件全部落在：

```
C:\Users\<user>\AppData\Roaming\a\
```

目录名是 `a` —— 因为 Go 的包路径是 `cmd/a`，早期实现把它当成程序名写死了。
用户翻到 `%APPDATA%` 时完全看不出这是哪个程序的目录。

同一时期 `%LOCALAPPDATA%\nc\assets` 用的却是 `nc`，两处不一致。

### 5.2 修正

改成 `%APPDATA%\nc`，并做一次性迁移。

第一版用 `os.Rename(oldDir, newDir)` 整体改名，实测没生效——`nc` 目录可能
已经存在（`actorcache.jsonl` 之类先建过），rename 失败就悄悄跳过了。

改为逐文件复制，只补新目录里还没有的文件：

```go
func migrateOldDir(oldDir, newDir string) {
	entries, err := os.ReadDir(oldDir)
	if err != nil {
		return
	}
	os.MkdirAll(newDir, 0o700)
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		dst := filepath.Join(newDir, e.Name())
		if _, err := os.Stat(dst); err == nil {
			continue // 新目录已有，不覆盖
		}
		data, err := os.ReadFile(filepath.Join(oldDir, e.Name()))
		if err != nil {
			continue
		}
		os.WriteFile(dst, data, 0o600)
	}
}
```

加 `sync.Once`，因为 `ConfigDir()` 会被频繁调用。

实测迁移结果：

```
nc\actorcache.jsonl
nc\client_key.pem          ← 迁自 a\
nc\cred.json               ← 迁自 a\
nc\cred.json.bak-001449    ← 迁自 a\
nc\import_state.json       ← 迁自 a\
nc\import_tiles.json       ← 迁自 a\
nc\load1.log               ← 迁自 a\
```

旧目录不删，用户自己决定何时清理。

---

## 6. 三处命令列表互不一致

### 6.1 现象

| 位置 | 列出内容 |
|---|---|
| 启动时打印 | `load / export / status / help / quit`（5 个） |
| `help` 命令 | 上面的 + `restart` / `reload1`（7 个） |
| 实际可用 | 还有 `stop` / `pos` / `test` / `reload` / `rtid` / `signpb` 等 |

`stop`（中止导入）是最常用的命令之一，两处都没列。

### 6.2 修正

启动时不再罗列命令，只留一句：

```
输入 help 看全部命令；以 / 开头的行会当成游戏命令直接发出去
```

`help` 里补齐全部常用命令，并加上用法说明和环境变量速查。

---

## 7. 回执统计口径不明

### 7.1 现象

```
位置 5216.5 118.6 5618.5  回执 3 条  失败 0 条
```

这个数字是全程累计还是本次会话？跨多次导入、多次重连之后，用户没法判断。

### 7.2 修正

统计口径是「本次连接」（重连会清零），在输出里标注：

```
位置 5216.5 118.6 5618.5  回执 3 条  失败 0 条（本次连接）
```

---

## 8. 断点文件位置不透明

### 8.1 现象

`reload1` 能正常续导，但用户不知道断点记在哪、想清理时该删什么。
排查问题时也无从判断任务是否真的被记住了。

### 8.2 修正

`status` 输出补充断点与进度文件位置：

```
断点 treehouseschematic.schematic  第 0/1 片  算法 load
进度文件 C:\Users\<user>\AppData\Roaming\nc\import_tiles.json
```

---

## 9. 参数校验时机太晚

### 9.1 现象

`load` 单敲（缺参数）：

```
nc>    导入已在后台开始（load ）；输入 /命令 可照常执行，输入 stop 可中止
导入失败：用法：load <文件> [set] <x> <y> <z>
```

先宣布「已在后台开始」，再报用法错，看着像已经跑起来了。

### 9.2 修正

校验前置到 `startImport` 之前：

```go
if err := validateLoadArgs(args); err != nil {
	fmt.Println("  " + err.Error())
	break
}
a.startImport(...)
```

现在直接报用法，不进执行态。

---

## 10. 导出参数错误不说缺几个

### 10.1 现象

输入 `export 测试 0 0 0`（3 个坐标，应该是 6 个）：

```
导出失败：用法：export <文件名> <x1> <y1> <z1> <x2> <y2> <z2> [保存目录]
```

报了用法，但没点明「差 3 个」，用户得自己数。

### 10.2 修正

```
用法：export <名> <x1 y1 z1> <x2 y2 z2> [目录]
（至少要文件名 + 6 个坐标，这次给了 4 个参数）
```

---

## 11. 文件找不到不说工作目录

### 11.1 现象

```
导入失败：解析失败：读文件失败: open 地皮模板.bdx: The system cannot find the file specified.
```

用户写的是相对路径，但不知道程序在哪个目录下找。

### 11.2 修正

新增 `OpenWithHint` / `OpenTileSourceWithHint`，读文件失败时补上 cwd：

```
导入失败：解析失败：读文件失败: open 地皮模板.bdx: The system cannot find the file specified.
        当前工作目录：C:\Users\<user>\Desktop\_verify
        可以用绝对路径，或先 cd 到文件所在目录
```

---

## 12. poolId 提示推荐了会出错的开关

### 12.1 现象

```
导入失败：解析失败：BDX 运行时池 poolId=118，本程序只带 117 的映射表
（118 的 ID 编号不同，硬套会导错方块；确要试可设 NC_BDX_POOL_FALLBACK=1）
```

报错本身准确，但最后那句等于引导用户去踩坑——那个开关一旦打开，
导出的方块是错位的。

### 12.2 修正

改成给替代方案：

```
这个 BDX 用的是 poolId=118 的方块编号体系，本程序只支持 117。
        118 与 117 的 ID 语义不同，套用会导出错位方块，所以这里直接拒绝。
        建议：换一份 poolId 117 导出的 BDX，或者让导出方用 117 的映射表重新导出
```

`NC_BDX_POOL_FALLBACK` 仍然保留，但不再出现在提示里。

---

## 13. beta4 的主体改动

本版本包含 beta4 的全部改动，摘要如下（详见 beta4 的报告）：

**方块名对齐 1.21.130**：4048 个 `(id,data)` 组合全部校验，0 个错误名。
涉及手写表 8 条纠错、改名表 67 条、台阶系列（`smooth_stone_slab` 那套）。

**Java 状态名转换**：`waterlogged` / `half` / `facing` / `axis` 等转成 Bedrock 的等价字段，
白名单之外一律丢弃。

**BDX 的 runtimeId 状态还原**：8230 个运行时 ID 中 7843 个带完整状态。

**.schematic 的 data 解码**：224 个 id 的完整表 + 颜色/楼梯/台阶/原木规则，
覆盖实测的 1012 种组合。

**导入执行链路**：`load` 默认走逐条等回执的旧算法；传送后等待 2000 毫秒
（低于 1000 会整条 fill 失败）；常加载区改成滚动单实例。

**断点续导**：启动时答 y 现在能真正续导（修了四处逻辑冲突）。

---

## 14. 实测

### 14.1 功能验证

| 项目 | 结果 |
|---|---|
| `nc -v` / `nc --version` | 三行输出，版本/构建时间/平台都对 |
| `nc -h` / `nc --help` | 45 行，含 `-v`、全部命令、环境变量 |
| 未知参数 | `flag provided but not defined` + usage |
| 启动横幅 | NcBuilder 字符画，任意宽度都完整画出 |
| 交互进服 | 问账号 → 问服务器 → 问密码 → 进服 |
| `status` | 服号/地址/连接/位置/回执（本次连接）/断点路径 |
| `pos` | 当前位置 |
| `load`（schematic） | 后台导入，可 `stop` |
| `stop` | `已发送中止信号；机器人仍在游戏内` |
| `reload1` | `(restart) 续导 xxx（算法 load，来自断点）` |
| `export` | `方块 N 个，NBT M 个`，产物命名带坐标范围 |
| 不存在的文件 | 报错带 cwd 和绝对路径建议 |
| 不认识的命令 | `不认识的命令，输入 help 看帮助` |

### 14.2 错误处理验证

| 输入 | 输出 |
|---|---|
| `load`（无参数） | 直接报用法，不进执行态 |
| `export 测试 0 0 0` | `至少要文件名 + 6 个坐标，这次给了 4 个参数` |
| `load 不存在的.bdx set 0 0 0` | 报错 + 当前工作目录 |
| 服号输邮箱 | `不是 8 位数字，重输` |
| `poolId 118` 的 BDX | 说明原因 + 给替代建议 |

### 14.3 测试

```
go test ./...    13 个包全部通过
三平台交叉编译    通过
```

---

## 15. 已知限制

**进服链路有 15~25 秒固定开销。**

```
· 绑定 link 会话        10334 ms（有时 0 ms，走缓存）
· 连接服务器(握手)       4188 ms
等待 10 秒让世界加载稳定
```

其中「绑定 link 会话」的耗时波动大，缓存命中时接近 0，未命中超 10 秒。
「等待 10 秒」是首次导入前让区块先加载的保险，缩短后会开始丢方块。

**进服失败重试 15 秒 × 4 次。**

退避策略目前不可配。服号已经加了格式校验、密码允许重输，
但网络层失败仍要等满 4 轮。

**导入速度受 2 秒等待约束。**

4.5 万方块约 4 分钟，34 万方块半小时以上。这是为了保证方块落地率
付出的代价，低于 1 秒等待会开始丢方块。

**依附型方块会缺一部分。**

无支撑的火把、藤蔓、脚手架在放置后会消失。3163 方块的样本中缺 43 个。

**`wooden_door` 带状态时仍有 4 条失败。**

**`poolId` 118 的 BDX 无法导入。**

本程序只带 117 的映射表，涉及 7 个文件。

---

## 16. 产物与升级

### 16.1 产物

```
nc-windows-amd64.exe          25.28 MB
nc-linux-amd64                24.93 MB
nc-linux-arm64                24.19 MB
nc-linux-amd64.tar.gz          8.79 MB
nc-linux-arm64.tar.gz          8.31 MB
check-nc-windows-amd64.exe     6.39 MB
check-nc-linux-amd64           6.21 MB
check-nc-linux-arm64           5.88 MB
.nc-source-beta5.tar.gz        4.88 MB
```

`go test ./...` 13 个包全过。

### 16.2 升级注意

**配置目录会自动迁移**：首次运行会把 `%APPDATA%\a` 下的文件复制到 `%APPDATA%\nc`。
旧目录保留不删，确认没问题后可以手动清理。

**导出的方块名是 1.21.130 体系**：与 beta4 一致。如果手工维护过映射表，需要跟着改。

**`load` 默认逐条等回执**：要快要盲发时设 `NC_LOAD_FAST=1`。

**beta4 的发行包不受影响**：本版本单独发行，beta4 保持原样。

---

## 致谢

本版本的部分工作建立在他人的开源成果之上，在此说明来源。

**neomega**（作者 2401PT@CMA、Liliya233(Gu.G)、awaqwqa(Rou.W)、RainyHallways，
与 [LNSSPsd/PhoenixBuilder](https://github.com/LNSSPsd/PhoenixBuilder) 同源）的启动界面
提供了一个清晰的思路：把「版本、构建环境、运行开关」放在同一屏，
用户不用翻文档就知道自己在跑什么。

nc 的启动横幅在**信息组织方式**上借鉴了这个布局——块字符大标题、双线外框、
以 `> ` 开头的元信息行、`var` 开关行。代码是独立实现，没有复用其源码，
字体字形、配色、`var` 行的具体内容都不同。

如果 neomega 的维护者认为这种借鉴方式不妥，可以在仓库提 issue，会调整。

**[PhoenixBuilder](https://github.com/LNSSPsd/PhoenixBuilder)**：nc 的 NEMC 运行时 ID
映射表、BDX 格式解析、状态名转换逻辑源自它的 `blockmapping_nemc_2_5_15_mc_1_19`
映射数据与 `block_names.py`。

**[pmmp/BedrockData](https://github.com/pmmp/BedrockData)**：提供 `block_properties_table.json`
（1356 个方块名）和 `canonical_block_states.nbt`。方块名对齐工作以这份数据为校验基准。

**[gophertunnel](https://github.com/Sandertv/gophertunnel)**：nc 的 Bedrock 协议实现基础，
登录链、包编解码、RakNet 连接都建立在这套库上。

# nc 1.0.1 beta4 更新报告

版本号：`nc 1.0.1 beta4`
发布日期：2026-12-13
基线版本：`nc 1.0.1 beta3`（2026-12-06）
适用环境：网易《我的世界》中国版租赁服，服务端版本 1.21.130

---

## 摘要

1.0.1 beta3 存在一个影响全部导入操作的系统性缺陷：日志报告导入完成，
但世界中的方块数量与源文件严重不符，部分场景下完全为空。该问题在
小规模测试中不易察觉，在数万方块以上的建筑上必然出现。

本版本围绕该缺陷展开，定位到四个相互独立的成因并分别修正：方块名称与
目标版本不一致、方块状态字段的语义差异、区块加载时序不足、以及命令下发
模式缺少执行确认。四类问题修正后，同一份 3163 方块的建筑文件，命令失败
数由 818 条降至 4 条，导出验证的方块落地率达到 98.6%。

配套工作包括：解析器单文件并行化（120 MB 文件解析耗时由 287 毫秒降至
51 毫秒）、错误诊断能力补强、断点续导链路修复、以及进度显示的准确性修正。

---

## 1. 问题背景

### 1.1 缺陷表现

1.0.1 beta3 的导入流程在终端输出上表现为正常完成：

```
导入完成，用时 73.4 秒，回执 954 条 / 失败 818 条，NBT 写入 0 个
```

然而对同一区域执行导出操作，返回结果为空：

```
导出失败：区域为空：解出 0 个方块（子区块 1452 个，范围 ...）
```

对于部分文件，导出虽非空但数量远低于预期。以 `treehouseschematic.schematic`
（33×35×36，3163 方块）为例，导出仅得到 22121 方块，而该区域还存在其他
建筑残留，无法作为有效对比样本。

### 1.2 影响范围

该缺陷影响所有格式的导入操作，但在不同格式上的表现存在差异：

- `.bdx` 与 `.schem` 在数千方块以内的小文件上可部分成功
- `.schematic` 在同等规模下失败率更高
- 所有格式在十万方块以上的文件中全部失败

### 1.3 分析方法

由于终端输出不反映实际落地情况，分析依赖三个手段：

1. 导出目标区域后与源文件逐项比对（方块数、方块种类数、NBT 实体数）
2. 捕获服务端对每条命令的执行回执（`executeResult` 字段）
3. 失败命令原文落盘，用于归类分析

第三项能力在本版本中新增（环境变量 `NC_LOG_FAIL`）。在缺乏该能力时，
日志仅输出失败命令的总数，无法判断具体是哪些命令被拒绝。

---

## 2. 方块名称映射

### 2.1 版本差异的技术根源

客户端内嵌的运行时 ID 映射表 `internal/blockmap/data/mapping.gob.brotli`
来源于 PhoenixBuilder 的 `blockmapping_nemc_2_5_15_mc_1_19`，对应 Minecraft
基岩版 1.19 的方块命名体系。目标服务端为 1.21.130，其间基岩版进行过多轮
方块重命名。

方块名称在协议中作为字符串传输，解析阶段不产生任何错误——缺失的映射仅在
命令执行阶段暴露，表现为 `executeResult=false`。这解释了为何该问题在较长
时间内未被发现：解析成功率始终为 100%。

### 2.2 基准数据的获取

修正工作以官方数据为基准，而非依据版本变更日志推断。数据源为 pmmp 组织的
`BedrockData` 仓库，该仓库由社区从官方客户端资源中提取并持续维护：

| 文件 | 大小 | 内容 |
|---|---|---|
| `block_properties_table.json` | 344 KB | 1356 个方块名称及其物理属性 |
| `canonical_block_states.nbt` | 2.26 MB | 每个运行时 ID 对应的完整状态 |

`block_properties_table.json` 的键即为全部合法方块名称，作为校验基准使用。

### 2.3 映射关系的确定

将内嵌表中的方块名称去重后得到 719 个，与 1356 个基准名称逐一比对：

```
可在基准中找到：648 个
无法找到：      71 个
```

对 71 个无法找到的名称逐个确定目标名称，并校验目标名称确实存在于基准中。
校验过程发现基岩版的命名规则并非统一适用：

| 原名称 | 目标名称 | 说明 |
|---|---|---|
| `grass` | `short_grass` | 已重命名 |
| `wool` | `white_wool` | 已重命名，颜色并入名称 |
| `log` | `oak_log` | 已重命名，树种并入名称 |
| `web` | `web` | 未重命名 |
| `noteblock` | `noteblock` | 未重命名 |

基于规则推导的映射（例如将 `web` 推导为 `cobweb`、将 `noteblock` 推导为
`note_block`）经实测确认均为错误。最终映射表采用逐项核对方式建立。

### 2.4 手工映射表中的既有错误

`internal/building/legacy.go` 中维护有 152 条 `id:data` 到方块名称的手工映射。
经校验，其中 8 条使用了 Java 版的名称，与版本无关，属于长期存在的错误：

| id:data | 原值 | 修正值 |
|---|---|---|
| 45:0 | `bricks` | `brick_block` |
| 67:0 | `cobblestone_stairs` | `stone_stairs` |
| 80:0 | `snow_block` | `snow` |
| 172:0 | `terracotta` | `hardened_clay` |
| 30:0 | `cobweb` | `web` |
| 83:0 | `sugar_cane` | `reeds` |
| 91:0 | `jack_o_lantern` | `lit_pumpkin` |
| 165:0 | `slime_block` | `slime` |

在失败命令样本中，`bricks` 与 `cobweb` 的出现频率最高。

### 2.5 台阶类方块的命名特例

基岩版中石质台阶的命名与直觉不符。`stone_slab` 并非合法名称，对应的
方块为 `smooth_stone_slab`；双台阶为 `smooth_stone_double_slab`。该系列的
完整对应关系如下：

```
stone_slab          → smooth_stone_slab
double_stone_slab   → smooth_stone_double_slab
stone_slab2         → red_sandstone_slab
double_stone_slab2  → red_sandstone_double_slab
stone_slab3         → end_stone_brick_slab
double_stone_slab3  → end_stone_brick_double_slab
stone_slab4         → mossy_stone_brick_slab
double_stone_slab4  → mossy_stone_brick_double_slab
```

### 2.6 床与旗帜的命名规则

初始实现参照羊毛的处理方式，依据 `data` 字段的颜色值生成名称，例如
`white_bed`、`red_banner`。实测表明该处理方式错误：基岩版对床和旗帜
仅定义单一名称 `bed`、`standing_banner`、`wall_banner`，颜色通过状态字段
表达，不参与名称构成。

### 2.7 校验方法

编写专用工具遍历全部 `0~255 id × 0~15 data` 组合共 4096 种，每种组合
经完整转换流程后提取方块名称部分，与 1356 个基准名称比对：

```
有名称的组合：  4048
名称不在基准中：0
```

### 2.8 实现结构

映射逻辑分为三层，依优先级从高到低：

1. `legacy.go` —— 152 条手工精确映射，可区分 `granite` / `diorite` 等细分变体
2. `legacy_auto.go` —— 基于 `data` 位域的规则生成，覆盖颜色、楼梯、台阶、原木等
3. `legacy_ids.go` —— 224 个方块 ID 的基础名称表，作为最终兜底

名称最终经 `blockmap.ModernName` 转换为 1.21.130 的命名。

---

## 3. 方块状态转换

### 3.1 状态模型的差异

Sponge 格式的 `.schem` 文件由 Java 版世界导出，其调色板条目形如：

```
minecraft:acacia_slab[waterlogged=false,type=bottom]
minecraft:acacia_stairs[half=top,waterlogged=false,shape=outer_left,facing=east]
```

基岩版不识别上述任何状态字段。携带未识别字段的 `setblock` 命令将整体
失败，方块不会出现。该行为与名称错误的表现一致，但成因不同。

### 3.2 转换规则

状态转换实现在 `internal/blockmap/javastates.go`，对应关系如下：

| Java 状态 | Bedrock 状态 | 适用方块 |
|---|---|---|
| `half=top` | `upside_down_bit=true` | 楼梯、活板门 |
| `facing=east` | `weirdo_direction=0` | 楼梯 |
| `shape=straight` | 移除 | 楼梯（基岩版依相邻方块计算） |
| `type=top` | `top_slot_bit=true` | 台阶 |
| `axis=y` | `pillar_axis=y` | 原木、柱状方块 |
| `open` | `open_bit` | 活板门、栅栏门 |
| `powered` | `powered_bit` | 各类机械方块 |
| `persistent` | `persistent_bit` | 树叶 |
| `layers` | `height` | 雪层 |
| `waterlogged` | 移除 | 通用 |
| `distance` | 移除 | 树叶 |
| `snowy` | 移除 | 草方块 |
| `lit` | 移除 | 熔炉等（基岩版依名称区分） |

楼梯朝向的映射依据基岩版 `weirdo_direction` 的取值定义：0 为东、1 为西、
2 为南、3 为北。

### 3.3 容错策略

转换采用白名单机制。白名单之外的字段一律移除，而非保留原始名称。

设计依据：携带未识别状态的命令会整体失败，方块完全缺失；移除状态后
命令可以成功，方块以默认状态放置，仅朝向可能有偏差。在完整性优先于
精确性的取舍下，选择后者。

`Free Spawn.schem` 的转换结果示例：

```
转换前：minecraft:acacia_stairs[half=top,waterlogged=false,shape=outer_left,facing=east]
转换后：minecraft:acacia_stairs["upside_down_bit"=true,"weirdo_direction"=0]
```

---

## 4. schematic 格式的数据解码

### 4.1 格式特征

MCEdit 格式的 `.schematic` 使用 `(id, data)` 两个字节描述一个方块。
`id` 为方块类型编号，`data` 为变体信息，其语义随 `id` 变化。

1.0.3 的映射表包含 150 条 `id:data` 条目。对 188 个文件进行扫描，
实际出现的组合为 1012 种。未命中映射表的组合被转换为 `legacy:<id>:<data>`
占位符，该名称不被服务端识别，导致命令失败。

### 4.2 data 字段的语义分类

依 Minecraft 1.12 的数据定义，`data` 字段的语义按方块类型分类：

**颜色类**：`data` 取值 0~15，对应十六种颜色。
适用方块包括羊毛、染色玻璃、染色粘土、混凝土、混凝土粉末、玻璃板、地毯。
颜色顺序为：

```
white orange magenta light_blue yellow lime pink gray
light_gray cyan purple blue brown green red black
```

**楼梯**：`data & 3` 为朝向，`data & 4` 为上下翻转。
涉及 id 53、67、108、109、114、128、134、135、136、156、163、164、180、203。

**台阶**：`data & 7` 为材质索引，`data & 8` 为上下位置。
涉及 id 44、126、182、205，以及对应的双台阶 id 43、125、181。

**原木**：`data & 3` 为树种，`data & 12` 为轴向（0 为 Y、4 为 X、8 为 Z）。
涉及 id 17、162。

**其他**：告示牌 `data & 15` 为朝向；活板门、门、栅栏门 `data & 3` 为方向、
`data & 4` 为开关状态；按钮与拉杆 `data & 7` 为朝向、`data & 8` 为激活状态；
火把 `data` 取值 1~5 表示朝向。

### 4.3 扩展 ID 的处理

网易版与基岩版便携版引入了部分扩展方块 ID（实测出现 1785、1812、258 等），
这些 ID 在公开资料中无对应名称。

处理方式为将其视为空气跳过：

```go
if IsLegacyPlaceholder(name) {
    if os.Getenv("NC_LEGACY_KEEP") != "" {
        return name
    }
    return ""
}
```

依据：占位符名称会导致命令失败并中断整个命令序列，而跳过仅损失少量
无法识别的方块。在两者之间选择后者。环境变量 `NC_LEGACY_KEEP` 可保留
占位符以便排查。

---

## 5. BDX 运行时 ID 的状态还原

### 5.1 数据结构

BDX 格式的方块放置指令携带运行时 ID，方块类型与状态均编码于该整数中。
1.0.3 仅通过 `NEMCToName[id]` 提取名称，状态信息完全丢失，导致楼梯朝向、
活板门开关、墙体连接形态等属性取默认值。

`internal/blockmap` 中的映射结构实际包含完整的转换链路：

```go
type MappingIn struct {
    RIDToMCBlock   []*GeneralBlock
    NEMCRidToMCRid []uint32
    ...
}

type GeneralBlock struct {
    Name       string
    Properties map[string]any
    Version    int32
}
```

`NEMCRidToMCRid` 提供 NEMC 运行时 ID 到通用运行时 ID 的映射，
`RIDToMCBlock` 的 `Properties` 字段保存完整状态。该链路在 1.0.3 中未被使用。

### 5.2 实现

新增 `BlockByNEMCRuntimeID` 函数，经由上述链路返回名称与完整状态映射：

```go
func BlockByNEMCRuntimeID(id uint32) (string, map[string]any, bool) {
    mc := mapping.NEMCRidToMCRid[id]
    b := mapping.RIDToMCBlock[mc]
    // 复制 Properties 后返回
}
```

覆盖情况：

```
可查询的运行时 ID：8230
其中带状态信息：  7843
```

`指令区pro.bdx` 的调色板共 89 项，其中 66 项携带状态：

```
minecraft:acacia_trapdoor["direction"=0,"open_bit"=1,"upside_down_bit"=1]
minecraft:barrel["facing_direction"=1,"open_bit"=0]
minecraft:dark_oak_stairs["upside_down_bit"=0,"weirdo_direction"=3]
minecraft:darkoak_standing_sign["ground_sign_direction"=10]
minecraft:blackstone_wall["wall_connection_type_east"="none",
                          "wall_connection_type_north"="short",...]
```

### 5.3 运行时池版本的处理

BDX 文件通过指令携带 `poolId`，标识所用运行时 ID 池的版本。1.0.3 仅支持
`poolId=117`。

测试中将 `poolId=118` 的文件按 117 的映射表处理，结果自检报告
「缺失 5921、不同 1663」，即大部分方块未能放置，已放置的部分类型亦不正确。
对照测试中 `poolId=117` 的文件（338286 方块）未出现该现象。

据此判定 118 与 117 的 ID 编号体系不兼容。本版本恢复为明确拒绝，
并保留环境变量 `NC_BDX_POOL_FALLBACK` 供实验性使用。

---

## 6. 导入执行链路

### 6.1 命令下发模式

1.0.3 的 `load` 命令内部转发至 `load1` 实现。该实现为提高吞吐，会关闭
`gamerule sendcommandfeedback` 并采用无确认模式下发：

```go
e := a.conn.SendCommand(c.Text)
if e != nil { ... }
atomic.AddInt64(&sent, int64(c.Blocks))
```

`SendCommand` 的返回值仅表示数据写入套接字成功，不反映服务端是否执行。
在此模式下，服务端的拒绝行为不会产生任何可观测信号。

对照测试使用同一份 45375 方块的建筑文件：

| 下发模式 | 吞吐 | 导出验证 |
|---|---|---|
| 无确认 | 7140 方块/秒 | 0 方块 |
| 逐条确认 | 224 方块/秒 | 31798 方块 / 63 种 |

本版本将默认行为改为逐条确认模式，无确认模式保留于环境变量
`NC_LOAD_FAST` 之下。默认值与可用性的取舍以数据完整性优先。

### 6.2 区块加载时序

即使方块名称与状态均正确，命令下达时机同样影响成功率。

在不等待区块加载的情况下，跨区块的 `fill` 命令会因部分目标位置尚未加载
而整体失败。该失败模式的特征是同一命令序列中起点成功、距离较近的终点
失败。实测样本：

```
机器人位置 (5161, 301, 5567)
  fill 5136 100 5536 5144 100 5544     失败
  setblock 5136 100 5536               成功
  setblock 5144 100 5544               失败（与起点相距 8 格）
```

在传送后等待 3 秒再执行相同命令，全部成功。

1.0.3 的等待参数为 120 毫秒，本版本调整为 2000 毫秒。参数调整过程中
验证 1000 毫秒仍会出现丢块，2000 毫秒为实测可稳定工作的下限。

由于客户端无法获取区块加载完成的服务端信号（协议层面不提供该通知），
该参数为固定延时而非条件等待。

### 6.3 常加载区域管理

常加载区域（`tickingarea`）用于在机器人未接近时保持区块活跃。
1.0.3 的实现存在三处问题。

**其一，铺设数量超出服务端限制。** 原实现按 64×64 网格一次性覆盖整个
建筑范围：

```go
for x := minX; x < maxX; x += 64 {
    for z := minZ; z < maxZ; z += 64 {
        cmd := fmt.Sprintf("tickingarea add ...")
```

200×200 的建筑需要 16 个区域，而代码注释中已注明服务端上限为 10 个。
超出部分全部添加失败，对应区块不予加载。

**其二，该指令在当前环境下不可用。** 四种坐标书写方式（绝对坐标、相对坐标、
二维格式、三维格式）均返回 `executeResult=false`，可用的子指令仅
`list` 与 `remove_all`。

**其三，外层调用链缺失。** `opt.TickingArea` 在 1.0.3 中被置为 `false`，
依据是「外层 `runOneJob` 已按任务建立」。该函数仅存在于续导路径，
常规导入流程经由 `importVolume` 直接调用 `importer.Run`，不经过该层。

本版本的调整包括：改为按 64×64 滚动、同一时刻仅保留一个区域；
区域命名固定为 `ncbuild` 并按名称删除（避免清除服务端其他区域）；
检测到添加失败时降级为纯传送模式。

---

## 7. 断点续导

### 7.1 缺陷表现

导入过程被异常终止后重新启动，程序在连接前询问是否继续上次任务，
用户确认后进入服务器，但续导未执行。

### 7.2 成因分析

该缺陷由四处独立问题叠加造成。

**确认状态未被传递。** 启动流程中将用户选择记录于 `pendingResume` 字段，
连接建立后另一处逻辑依据 `autoResume` 标志判断，该标志仅由命令行参数
`-auto-resume` 设置：

```go
if a.pendingResume != nil && !a.autoResume {
    a.pendingResume = nil
}
```

用户确认的结果因此在连接后被清除。

**断点文件未被写入。** `saveCheckpoint` 的调用点位于 `load1.go`。旧算法
仅维护 `import_tiles.json`（片计数器），不写入 `import_checkpoint.json`。
启动流程读取的是后者，因此无法检测到存在未完成任务。

**片进度未同步至断点。** `advanceTileProgress` 仅更新片计数器，
`importCheckpoint` 中的片号保持在任务开始时的值。

**续导时算法选择错误。** `cmdReload1` 在断点未记录算法时默认采用 `load1`：

```go
if algo == "" {
    algo = "load1"
}
```

旧算法不写入算法字段，其断点因此被误判为新算法断点，续导过程使用
无确认模式下发，结果与 6.1 节所述一致。

### 7.3 修正内容

新增 `resumeConfirmed` 字段记录用户确认状态，连接后的判断条件包含该字段。
`runLoadTiled` 在任务开始时写入完整断点，`advanceTileProgress` 在推进
片进度时同步更新断点片号。断点未记录算法时改按 `load` 处理。

修正后的完整流程：

```
异常终止 → 片粒度写入 import_tiles.json 与 import_checkpoint.json
        → 重启后被检测为未完成任务
        → 用户确认 → resumeConfirmed 置位
        → 连接后自动调度 cmdReload1
        → 读取算法字段为 load → 走确认模式
        → 依据片计数从断点处继续
```

---

## 8. 进度显示

终端进度条在 80% 至 90% 区间停止更新，随后被汇总行覆盖。

进度条的总量取自解析阶段的非空气方块数，而进度增量仅统计实际下发的
方块数。两者在以下情形下不相等：依附型方块分两阶段下发、空气格不计入
下发量、无可放方块的片被整体跳过、被服务端拒绝的命令不计入增量。

修正方式为在任务结束时将进度值置为总量：

```go
defer func() {
    prog.setDone(prog.total)
    prog.stop()
    a.prog = nil
}()
```

修正后进度条可正常到达 100%，百分比反映解析阶段的完整结果。

---

## 9. 空气方块的过滤

Sponge 与 MCEdit 格式的处理流程原本即跳过 `minecraft:air`。
BDX 格式的处理函数 `place` 未做该判断，空气被作为常规方块记入调色板，
增加调色板条目数量与下发命令数量。

本版本在 `place` 入口增加过滤：

```go
if name == "" || name == "minecraft:air" || name == "air" {
    return
}
```

---

## 10. 解析工具

### 10.1 支持格式

`check` 工具的扫描范围收敛为四种格式，与导入链路保持一致：
`.schematic`、`.schem`、`.bdx`、`.mcworld`。`mcstructure`、`litematic`、
`nbt` 三种格式从扫描列表移除。

### 10.2 单文件并行化

原实现对每个文件采用单线程处理。本版本在单个文件内部引入并行，
线程数为 CPU 核心数（上限 8）。

MCEdit 格式的方块数据为定长字节数组，按 1 MB 分块，各块交由工作线程
统计非零字节数。为提升比较效率，实现中对每 8 字节先做整体判零。

Sponge 格式的方块数据为变长整数流，不能按固定边界切分。实现方式为
从数据块尾部向前定位最后一个完整变长整数的结束位置，该位置之前的部分
交由工作线程处理，剩余字节保留至下一块开头。

实测结果：

| 文件 | 规模 | 优化前 | 优化后 |
|---|---|---|---|
| 战区.schematic | 120 MB / 4100 万方块 | 287 ms | 51 ms |
| 幻想！东方乌托邦.schematic | 40 MB / 4 亿方块 | — | 900 ms |
| 全库 2630 个文件 | — | 16.5 s | 10.4 s |

### 10.3 错误诊断

原实现将非建筑文件统一报告为「NBT 解析失败」。全库扫描中 25 个文件报出
该错误，表面上指向解析器缺陷，实际原因为文件并非建筑数据。

本版本增加了文件类型识别，可区分 HTML 网页（下载过程中保存的错误页）、
纯文本、ZIP 存档、无放置指令的 BDX、以及 ACME 的 MCAC 格式。

修正过程中发现一处实现缺陷：文件头读取缓冲区长度为 8 字节，
而 HTML 类型判断的条件为 `n >= 9`，该条件恒不成立，判断逻辑从未执行。
缓冲区长度调整为 16 字节后生效。

### 10.4 全库扫描结果

```
文件总数：  2630
成功：      2581
失败：      49
累计方块：  82.9 亿
耗时：      约 11 秒
```

49 个失败样本的性质分布：

```
HTML 网页          22 个    下载过程产生的错误页
ZIP 存档改名        5 个    文件头为 PK，实为存档
中文文本            2 个    内容为普通文本
BDX 无放置指令      2 个    文件有效但无方块数据
纯文本日志          1 个    内容为时间戳等文本
文件名缺范围        1 个    命名格式不符
文件损坏           16 个    gzip 流损坏、brotli 解压失败、字节被替换等
```

上述失败均源于文件本身，不涉及解析器逻辑。

---

## 11. 启动界面

### 11.1 现状

1.0.3 的启动横幅是一个简单方框，只有版本号和一句平台描述：

```
+----------------------------------------------+
| nc 1.0.1 beta3 · 我的世界机器人客户端         |
| 网易中国版 · 租赁服 · 建筑导入/导出          |
+----------------------------------------------+
```

信息量偏少。排查「跑的是不是最新版」「`NC_LOAD_FAST` 有没有设错」这类问题时，
要么去翻环境变量，要么得先跑一次 `-v`。

### 11.2 实现

本版本参照 neomega 启动器的布局重做了横幅，结构分四部分。

**块字符大标题**：用 U+2588 等块字符拼出「NC」，6 行 × 18 列。

**双线外框**：U+2554 等制表符，内宽 66 格。加上两侧边框和 2 格缩进共 70 列，
80 列终端正好放得下，不会折行。

**框内三行副标题**：版本号、平台描述、支持的格式。

**框外元信息**：以 `> ` 开头，三行：

```
> build   2026-12-13T21:02:32+08:00
> target  go1.27.4 · windows/amd64
> var     legacy[yes] fast[no] faillog[no] netlog[no] keep[no]
```

`build` 来自编译期注入的 `main.BuildTime`（详见 16.1）。`var` 行直接反映环境变量的
当前状态，和 neomega 的 `var` 行是同一个用意：出问题时先看这一行。

### 11.3 对齐处理

中文字符在终端占 2 列，块字符和制表符占 1 列。对齐用现成的 `displayWidth` 计算：

```go
pad := bannerWidth - 2 - displayWidth(text)
```

减 2 是因为前缀 `║ ` 和后缀 ` ║` 各占 2 列。初版写成 `- 1`，右边框偏了 1 格；
写了个小脚本逐行量宽度（应为 70）才发现。

### 11.4 降级策略

窄终端（宽度 < 76 列）或非 TTY（管道喂输入时）打一行简版：

```
nc 1.0.1 beta4 · 我的世界机器人客户端
  build 2026-12-13T21:02:32+08:00 · linux/amd64
```

`NC_BANNER=full` / `NC_BANNER=short` 可强制指定，排查对齐问题或截图时用。

### 11.5 实际输出

```
╔══════════════════════════════════════════════════════════════════╗
║ ███╗   ██╗ ██████╗                                               ║
║ ████╗  ██║██╔════╝                                               ║
║ ██╔██╗ ██║██║                                                    ║
║ ██║╚██╗██║██║                                                    ║
║ ██║ ╚████║╚██████╗                                               ║
║ ╚═╝  ╚═══╝ ╚═════╝                                               ║
╠══════════════════════════════════════════════════════════════════╣
║ nc 1.0.1 beta4 · 我的世界机器人客户端                            ║
║ 网易中国版 · 租赁服 · 建筑导入 / 导出                            ║
║ BDX / SCHEM / SCHEMATIC / MCWORLD  ->  MCWORLD                   ║
╚══════════════════════════════════════════════════════════════════╝

> build   2026-12-13T21:02:32+08:00
> target  go1.27.4 · windows/amd64
> var     legacy[yes] fast[no] faillog[no] netlog[no] keep[no]
```

实现在 `cmd/a/banner.go`，约 130 行，不依赖第三方库。

---

## 12. 实测数据

### 11.1 完整流程验证

测试样本 `treehouseschematic.schematic`，规格 33×35×36，3163 方块。

| 指标 | 1.0.1 beta3 | 1.0.1 beta4 |
|---|---|---|
| 命令回执 | 964 条 | 954 条 |
| 命令失败 | 818 条 | 4 条 |
| 失败率 | 84.9% | 0.4% |
| 导出验证 | 未取得有效样本 | 3120 方块 / 63 种 |
| 落地率 | — | 98.6% |

剩余 4 条失败均为 `wooden_door` 携带状态的情况。该类方块占两格高度，
依赖下方方块支撑，具体成因待进一步分析。

### 11.2 各格式验证

| 格式 | 样本 | 源方块数 | 说明 |
|---|---|---|---|
| `.schem` | 中世纪岛屿 | 248769 | 修正前导入 0 方块 |
| `.bdx`（117） | 古风主城小羊老九门 | 343729 | 完整流程可执行 |
| `.bdx`（118） | 地皮模板 | 7743 | 映射表不兼容，明确拒绝 |
| `.mcworld` | 指令区 | 21385 | 待进一步验证 |
| `.schematic` | 器生 | 35649 | 测试位置存在其他建筑，数据受污染 |

### 11.3 全库解析

```
2630 个文件，2581 成功，49 失败
失败样本均为文件本身问题（见 10.4 节）
```

---

## 13. 环境变量

本版本新增或调整的配置项：

| 变量 | 默认值 | 说明 |
|---|---|---|
| `NC_LOG_FAIL` | 空 | 失败命令写入指定文件 |
| `NC_LOAD_FAST` | 空 | 启用无确认模式下发 |
| `NC_TP_SETTLE_MS` | 2000 | 传送后等待时间（毫秒） |
| `NC_LOAD1_TILE` | 64 | 无确认模式的片边长 |
| `NC_LOAD1_TP_SETTLE_MS` | 2000 | 无确认模式的等待时间 |
| `NC_LEGACY_KEEP` | 空 | 保留未映射的占位符 |
| `NC_BDX_POOL_FALLBACK` | 空 | 允许非 117 运行时池 |

---

## 14. 已知限制

**导入速度受等待时间约束。** 每个任务执行一次传送并等待 2 秒，
4.5 万方块的建筑约需 4 分钟，34 万方块约需 30 分钟以上。
该参数低于 1000 毫秒时出现丢块。

**依附型方块部分缺失。** 无支撑的火把、藤蔓、脚手架在放置后会消失。
3163 方块的样本中缺失 43 个，占比 1.4%。

**`wooden_door` 携带状态时仍失败。** 样本中出现 4 条，成因待查。

**`poolId` 118 的 BDX 文件无法导入。** 涉及 7 个文件，本程序只带 117 的映射表。

**远程区块加载依靠传送实现。** 每个任务传送一次并等待区块加载。

**新增方块无法解析。** 内嵌映射表基于 1.19，1.20 与 1.21 新增的方块
（`copper_bulb`、`crafter`、`trial_spawner` 等）无对应运行时 ID。
现有样本多为 1.18 及更早版本导出，不包含此类方块。

---

## 15. 产物与验证

```
nc-windows-amd64.exe          25.27 MB
nc-linux-amd64                24.93 MB
nc-linux-arm64                24.13 MB
check-nc-windows-amd64.exe     6.39 MB
check-nc-linux-amd64           6.21 MB
check-nc-linux-arm64           5.88 MB
nc-source-beta4.tar.gz         4.88 MB
sha256.txt                      0 KB
```

构建与测试结果如下：

```
go build ./...      通过
go test ./...       12 个包全部通过
三平台交叉编译       通过
nc --version        输出 nc 1.0.1 beta4
```

---

## 16. 升级说明

### 15.1 行为变化

**导入速度下降。** 逐条确认模式与 2 秒等待的代价，以换取数据完整性。

**方块名称变更。** 导入导出使用的名称现为 1.21.130 体系。如存在外部脚本
或手工映射表，需同步调整。

**断点续导生效。** 1.0.3 中用户确认后不执行的问题已修正。

### 15.2 建议验证顺序

首次使用建议以 5 万方块以内的文件验证，确认方块名称、朝向、颜色
三项无误后再处理更大规模的文件。

---

## 17. 测试环境

- 服务端：网易《我的世界》中国版租赁服，编号 50023649，服务端版本 1.21.130
- 客户端平台：Windows amd64
- 交叉编译目标：Linux amd64、Linux arm64
- 单元测试：`go test ./...`，12 个包

---

## 致谢

本版本的部分工作建立在他人的开源成果之上，在此说明来源。

**neomega**（作者 2401PT@CMA、Liliya233(Gu.G)、awaqwqa(Rou.W)、RainyHallways，
与 [LNSSPsd/PhoenixBuilder](https://github.com/LNSSPsd/PhoenixBuilder) 同源）的启动界面
提供了一个清晰的思路：把「版本、构建环境、运行开关」放在同一屏，用户不用翻文档
就知道自己在跑什么。

nc 的启动横幅在**信息组织方式**上借鉴了这个布局——块字符大标题、双线外框、
以 `> ` 开头的元信息行、`var` 开关行。代码是独立实现，没有复用其源码，
字体字形、配色、`var` 行的具体内容都不同。

如果 neomega 的维护者认为这种借鉴方式不妥，可以在仓库提 issue，会调整。

**[PhoenixBuilder](https://github.com/LNSSPsd/PhoenixBuilder)**：nc 的 NEMC 运行时 ID
映射表、BDX 格式解析、状态名转换逻辑源自它的 `blockmapping_nemc_2_5_15_mc_1_19`
映射数据与 `block_names.py`。1.0.4 的方块名对齐工作（见第 2 节）正是以这批数据为起点。

**[pmmp/BedrockData](https://github.com/pmmp/BedrockData)**：提供 `block_properties_table.json`
（1356 个方块名）和 `canonical_block_states.nbt`（每个运行时 ID 的完整状态）。
本版本用它作为方块名与状态的校验基准。没有这份数据，71 个改名只能靠手工试错。

**[gophertunnel](https://github.com/Sandertv/gophertunnel)**：nc 的 Bedrock 协议实现基础，
登录链、包编解码、RakNet 连接都建立在这套库上。

# nc 1.0.1 beta3 更新说明

## 一、相对正式版的改动

## 概览

- 变更文件：20 个；新增/删除：13 处
- 版本号：`nc 1.0.1 beta3`（启动横幅 / `--version`）

## 主要改动

### 一、导入可靠性（load1 / reload1 / load）
- reload1 复用首次解析结果，解析只做一次；断点保留到 NBT+自检成功后才清
- 片进度只前进不后退（自检补导不会把进度改小）
- 机器人位置回退上限 16 片（`NC_RELOAD_BOT_MAX_BACK`），且不写回片计数器
- stop 在解析/退避/重连阶段尽快生效；自动续导需显式 `-auto-resume`
- 自动续导与旧任务退出竞态修复（失败保留标记，下轮重试）

### 二、内存与解析
- .schematic 流式解析：解压到临时文件后按片读取，内存不随文件增长
- 10 片窗口预取：剩 2 片时补 10 片；load1/reload1/load 线路共用
- 大文件 Stat 抽样统计（>32MB），启动不再全量扫描
- 解析进度条：解压阶段按 gzip ISIZE 显示，单行不刷屏

### 三、终端输出
- 所有进度统一单行（uibar 仲裁、100ms 节流、按终端宽度截断）
- 去掉每 25 片心跳行；非 TTY 不打印进度

### 四、游戏内初始化
- 移除全部 OP 检测/等待/播报/常驻监控
- 保留 `gamerule sendcommandfeedback false` + `gamemode 1`
- gamerule 常驻：导入/导出不再切换；仅 REPL `/命令` 需回执时临时打开

### 五、清理与兼容
- 自检临时目录、导出临时文件任务结束即删
- 相对路径保存断点/片进度（Linux/Termux/Windows 可迁移）
- 三平台产物；Windows 控制台 UTF-8/VT 支持；CA 证书内置、嵌入资源修复

## 已知限制
- 告示牌文字、容器物品附魔/改名暂不支持
- Sponge .schem 仍全量解析（MCEdit .schematic 才流式）

## 测试环境

- 已实测：Termux / Android arm64（导入、stop、reload1、导出、自检、清理）
- 已交叉编译：Linux amd64、Windows amd64（手机环境无法运行这两个平台，未做运行实测）
- 单元测试：`go build/vet/test ./...` 全过（含流式解析与全量解析一致性、续导判定、进度行宽度等）

## 正式版测试中触发的问题与修复

| # | 触发方式 | 问题 | 修复 |
|---|---|---|---|
| 1 | 导入中 `stop` | 旧 load 每条命令重试 10 次，约 40 分钟才停 | 包装层识别取消，`stop` 立即结束 |
| 2 | `stop` 后重新 `reload1` | 片计数器/断点可能被写小或丢进度 | 进度只前进；断点保留到 NBT+自检成功后才清 |
| 3 | 解析阶段按 `stop` | 解析完仍铺常加载区、再解析一遍 | 解析后、铺区前检查取消，直接退出 |
| 4 | 断线重连中按 `stop` | 重连退避 0/5/10/20/30s 全等一遍 | 退避循环内响应取消，立即返回 |
| 5 | 自动续导时旧任务未完全退出 | `beginTask` 失败，续导丢失 | `startImport` 返回是否启动，失败保留标记下轮重试 |
| 6 | 导入完成后 NBT/自检阶段掉线 | 断点已清，重试从第 1 片整份重导 | 断点保留到 NBT+自检成功后才清 |
| 7 | 自检补导个别片 | 直接 saveTileProgress 把总进度改小 | `advanceTileProgress` 只前进不后退；补导判断先于进度判断 |
| 8 | 重连后 `reload1` | 机器人位置异常导致从很靠前重导 | 回退上限 16 片（`NC_RELOAD_BOT_MAX_BACK`），且不写回计数器 |
| 9 | 启动时存在断点 | 一进服自动续导，误触导入 | 默认只提示，需 `reload1`；自动续导用 `-auto-resume` |
| 10 | 解析大文件 | 解析时无进度，以为卡死 | `ParseProgress` 钩子 + 单行进度条 |
| 11 | 手机窄终端 | 进度行超宽折行，`\r` 失效导致刷屏 | 读取终端宽度 + `uiFit` 截断 + 进度条自适应 |
| 12 | 每 25 片心跳 | 周期性多出一行打断进度条 | 去掉终端心跳，只写日志文件 |
| 13 | 2.4GB `.schematic` | 整份 Blocks 进内存，内存暴涨 | 流式解析：解压到临时文件按片读 |
| 14 | 调度后迟迟不出方块 | 启动前全量统计非空气块数扫 2.4GB | >32MB 文件抽样统计 |
| 15 | 逐片现场读盘速度慢 | 每片都读盘，无预取 | 10 片窗口预取，剩 2 片补 10 片 |
| 16 | `reload1` | 同一文件解析两遍，出现两次解析进度 | 复用首次解析结果，只解析一次 |
| 17 | 相对路径断点 | 存了绝对路径，跨平台不可用 | 断点/片进度保存 Clean 后的原始路径 |
| 18 | 服务端限流 | 连续登录握手超时 | 失败退避重试；提示静默 10–20 分钟 |
| 19 | 导出/导入 gamerule 切换 | 结束后状态不一致、被当成限流 | gamerule 常驻，仅 `/命令` 需回执时临时切换 |
| 20 | OP 检测 | 进服等 OP、游戏内喊话、播报刷屏 | 移除 OP 检测/播报/监控，保留 gamerule+gamemode |

### 六、test 回归流程（四格式）
- 样例编进二进制：`.mcworld / .bdx / .schematic / .schem` 四份放在 `cmd/a/testdata/`，`go:embed` 嵌入（约 +12MB）
- 流程：逐份导入（落点自动排开）→ 每份导入完单独导出并检查文件非空 → 全部导完合并导出整片区域 → 逐格校验导出文件 → 输出 ok/缺失/多出/不同
- `test <x y z>` 坐标可直接给；`test schematic|schem|bdx|mcworld` 只测单种
- 修复：`test` 曾被包两层后台导致坐标提示被 REPL 抢输入；改为同步问坐标后再起后台任务
- 修复：只给绝对坐标时不再误报「还没记录过位置」

## 二、beta 版本之间的更新

## 二、beta 版本之间的更新

### 1.0.1 beta3（相对 1.0.1 beta2）
- 登录过程可观测与提速（同 1.0.3）：
  - 「获取登录链」拆成逐步耗时输出：绑定 link 会话、authentication-v2（含 HTTP 码）、请求进服地址、解析登录链身份、连接服务器（握手）
  - link 节点列表增加缓存与预取（3 分钟有效），和取地址并发，少等一次 HTTP RTT
  - auth2 失败重试间隔 2s → 800ms

- 进服提速：
  - 「换链（Chain）」与「取服务器地址（EnterServer）」改为并发请求，省掉一次串行 RTT
  - `GameStart` 上报改为后台异步，不再阻塞进服
- 版本号：`nc 1.0.1 beta3`；仓库 About 由 CI 按 `VERSION.txt` 自动同步


### 1.0.1 beta2（相对 1.0.1 beta1）
- `test` 重做：支持 `.mcworld / .bdx / .schematic / .schem` 四格式回归
  - 四份样例编进二进制（约 +12MB），不再依赖外部 assets 目录
  - 流程改为：逐份导入 → 每份单独导出并检查非空 → 全部导完合并导出 → 逐格校验
  - `test <x y z>` 可直接给坐标；`test schematic|schem|bdx|mcworld` 只测单种
  - 修复 `test` 被包两层后台、坐标被 REPL 抢输入的问题
  - 只给绝对坐标时不再误报「还没记录过位置」
- 内存/解析：`.schematic` 流式解析 + 10 片窗口预取（剩 2 片补 10 片）
- 导入可靠性：断点保留到 NBT+自检成功后才清；片进度只前进；`stop` 在解析/重连阶段尽快生效
- 终端：去掉每 25 片心跳行，全程单行进度
- 安装：`install.sh` 指向 beta 仓库；升级后无条件删除 `nc.bak` 等旧备份；不再生成备份
- 版本：启动横幅与 `--version` 统一 `nc 1.0.1 beta2`
- CI：新增 build-test（Linux/Windows）与 About 描述自动同步

### 1.0.1 beta1（beta 线首个版本）
- 基于正式版代码，修复导入/续导/终端显示的一批问题：
  - `reload1` 复用首次解析结果、断点续跑、机器人位置回退上限 16 片
  - 流式解析（临时文件按片读）、进度条单行防刷屏、按终端宽度截断
  - 移除 OP 检测/播报/常驻监控；保留 gamerule + gamemode 初始化
  - gamerule 常驻：导入/导出不再切换，仅 REPL `/命令` 需回执时临时打开
  - 相对路径保存断点；临时文件任务结束即删
  - 修复自动续导、stop 与重连竞态、自检临时目录泄漏等问题