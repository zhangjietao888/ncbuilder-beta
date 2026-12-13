# nc 1.0.4 beta4 更新报告

发布日期：2026-12-13
基线版本：1.0.3 beta（ncbuilder-release，2026-12-06）
上一存档：`nc-存档/v5.6-20261206`

---

## 一句话概括

这一版主要在**修导入**：beta3 时代方块名用的是 1.19 的叫法，装到 1.21.130 的服上一大半名字服务端不认；同时 tp 后等得太短、常加载区铺得太多，导致大量 `fill` 被服务端静默丢弃，
日志报「导入完成 N 块」但世界里几乎什么都没有。修完之后，同一个 3163 块的小建筑从「回执 964 / 失败 818」变成「回执 954 / 失败 4」，导出验证落地 3120 块（98.6%）。

---

## 一、方块名全部对齐 1.21.130

### 问题

beta3 内嵌的 runtimeId 表来自 PhoenixBuilder 的 `blockmapping_nemc_2_5_15_mc_1_19`，
里面记的是 1.19 时代的方块名。服务器早就是 1.21.130 那一代，名字换过一批。
不改名的话解析没问题（名字只是字符串），但 `setblock` / `fill` 发过去服务端不认识，
方块根本不落地。

实测失败样本里最常见的几条：

```
[fail] setblock ... minecraft:bricks      ← 1.21 叫 brick_block
[fail] setblock ... minecraft:cobweb      ← 1.21 叫 web
[fail] setblock ... minecraft:brick_stairs ...
```

### 修法

三层映射，全部经过校验：

**1. 手写表纠错（152 条）**

`internal/building/legacy.go` 里有 8 条名字本身就是 Java 版写法，改成 Bedrock 的：

```
45:0    bricks               → brick_block
67:0    cobblestone_stairs   → stone_stairs
80:0    snow_block           → snow
172:0   terracotta           → hardened_clay
30:0    cobweb               → web
83:0    sugar_cane           → reeds
91:0    jack_o_lantern       → lit_pumpkin
165:0   slime_block          → slime
```

**2. 改名表（`internal/blockmap/rename.go`，67 条）**

数据驱动的结果：拿内嵌表的 719 个方块名跟 Bedrock 1.26.30 的
`block_properties_table.json`（1356 个名字）逐个比对，找出对不上的 71 个，
再给每个定新名字，并校验新名字确实在基准里。

注意 Bedrock 的改名**不是一刀切**——`grass` 改成了 `short_grass`，
但 `web` 和 `noteblock` 一直没改。所以这份表是逐个核对出来的，不能靠规则推。

```
grass      → short_grass        wool        → white_wool
tallgrass  → short_grass        concrete    → white_concrete
deadbush   → dead_bush          carpet      → white_carpet
log        → oak_log            stained_hardened_clay → white_terracotta
leaves     → oak_leaves         glazedTerracotta.*    → *_glazed_terracotta
planks     → oak_planks         seaLantern  → sea_lantern
sapling    → oak_sapling        tripWire    → trip_wire
stonebrick → stone_bricks       beetroots   → beetroot
monster_egg → infested_stone    piston_head → piston_arm_collision
```

外加台阶系列（Bedrock 里 stone 台阶叫 smooth_stone）：

```
stone_slab          → smooth_stone_slab
double_stone_slab   → smooth_stone_double_slab
stone_slab2         → red_sandstone_slab
stone_slab3         → end_stone_brick_slab
stone_slab4         → mossy_stone_brick_slab
```

**3. 台阶 / 石砖 / 石英按状态拆（`internal/blockmap/states.go`，移植自 proloader 的 `block_names.py`）**

老版本把同一个方块的不同外观压成一个名字 + 一个状态字段，新版拆成独立名字。
光换名字是错的，材质信息会丢：

```
stone_block_slab + stone_slab_type=sandstone   → sandstone_slab
double_stone_block_slab + stone_slab_type=quartz → quartz_double_slab
stonebrick + stone_brick_type=mossy            → mossy_stone_bricks
quartz_block + chisel_type=lines               → quartz_pillar
light_block + block_light_level=15             → light_block_15
```

### 校验结果

