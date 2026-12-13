# nc 1.0.4 beta4 更新说明

## 概览

- 版本号：`nc 1.0.4 beta4`（启动横幅 / `--version`）
- 基线：`nc 1.0.3 beta`
- 主线：**修导入链路上的方块落地问题**

一句话结果：同一份 3163 块的 .schematic，
`回执 964 / 失败 818`（beta3）→ `回执 954 / 失败 4`（beta4），
导出验证落地 3120 块 / 63 种（98.6%）。

## 主要改动

### 一、方块名全部对齐 1.21.130

- 内嵌 runtimeId 表来自 NEMC 2.5.15 / MC 1.19，出口统一转成 1.21.130 的叫法
- 拿 719 个内嵌表名字跟 Bedrock 1.26.30 的 `block_properties_table.json`（1356 个）逐个比对，
  找出 71 个对不上的，逐个定名并校验
- 注意 Bedrock 的改名不是一刀切：`grass → short_grass`，但 `web` / `noteblock` 一直没改
- `legacy.go` 手写表修了 8 条本身就错的（`bricks`→`brick_block`、`cobweb`→`web` 等）
- 台阶系列：Bedrock 里 stone 台阶叫 `smooth_stone_slab`，不是 `stone_slab`
- 床和旗帜不按颜色拆名（Bedrock 只有一种 `bed` / `standing_banner`）
- **校验：0~255 id × 0~15 data = 4096 个组合，4048 个有名字，0 个不在基准里**

### 二、Java 状态名转换（.schem）

`.schem` 是 Java 世界导出的，状态字段 Bedrock 完全不认。新增 `internal/blockmap/javastates.go`：

- `half=top` → `upside_down_bit=true`
- `facing=east`（楼梯）→ `weirdo_direction=0`
- `shape=*` → 删除（靠相邻方块自动算）
- `type=bottom`（台阶）→ `top_slot_bit=false`
- `axis=y`（原木）→ `pillar_axis=y`
- `waterlogged` / `distance` / `snowy` / `lit` → 删除
- `open` / `powered` / `persistent` → `open_bit` / `powered_bit` / `persistent_bit`
- `layers`（雪）→ `height`
- 白名单之外一律丢弃（带上去 `setblock` 会直接失败）

### 三、.schematic 的 data 解码

- 原来只有 150 条 `id:data` 映射，实测 188 个文件里出现 **1012 种组合**
- 新增 `legacy_ids.go`（224 个 id 的完整表）+ `legacy_auto.go`（data 规则）
- 颜色类按 data 拆（羊毛/玻璃/粘土/混凝土/地毯/carpet）
- 楼梯 `data&3` 朝向、`data&4` 上半
- 台阶/双台阶 `data&7` 材质、`data&8` 上半
- 原木 `data&3` 树种、`data&12` 轴向
- 告示牌 `data&15` 朝向；活板门/门/栅栏门 `data&3` 方向、`data&4` 开
- 未映射的 id（PE/网易扩展 id）默认当空气跳过，`NC_LEGACY_KEEP=1` 可保留占位符

### 四、BDX 的 runtimeId 状态还原

- 原来只用 `NEMCToName[id]` 取名字，状态全丢
- 新增 `BlockByNEMCRuntimeID`：`NEMCRidToMCRid → RIDToMCBlock[].Properties`
- 8230 个 runtimeId 可查，其中 7843 个带状态
- 楼梯朝向、活板门开关、墙连接形状、告示牌朝向都能还原
- poolId 118 明确拒绝（试过借 117 的表会导错方块，自检报「不同 1663」）

### 五、导入链路的三个致命问题

**5.1 `load` 默认走盲发算法**

`load1` 关掉 `sendcommandfeedback` 盲发，服务端丢弃时完全察觉不到：

```
同一份 45375 块
  load1（盲发）    7140 块/秒   导出 0 块
  旧算法（等回执）  224 块/秒   导出 31798 块 / 63 种
```

现在默认走旧算法，盲发改成 `NC_LOAD_FAST=1` 显式开启。

**5.2 tp 后等太短，整条 fill 被吞**

这是失败率 86% 的真凶。跨区块时服务端把没加载的部分判为「目标不存在」，整条 fill 一起失败。

```
bot 在 (5161,301,5567)，马上发：
  fill 5136 100 5536 → 5144 100 5544      ✗
  setblock 5136 100 5536                  ✓
  setblock 5144 100 5544                  ✗   ← 只差 8 格
```

`TeleportSettle`：120ms → **2000ms**（低于 1000ms 会开始丢方块，实测阈值）。

**5.3 常加载区铺满整栋建筑**

原来按 64×64 网格一次铺满，200×200 的建筑就是 16 个，而服务端上限只有 10 个。
改成按 64×64 滚动、同一时间只留 1 个。

另外实测这台服的 `tickingarea` 只支持 `list` / `remove_all`，`add` 一律失败
（四种坐标写法都试过），检测到就自动降级为纯 tp。

### 六、断点续导

- 新增 `resumeConfirmed`：启动时答 y 现在能真正续导（以前被 `main.go` 清掉）
- 旧算法也写 `importCheckpoint`（以前只写 `import_tiles.json`，重开时读不到断点）
- `advanceTileProgress` 同步更新 checkpoint 片号
- `reload1` 算法兜底改对（断点没记 Algo = 旧算法写的，以前兜底成 load1）

### 七、进度条与空气

- 进度条收尾顶到 `total`，不再卡在 80~90%
- BDX 也跳过 `minecraft:air`（以前会记进调色板）

### 八、解析器工具（check）

- 支持格式收敛到四种：`.schematic` / `.schem` / `.bdx` / `.mcworld`
- 单文件内部并行计数：MCEdit 的 `Blocks` 按 1MB 切块、Sponge 的 varint 按边界切
  - 实测：`战区.schematic`（120 MB，4100 万方块）287ms → **51ms**
  - 全库 2630 个文件约 11 秒
- 错误分类：能认出 HTML 网页、纯文本、ZIP 改名、空 BDX、ACME 的 MCAC
- 修了一个自己的 bug：`sniff` 只读 8 字节但判断 `n >= 9`，HTML 检测等于没执行

### 九、新增诊断开关

```
NC_LOG_FAIL=<文件>          失败命令落盘（定位「失败 N 条」是哪几条的关键）
NC_LOAD_FAST=1              用盲发快算法（默认关）
NC_TP_SETTLE_MS=2000        tp 后等待时间
NC_LEGACY_KEEP=1            保留未映射的 legacy:id:data 占位符
NC_BDX_POOL_FALLBACK=1      允许 poolId 非 117 的 BDX（会导错，慎用）
```

## 已知限制

- 导入速度受限于 2 秒等待：4.5 万块约 4 分钟，34 万块要半小时以上
- 依附型方块（没有支撑的火把、藤蔓、脚手架）会掉
- `wooden_door` 带状态仍有 4 条失败
- poolId 118 的 BDX 无法导入（需要 118 的真实映射表）
- 这台服不支持 `tickingarea add`，只能靠 tp

## 实测

```
treehouseschematic.schematic   33x35x36   3163 块
  beta3   回执 964 / 失败 818    失败率 84.9%
  beta4   回执 954 / 失败 4      失败率 0.4%
          导出 3120 块 / 63 种   落地率 98.6%

全库解析：2630 个文件，2581 成功（49 个失败全是文件本身的问题）
```

---
# nc 1.0.3 beta 更新说明

## 一、相对正式版的改动

## 概览

- 变更文件：20 个；新增/删除：13 处
- 版本号：`nc 1.0.3 beta`（启动横幅 / `--version`）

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

### 1.0.3 beta（相对 1.0.2 beta）
- 登录过程可观测与提速（同 1.0.3）：
  - 「获取登录链」拆成逐步耗时输出：绑定 link 会话、authentication-v2（含 HTTP 码）、请求进服地址、解析登录链身份、连接服务器（握手）
  - link 节点列表增加缓存与预取（3 分钟有效），和取地址并发，少等一次 HTTP RTT
  - auth2 失败重试间隔 2s → 800ms

- 进服提速：
  - 「换链（Chain）」与「取服务器地址（EnterServer）」改为并发请求，省掉一次串行 RTT
  - `GameStart` 上报改为后台异步，不再阻塞进服
- 版本号：`nc 1.0.3 beta`；仓库 About 由 CI 按 `VERSION.txt` 自动同步


### 1.0.2 beta（相对 1.0.1 beta）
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
- 版本：启动横幅与 `--version` 统一 `nc 1.0.2 beta`
- CI：新增 build-test（Linux/Windows）与 About 描述自动同步

### 1.0.1 beta（beta 线首个版本）
- 基于正式版代码，修复导入/续导/终端显示的一批问题：
  - `reload1` 复用首次解析结果、断点续跑、机器人位置回退上限 16 片
  - 流式解析（临时文件按片读）、进度条单行防刷屏、按终端宽度截断
  - 移除 OP 检测/播报/常驻监控；保留 gamerule + gamemode 初始化
  - gamerule 常驻：导入/导出不再切换，仅 REPL `/命令` 需回执时临时打开
  - 相对路径保存断点；临时文件任务结束即删
  - 修复自动续导、stop 与重连竞态、自检临时目录泄漏等问题