写了个工具把 **0~255 id × 0~15 data = 4096 个组合**全部跑一遍，逐个对照基准：

```
共 4048 个组合有名字，其中 0 个名字不在基准里 ✓
```

---

## 二、Java 状态名转换（.schem）

`.schem` 是 Java 世界导出的，状态字段是 Java 那套，Bedrock 完全不认。
带上去 `setblock` 直接失败，方块根本不出现。

`internal/blockmap/javastates.go` 做转换，白名单之外一律丢弃：

| Java | Bedrock |
|---|---|
| `half=top`（楼梯） | `upside_down_bit=true` |
| `facing=east`（楼梯） | `weirdo_direction=0` |
| `shape=straight`（楼梯） | 删除（靠相邻方块自动算） |
| `type=bottom`（台阶） | `top_slot_bit=false` |
| `axis=y`（原木） | `pillar_axis=y` |
| `waterlogged` | 删除 |
| `open` / `powered` | `open_bit` / `powered_bit` |
| `persistent` | `persistent_bit` |
| `layers`（雪） | `height` |
| `distance`（树叶） | 删除 |
| `snowy`（草地） | 删除 |
| `lit` | 删除（Bedrock 靠方块名区分） |

---

## 三、.schematic 的 data 解码

老的 `.schematic` 用 `(id, data)` 两字节，data 里编码了颜色/朝向/上下。
beta3 只有 150 条 `id:data` 映射，而实测 188 个文件里出现了 **1012 种组合**。

新增 `internal/building/legacy_ids.go`（224 个 id 的完整表）和 `legacy_auto.go`（data 规则）：

```
羊毛/玻璃/粘土/混凝土/地毯      data = 颜色序号 0~15
楼梯（53/67/108/...）          data&3 = 朝向，data&4 = 上半
台阶（44/126/182/205）         data&7 = 材质，data&8 = 上半
双台阶（43/125/181）           同上，名字加 _double_slab
原木（17/162）                 data&3 = 树种，data&12 = 轴向
告示牌（63/68）                data&15 = 朝向
活板门/门/栅栏门               data&3 = 方向，data&4 = 开
按钮/拉杆                      data&7 = 朝向，data&8 = 按下
火把（50/75/76）               1~5 = 朝向
```

**床和旗帜不按颜色拆名**——Bedrock 里只有一种 `bed` / `standing_banner`，颜色靠状态。
（这一条一开始写错了，实测才发现。）

查不到的 id（PE/网易扩展 id，如 1785、258）默认当空气跳过，
避免占位符发出去报错导致整条命令链断掉。想保留占位符排查：

```
set NC_LEGACY_KEEP=1
```

---

## 四、BDX 的 runtimeId 状态还原

BDX 的 `PlaceRuntimeBlock` 只给一个 runtimeId，状态全编码在里面。
beta3 只用 `NEMCToName[id]` 取名字，状态全丢。

`blockmap` 里其实一直有 `NEMCRidToMCRid` 和 `RIDToMCBlock`（带完整 `Properties`），
只是没人用。新增 `BlockByNEMCRuntimeID`：

```
NEMC runtimeId → NEMCRidToMCRid[id] → RIDToMCBlock[mcRid].Properties
```

```
8230 个 runtimeId 可查，其中 7843 个带状态
```

实测效果（`指令区pro.bdx`，89 项调色板）：

```
minecraft:acacia_trapdoor["direction"=0,"open_bit"=1,"upside_down_bit"=1]
minecraft:dark_oak_stairs["upside_down_bit"=0,"weirdo_direction"=3]
minecraft:darkoak_standing_sign["ground_sign_direction"=10]
minecraft:blackstone_wall["wall_connection_type_east"="none",...]
```

楼梯朝向、活板门开关、墙连接形状、告示牌朝向都还原出来了。

**poolId 118 明确拒绝**：试过让 118 共用 117 的表，实测会导错方块
（自检报「不同 1663」）。现在报错说明原因，确要试可设 `NC_BDX_POOL_FALLBACK=1`。

---

## 五、导入链路的三个致命问题

### 5.1 `load` 默认走盲发算法，丢了你不知道

beta3 的 `load` 内部转发到 `load1`（新算法），而 `load1` 会关掉
`gamerule sendcommandfeedback` 盲发：

```go
e := a.conn.SendCommand(c.Text)
if e != nil { ... }
atomic.AddInt64(&sent, int64(c.Blocks))   // 只代表写 socket 成功
```

服务端大量丢弃时完全察觉不到。实测对比：

```
同一份 45375 块的建筑
  load1（盲发）    7140 块/秒   导出 0 块
  旧算法（等回执）  224 块/秒   导出 31798 块 / 63 种
```

**现在默认走旧算法（逐条等回执）**，要快要盲发时显式开：

```
set NC_LOAD_FAST=1
```

### 5.2 tp 后等太短，整条 fill 被吞

这是失败率高达 86% 的真凶。手动对比：

```
bot 在 (5161, 301, 5567)，马上发：
  fill 5136 100 5536 → 5144 100 5544      ✗ 失败
  setblock 5136 100 5536                  ✓ 成功
  setblock 5144 100 5544                  ✗ 失败   ← 只差 8 格
```

tp 过去等 3 秒再发同样的命令，**全成功**。
原因是跨区块时服务端把没加载的那部分判为「目标不存在」，**整条 fill 一起失败**。

等待时间一路调：

```
beta3   120ms
beta4   2000ms   ← 实测低于 1 秒会开始丢方块
```

### 5.3 常加载区铺满整栋建筑

```go
// beta3 的写法
for x := minX; x < maxX; x += 64 {
    for z := minZ; z < maxZ; z += 64 {
        "tickingarea add ..."
```

一个 200×200 的建筑是 4×4 = **16 个**，而代码注释里自己都写着「上限 10 个」。
超出上限的全部 `add` 失败、那片区块不加载、`fill` 被吞。

**改成按 64×64 滚动，同一时间只留 1 个**，进新格子前先删上一个。
删除用 `tickingarea remove ncbuild`（按名字），不用 `remove_all`——免得把服里别人建的也清了。

**另外实测这台服的 `tickingarea` 只支持 `list` 和 `remove_all`，`add` 一律失败**
（四种坐标写法都试过：绝对/相对/2D/3D）。检测到这种情况会自动降级，纯靠 tp 让区块加载。

---

## 六、断点续导修好了

### 问题

上次导入被异常关闭 → 重开程序 → 启动时问「是否继续这个任务」→ 答 y → **正常进服但什么都没发生**。

有两个地方同时管 `pendingResume`，逻辑打架：

```go
// startup.go：用户选 y
a.pendingResume = cp

// main.go：连上后
if a.pendingResume != nil && !a.autoResume {
    fmt.Println("检测到上次未完成的导入任务...")
    a.pendingResume = nil          // ← 刚设上就被清掉了
}
```

### 修法（四处）

**1. 新增 `resumeConfirmed`** 记录「用户这一次明确答了 y」，`main.go` 的判断也认它。

**2. 旧算法也写 checkpoint**（以前只写 `import_tiles.json`，不写 `import_checkpoint.json`，
所以重开时 `startup.go` 读不到断点，连「是否继续」都不问）。

**3. `advanceTileProgress` 同步更新 checkpoint** 的片号。

**4. `reload1` 的算法兜底改对**：

```go
if algo == "" {
    algo = "load"     // 断点没记 Algo = 旧算法写的，以前兜底成 load1
}
```

---

## 七、进度条卡在 89%

进度条的 `total` 是「解析出的非空气方块数」，而 `advance()` 只统计真正发出去的格数。
两者天然不等（依附型方块分阶段、空气格不计、有些片整片跳过），所以永远到不了 100%。

收尾时顶到 `total`，百分比才反映实际情况。

---

## 八、跳过空气

`.schem` / `.schematic` 本来就跳过。**BDX 之前没跳**——`place("minecraft:air")`
会被当成方块记录下来，调色板变脏、命令数变多。现在跳过。

---

## 九、解析器工具（check）

### 支持格式收敛到四种

```
.schematic   MCEdit Alpha
.schem        Sponge v2/v3
.bdx          BDump v3/v4
.mcworld      网易存档
```

`.mcstructure` / `.litematic` / `.nbt` 不在导入链路上，不再扫。

### 单文件内部并行

**MCEdit 的 `Blocks`**（定长字节数组）：按 1 MB 切块，8 个 worker 并行数非零。

**Sponge 的 `BlockData`**（varint 流）：从块尾部往回找完整 varint 边界，
边界之前的整段丢给 worker，剩下的留给下一块。

实测：

```
战区.schematic（120 MB，4100 万方块）    287ms → 51ms    快 5.6 倍
幻想！东方乌托邦（40 MB，4 亿方块）                     900ms
全库 2630 个文件                                      约 11 秒
```

### 错误分类

以前 25 个文件报「NBT 解析失败: unknown tag '60'」，看着像解析器 bug。
实际是对着 22 个 HTML 网页（下载时保存成了错误页）。
现在能识别：

```
文件是 HTML 网页（开头 <!DOCTYPE）
文件是纯文本（开头 "20:47 2023/7/18"）
文件头是 ZIP（PK\0x03\0x04），但扩展名不是 .mcworld
BDX 里没有任何放置指令（文件有效，但没往世界里放方块）
文件是 ACME 的 MCAC 格式
```

**过程中还发现一个自己写的 bug**：`sniff` 只读了 8 字节，但 HTML 检测判断的是
`n >= 9`，那个条件永远不成立，检测代码等于没执行。

---

## 十、实测结果

### 小建筑完整流程（3163 块）

```
treehouseschematic.schematic   33x35x36
  导入完成，用时 73.4 秒，回执 954 条 / 失败 4 条
  导出：3120 块 / 63 种
```

失败率 **0.4%**，落地率 **98.6%**。
剩下 4 条是 `wooden_door` 带状态失败（门是两格高、依赖下方支撑）。

对比 beta3 同一份文件：

```
回执 964 / 失败 818     ← 失败率 84.9%
```

### 全库解析

```
2630 个文件，约 11 秒
成功 2581
失败 49（全是文件本身的问题：22 个 HTML、5 个 ZIP 改名、损坏的 gzip、空的 BDX 等）
```

---

## 十一、新增的诊断开关

```
NC_LOG_FAIL=<文件>          失败命令落盘（这次就是靠它才看清哪些命令在失败）
NC_LOG_NET=1                网络层细节
NC_LOAD_FAST=1              用盲发快算法（默认关）
NC_LOAD1_TILE=64            快算法的片边长
NC_LOAD1_TP_SETTLE_MS=2000  快算法每片等区块的时间
NC_TP_SETTLE_MS=2000        旧算法 tp 后等待时间（低于 1000 会丢方块）
NC_LEGACY_KEEP=1            保留未映射的 legacy:id:data 占位符
NC_BDX_POOL_FALLBACK=1      允许 poolId 非 117 的 BDX（会导错，慎用）
```

---

## 十二、已知限制

**1. 导入速度受限于 2 秒等待**

每个任务 tp 一次 + 等 2 秒，4.5 万块约 4 分钟，34 万块要半小时以上。
低于 1 秒会开始丢方块（实测阈值）。

**2. 依附型方块会缺一部分**

没有支撑的火把、藤蔓、脚手架会掉。3163 块里缺 43 块就是这个原因。

**3. `wooden_door` 带状态仍然失败**

4 条，待查。

**4. poolId 118 的 BDX 无法导入**

7 个文件，需要 118 的真实映射表，公开渠道没有。

**5. 这个服不支持 `tickingarea add`**

只能靠 tp，没有其他让远处区块加载的办法。

---

## 十三、产物

```
nc-windows-amd64.exe          25.27 MB
nc-linux-amd64                24.93 MB
nc-linux-arm64                24.13 MB
check-nc-windows-amd64.exe     6.39 MB
check-nc-linux-amd64           6.21 MB
check-nc-linux-arm64           5.88 MB
```

`go test ./...` 12 个包全过。

---

## 十四、升级建议

**从 beta3 升上来的话，导入行为有三处明显变化：**

1. **变慢了**。2 秒等待 + 逐条回执，宁可慢不丢。
2. **方块名变了**。导出/导入用的名字现在是 1.21.130 的叫法。
3. **断点续导现在能用了**。以前选 y 也不动。

**第一次用建议先拿一个 5 万块以内的文件验证**，确认方块名和朝向都对，再上大文件。
