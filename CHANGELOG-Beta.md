# nc 1.0.4 beta4 更新说明

发布日期：2026-12-13
上一版本：1.0.3 beta（2026-12-06）

---

## 版本信息

- 启动横幅与 `--version`：`nc 1.0.4 beta4`
- 安装（Termux / Linux）：

  ```sh
  curl -fsSL https://raw.githubusercontent.com/zhangjietao888/ncbuilder-beta/main/install.sh | bash
  ```

- Windows 产物见下方资产列表。

---

## 这一版解决的问题

1.0.3 beta 的核心毛病是**导入看起来成功、实际方块没落地**。

具体表现：日志打出「导入完成，用时 73 秒，回执 954 条 / 失败 818 条」，
但进游戏看那块地方几乎是空的；导出回来验证，一个方块都没有。

这一版沿着这条线索往下查，找到四层原因，逐层修完：

第一层是**方块名对不上**。内嵌的 runtimeId 表来自 PhoenixBuilder 的 NEMC 2.5.15 / MC 1.19，
里面记的是 1.19 时代的名字。服务器早就是 1.21.130 那一代，一批方块改过名，
`setblock` / `fill` 发过去服务端根本不认，直接 `executeResult=false`。

第二层是**Java 状态名没转换**。`.schem` 是 Java 版世界导出的，状态字段是
`half` / `type` / `waterlogged` / `axis` 那一套，Bedrock 完全没有这些名字。
带上任何一个不认识的状态，整条命令就失败，方块连影子都不会出现。

第三层是**等待时间不够**。即使名字和状态都对，`tp` 过去之后立刻发 `fill`，
跨区块的那部分会被服务端判为「目标不存在」，导致**整条 fill 一起失败**——
包括那些本来能成功的位置。

第四层是**盲发算法**。1.0.3 的 `load` 默认转发到 `load1`，而 `load1` 会关掉
`gamerule sendcommandfeedback` 盲发，服务端丢弃命令时完全察觉不到，
日志里的「完成 N 块」只代表数据写出 socket 成功了。

四层修完之后，同一份 3163 块的建筑：

| | 1.0.3 beta | 1.0.4 beta4 |
|---|---|---|
| 回执 / 失败 | 964 / **818** | 954 / **4** |
| 失败率 | 84.9% | **0.4%** |
| 导出验证 | — | **3120 块 / 63 种（98.6%）** |

---

## 一、方块名全部对齐 1.21.130

### 问题

内嵌的 runtimeId 表 `mapping.gob.brotli` 来自 PhoenixBuilder 的
`blockmapping_nemc_2_5_15_mc_1_19`，记的是 1.19 的方块名。
服务器是 1.21.130，名字换过一批。

不改名的后果：解析完全正常（名字只是个字符串），但 `setblock` / `fill`
发过去服务端不认识，方块不落地。表现就是「导进去一片空白」。

实测失败样本里最常见的几条：

```
[fail] setblock 5149 119 5544 minecraft:bricks
[fail] setblock 5151 113 5549 minecraft:cobweb
[fail] fill 5136 100 5536 5144 100 5544 minecraft:grass_block
```

### 怎么确定正确名字

没有靠猜，是拿数据比出来的：

1. 把内嵌表里的所有方块名导出来，去重后 **719 个**
2. 下载 Bedrock 官方数据（pmmp 的 `BedrockData` 仓库）
   - `block_properties_table.json`（344 KB）：**1356 个方块名**，当作基准
   - `canonical_block_states.nbt`（2.26 MB）：每个 runtimeId 的完整状态
3. 逐个比对：**648 个能在基准里找到，71 个找不到**
4. 给那 71 个逐个定新名字，并校验新名字确实在基准里

**关键发现：Bedrock 的改名不是一刀切。**

```
grass      → short_grass        改了
wool       → white_wool         改了
log        → oak_log            改了
web        → 还是 web           没改
noteblock  → 还是 noteblock     没改
```

所以这份表只能逐个核对，不能靠规则推。第一版我按规则推，把 `web` 推成了
`cobweb`、把 `noteblock` 推成了 `note_block`，实测两个都错。

### 手写表里的 8 条错误

`internal/building/legacy.go` 里有一批名字本身就是 Java 版写法，
跟版本无关，一直就是错的：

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

`bricks` 和 `cobweb` 这两个在失败日志里出现得最多。

### 台阶系列的坑

Bedrock 里「石台阶」不叫 `stone_slab`，叫 **`smooth_stone_slab`**；
对应的双台阶是 `smooth_stone_double_slab`。老名字一个都不认。

```
stone_slab          → smooth_stone_slab
double_stone_slab   → smooth_stone_double_slab
stone_slab2         → red_sandstone_slab
double_stone_slab2  → red_sandstone_double_slab
stone_slab3         → end_stone_brick_slab
stone_slab4         → mossy_stone_brick_slab
```

### 床和旗帜不按颜色拆名

一开始按羊毛的思路，把 `data` 当颜色，生成 `white_bed` / `red_banner` 这种名字。
实测全错——Bedrock 里只有一种 **`bed`** 和 **`standing_banner` / `wall_banner`**，
颜色是状态字段，不在名字里。

### 校验

写了个工具把 **0~255 id × 0~15 data = 4096 个组合**全部跑一遍，
每个都过一遍 `legacyBlockFull`，取出方括号前的名字，对照 1356 个基准名字：

```
共 4048 个组合有名字，其中 0 个名字不在基准里
```

### 改动的文件

```
internal/blockmap/rename.go        新增（改名表 67 条）
internal/blockmap/states.go        新增（台阶/石砖/石英/light_block/门）
internal/blockmap/javastates.go    新增（Java 状态名转换）
internal/blockmap/blockmap.go      加 BlockByNEMCRuntimeID
internal/building/legacy.go        修 8 条
internal/building/legacy_ids.go    新增（224 个 id 的完整表）
internal/building/legacy_auto.go   新增（data 规则）
internal/building/bdstates.go      新增（BDX / Sponge / legacy 的状态入口）
```

---

## 二、Java 状态名转换（.schem）

### 问题

`.schem`（Sponge 格式）是 Java 版世界导出的，调色板长这样：

```
minecraft:acacia_slab[waterlogged=false,type=bottom]
minecraft:acacia_stairs[half=top,waterlogged=false,shape=outer_left,facing=east]
minecraft:anvil[facing=east]
```

Bedrock 一个都不认。带上任何一条，`setblock` 直接失败。

### 转换表

| Java | Bedrock | 说明 |
|---|---|---|
| `half=top` | `upside_down_bit=true` | 楼梯上下 |
| `facing=east`（楼梯） | `weirdo_direction=0` | 楼梯朝向 |
| `shape=straight` | 删除 | Bedrock 靠相邻方块自动算 |
| `type=top/bottom`（台阶） | `top_slot_bit=true/false` | 台阶上下 |
| `axis=y`（原木） | `pillar_axis=y` | 原木轴向 |
| `waterlogged` | 删除 | Bedrock 水是独立方块 |
| `open` | `open_bit` | 活板门/栅栏门 |
| `powered` | `powered_bit` | |
| `persistent` | `persistent_bit` | 树叶 |
| `layers`（雪） | `height` | |
| `distance`（树叶） | 删除 | Bedrock 没有 |
| `snowy`（草地） | 删除 | |
| `lit` | 删除 | Bedrock 靠方块名区分（`lit_furnace`） |

楼梯朝向的映射：Bedrock 的 `weirdo_direction` 是 `0=东 1=西 2=南 3=北`。

### 白名单机制

白名单之外的 key **一律丢弃**。这是有意的——宁可丢掉状态、用默认值放上去，
也不能带着服务端不认识的名字让整条命令失败。

```
带错状态  → setblock 返回 false → 方块完全不出现
丢状态    → 用默认状态放上去   → 朝向可能不对，但轮廓在
```

实测 `Free Spawn.schem` 转换前后：

```
转换前  minecraft:acacia_stairs[half=top,waterlogged=false,shape=outer_left,facing=east]
转换后  minecraft:acacia_stairs["upside_down_bit"=true,"weirdo_direction"=0]
```

---

## 三、.schematic 的 data 解码

### 问题

老的 MCEdit `.schematic` 用 `(id, data)` 两字节描述一个方块。
`internal/building/legacy.go` 只有 **150 条** `id:data` 映射，
而实测 188 个文件里出现了 **1012 种组合**——缺的那 860 多种会落到
`legacy:<id>:<data>` 占位符上，服务端不认，直接报错。

### 按 MC 1.12 的 data 语义生成

新增 `legacy_ids.go`（224 个 id 的完整表）+ `legacy_auto.go`（data 规则）。

**颜色类**（data 就是 0~15 的颜色序号）：

```
羊毛/玻璃/染色粘土/混凝土/混凝土粉末/玻璃板/地毯/carpet
```

颜色顺序：`white orange magenta light_blue yellow lime pink gray
light_gray cyan purple blue brown green red black`。

**楼梯**（`data&3` 朝向、`data&4` 上半）：

```
53 橡木  67 圆石  108 红砖  109 石砖  114 地狱砖  128 沙岩
134 云杉  135 桦木  136 丛林  156 石英  163 橡木  164 深橡
180 红沙岩  203 紫珀
```

**台阶**（`data&7` 材质、`data&8` 上半）：

```
44   石台阶      材质：smooth_stone/sandstone/oak/cobblestone/brick/stone_brick/nether_brick/quartz
126  木台阶      材质：oak/spruce/birch/jungle/acacia/dark_oak
182  红沙岩台阶  材质：red_sandstone/purpur
205  紫珀台阶
43/125/181       对应的双台阶（名字加 _double_slab）
```

**原木**（`data&3` 树种、`data&12` 轴向）：

```
17   0=橡木 1=云杉 2=桦木 3=丛林
162  0=金合欢 1=深橡
轴向：0=y  4=x  8=z
```

**其他**：

```
63   站立告示牌  data&15 = 朝向（ground_sign_direction）
68   墙上告示牌  data = 朝向（2~5）
96   活板门      data&3 方向、data&4 开、data&8 上半
64/71/193~197  门  data&3 方向、data&4 开
107/183~187    栅栏门  同上
77/143         按钮  data&7 朝向、data&8 按下
69             拉杆  data&7 朝向、data&8 通电
50/75/76       火把  1~5 朝向
```

### 未映射的 id

PE / 网易有扩展 id（实测出现过 `1785`、`1812`、`258` 这种），
公开资料里查不到对应方块名。

默认**当空气跳过**：

```go
if IsLegacyPlaceholder(name) {
    if os.Getenv("NC_LEGACY_KEEP") != "" {
        return name        // 保留占位符方便排查
    }
    return ""              // 默认跳过
}
```

理由：占位符发到服务端会直接报错，整条命令链断掉，
结果是一块都放不上。丢几个不认识的方块，总比整栋建筑导不进去好。

---

## 四、BDX 的 runtimeId 状态还原

### 问题

BDX 的 `PlaceRuntimeBlock` / `placeBlockWithRuntimeId` 只给一个 runtimeId，
状态全编码在这个 ID 里。1.0.3 只用 `NEMCToName[id]` 取名字，状态全丢。

后果：楼梯朝向、活板门开关、墙连接形状、告示牌朝向全是默认值。

### 修法

`blockmap` 里其实一直有这两张表，只是没人用：

```go
type MappingIn struct {
    RIDToMCBlock   []*GeneralBlock   // 带完整 Properties
    NEMCRidToMCRid []uint32
    ...
}

type GeneralBlock struct {
    Name       string
    Properties map[string]any   // 状态就在这里
    Version    int32
}
```

新增 `BlockByNEMCRuntimeID`，链条是：

```
NEMC runtimeId → NEMCRidToMCRid[id] → RIDToMCBlock[mcRid].Properties
```

### 覆盖情况

```
8230 个 runtimeId 可查，其中 7843 个带状态
```

### 实测效果

`指令区pro.bdx`（89 项调色板，66 项带状态）：

```
minecraft:acacia_trapdoor["direction"=0,"open_bit"=1,"upside_down_bit"=1]
minecraft:barrel["facing_direction"=1,"open_bit"=0]
minecraft:bell["direction"=3,"toggle_bit"=1]
minecraft:birch_fence_gate["direction"=3,"open_bit"=1]
minecraft:blackstone_wall["wall_connection_type_east"="none",
                          "wall_connection_type_north"="short",
                          "wall_connection_type_south"="tall",
                          "wall_connection_type_west"="short","wall_post_bit"=1]
minecraft:dark_oak_stairs["upside_down_bit"=0,"weirdo_direction"=3]
minecraft:darkoak_standing_sign["ground_sign_direction"=10]
minecraft:cactus["age"=14]
```

### poolId 118 明确拒绝

1.0.3 之前试过让 118 共用 117 的映射表。实测不行：同一份 47x31x32 的 BDX，
自检报「缺失 5921、不同 1663」——大部分方块没放上、放上的也和预期不一样。
而 poolId=117 的文件（338286 块）一次过。

现在默认拒绝，报错里说明原因：

```
BDX 运行时池 poolId=118，本程序只带 117 的映射表
（118 的 ID 编号不同，硬套会导错方块；确要试可设 NC_BDX_POOL_FALLBACK=1）
```

---

## 五、导入链路的三个致命问题

### 5.1 `load` 默认走盲发算法

**现象**：日志报「load1 完成：438575 块」，导出却是 0 个方块。

**根因**：1.0.3 的 `load` 内部转发到 `load1`：

```go
// load 现在默认走 load1 的快路径。
if os.Getenv("NC_LOAD_LEGACY") == "" {
    return a.cmdLoad1(args)
}
```

而 `load1` 为了提速，会关掉 `gamerule sendcommandfeedback` 盲发：

```go
e := a.conn.SendCommand(c.Text)
if e != nil { ... }
atomic.AddInt64(&sent, int64(c.Blocks))   // 只代表写 socket 成功
```

服务端丢弃时完全察觉不到。

**对照实测**（同一份 45375 块的建筑）：

```
load1（盲发）      7140 块/秒    导出 0 块
旧算法（等回执）    224 块/秒    导出 31798 块 / 63 种
```

**修法**：默认值反转。现在 `load` 走旧算法（逐条等回执），
盲发改成 `NC_LOAD_FAST=1` 显式开启。

```go
// 默认走旧算法（逐条等回执）。
// 新算法 load1 会把 gamerule sendcommandfeedback 关掉盲发，实测在这服上
// 服务端大量丢弃而我们完全不知道。
// 所以默认反过来：要快要盲发时显式设 NC_LOAD_FAST=1。
if os.Getenv("NC_LOAD_FAST") != "" {
    return a.cmdLoad1(args)
}
```

### 5.2 tp 后等太短

**现象**：失败率 86%，而且是整片整片地失败。

**根因**：`tp` 过去后立刻发 `fill`，跨区块的那部分服务端还没加载完，
被判为「目标不存在」，**整条 fill 一起失败**——包括起点那些本来能成功的位置。

手动对比：

```
bot 在 (5161, 301, 5567)，马上发：
  fill 5136 100 5536 → 5144 100 5544      ✗ 失败
  setblock 5136 100 5536                  ✓ 成功
  setblock 5144 100 5544                  ✗ 失败   ← 只差 8 格
```

`tp` 过去等 3 秒再发同样的命令，**全成功**。

**修法**：

```
1.0.3      120ms
beta4     2000ms
```

低于 1000ms 会开始丢方块，这是实测出来的阈值。

```go
// tp 后等 2 秒。
//
// 实测 1 秒不够：tp 完立刻 fill，跨区块的那部分会被服务端判为
// 「目标不存在」整条失败（同一批命令里起点成功、8 格外的终点失败）。
// 多等 1 秒，区块下发完，fill 就稳定成功。
opt.TeleportSettle = 2000 * time.Millisecond
```

### 5.3 常加载区铺满整栋建筑

**现象**：日志写「常加载区域：建 0 个 / 删 0 个」，但代码明明写了要建。

**根因有三个，叠在一起**：

**（a）铺得太多**。原写法按 64×64 网格一次铺满整个建筑范围：

```go
for x := minX; x < maxX; x += 64 {
    for z := minZ; z < maxZ; z += 64 {
        cmd := fmt.Sprintf("tickingarea add %d 0 %d %d 200 %d nc%d_%d", ...)
```

一个 200×200 的建筑就是 4×4 = **16 个**，而代码注释里自己都写着
「上限 10 个」。超出上限的全部 `add` 失败、那片区块不加载、`fill` 全被吞。

**（b）这个服根本不支持 `tickingarea add`**。手动测了四种坐标写法
（绝对 / 相对 / 2D / 3D），全部 `executeResult=false`：

```
/tickingarea              → 失败
/tickingarea add ...      → 失败
/tickingarea remove_all   → 成功
```

服务端只放开了 `list` 和 `remove_all`。

**（c）外层那次调用根本没执行**。`opt.TickingArea` 被设成 `false`，
理由是「外层 runOneJob 已经按一个任务一个建」。但 `runOneJob` 只在
**续导路径**（`cmdReload1`）里被调用，普通 `load` 走的是
`importVolume → importer.Run`，外层根本没人建。

**修法**：

1. 改成按 64×64 滚动，**同一时间只留 1 个**，进新格子前先删上一个
2. 删除用 `tickingarea remove ncbuild`（按名字），不用 `remove_all`
   —— 免得把服里别人建的也清了
3. 检测到 `add` 失败时自动降级为纯 `tp`

```go
taSwitch := func(j building.Job) error {
    if !opt.TickingArea || opt.DryRun || taSender == nil {
        return nil
    }
    tx, tz := j.WX0&^63, j.WZ0&^63
    if tx == curTAx && tz == curTAz {
        return nil                    // 还在同一个大区块里，不动
    }
    if curTAx != 1<<30 {
        _ = taSender.SendCommand("tickingarea remove ncbuild")
    }
    cmd := fmt.Sprintf("tickingarea add %d 0 %d %d 200 %d ncbuild", tx, tz, tx+63, tz+63)
    if err := taSender.SendCommand(cmd); err != nil {
        return fmt.Errorf("建常加载区域失败: %w", err)
    }
    curTAx, curTAz = tx, tz
    time.Sleep(1000 * time.Millisecond)
    return nil
}
```

---

## 六、断点续导

### 现象

上次导入被异常关闭 → 重开程序 → 启动时问「是否继续这个任务？」→ 答 y
→ 正常进服，但**什么都没发生**。

### 四处 bug

**（a）选 y 后被清掉**

两个地方同时管 `pendingResume`，逻辑打架：

```go
// startup.go：用户选 y
case "", "y", "yes":
    a.pendingResume = cp

// main.go：连上后
if a.pendingResume != nil && !a.autoResume {
    fmt.Println("检测到上次未完成的导入任务（断点已保存）。")
    fmt.Println("    需要继续时输入 reload1；...")
    a.pendingResume = nil          // ← 刚设上就被清掉了
}
```

新增 `resumeConfirmed` 记录「用户这一次明确答了 y」，`main.go` 的判断也认它。

**（b）旧算法不写 checkpoint**

`saveCheckpoint` 只在 `load1.go` 里调用。旧算法（`importer`）只写
`import_tiles.json`（片计数器），**不写 `import_checkpoint.json`**。

所以重开时 `startup.go` 的 `loadCheckpoint()` 返回 nil，连「是否继续」都不问。

现在 `runLoadTiled` 开头也写一份。

**（c）片进度不更新 checkpoint**

`advanceTileProgress` 只写 `import_tiles.json`，checkpoint 的 `Tile`
永远停在开头那个值。

```go
func advanceTileProgress(file string, done int) {
    ...
    saveTileProgress(file, done)
    // 同步更新 importCheckpoint 里的片号。
    if cp := loadCheckpoint(); cp != nil && filepath.Clean(cp.File) == filepath.Clean(file) {
        cp.Tile = done + 1
        if cp.Algo == "" {
            cp.Algo = "load"
        }
        saveCheckpoint(*cp)
    }
}
```

**（d）reload1 兜底到错的算法**

```go
algo := cp.Algo
if algo == "" {
    algo = "load1"          // ← 旧算法断点没有 Algo 字段，被当成新算法
    algoFrom = "断点未记，兜底"
}
```

旧算法的断点没有 `Algo`（只有 `load1` 会写 `Algo: "load1"`），
兜底成 `load1` 后，续导用的是盲发算法，又是「报完成、导出 0 方块」。

改成：

```go
if algo == "" {
    // 断点没记算法 = 旧版 load（importer）写的，只有它不写 Algo。
    algo = "load"
    algoFrom = "断点未记，按旧算法"
}
```

### 修完的完整链路

```
导入被异常关闭
  → advanceTileProgress 每片写 import_tiles.json + import_checkpoint.json
  → 重开程序
  → startup.go 读 loadCheckpoint() 有值 → 问「是否继续这个任务？（y/n）」
  → 答 y → pendingResume = cp，resumeConfirmed = true
  → 连上服 → main.go 看到 resumeConfirmed → 后台调 cmdReload1
  → cmdReload1 读 cp.Algo = "load" → 走 runLoad（旧算法，逐条等回执）
  → runLoad → loadTileProgress 已有 N 片 → 从第 N+1 片继续
```

---

## 七、进度条卡在 89%

### 现象

终端进度条跑到 80~90% 就不动了，然后被汇总行清掉，看起来像「没解析完」。

### 根因

进度条的 `total` 是「解析出的非空气方块数」，而 `advance()` 只统计
真正发出去的格数。两者天然不相等：

- 依附型方块分两阶段下发，第二阶段的格数可能重复计
- 空气格不计
- 有些片整片跳过（没有可放的方块）
- 有些命令被服务端拒（失败的那些不算 advance）

所以进度条永远到不了 100%。

### 修法

收尾时顶到 `total`：

```go
defer func() {
    // 进度条的 total 是「解析出的非空气方块数」，而 advance 只统计
    // 真正发出去的格数。两者天然不等，所以进度条会卡在 80~90% 然后被清掉，
    // 看起来像"没解析完"。收尾时顶到 total，百分比才反映实际情况。
    prog.setDone(prog.total)
    prog.stop()
    a.prog = nil
}()
```

旧算法两处（分片路径 + 单文件路径）、`load1` 一处，全部补上。

---

## 八、跳过空气

`.schem` / `.schematic` 本来就跳过（`name == "minecraft:air"` 直接 `continue`）。

**BDX 之前没跳**——`place("minecraft:air")` 会被当成方块记录进调色板，
调色板变脏、命令数变多。

```go
place := func(name string) {
    // 空气不记：air 在 BDX 里是显式指令（用来清空），
    // 但我们导入是从零开始铺，不需要把空气当成方块下发，
    // 记进来只会让调色板变脏、命令数变多。
    if name == "" || name == "minecraft:air" || name == "air" {
        return
    }
```

---

## 九、解析器工具（check）

### 支持格式收敛到四种

```
.schematic   MCEdit Alpha，流式解析 + 并行计数
.schem        Sponge v2/v3，varint 流并行
.bdx          BDump v3/v4，brotli/gzip/裸 gzip
.mcworld      网易存档，zip + leveldb
```

`.mcstructure` / `.litematic` / `.nbt` 不在导入链路上，不再扫。

### 单文件内部并行

**MCEdit 的 `Blocks`**（定长字节数组）：按 1 MB 切块，8 个 worker 并行数非零。

```go
for len(b) >= 8 {
    if binary.LittleEndian.Uint64(b) != 0 {
        for _, v := range b[:8] {
            if v != 0 {
                c++
            }
        }
    }
    b = b[8:]
}
```

**Sponge 的 `BlockData`**（varint 流）：varint 是变长的，不能随便从中间切。
做法是从块尾部往回找完整 varint 的边界，边界之前的整段丢给 worker，
剩下的留给下一块。

```go
cut := len(data)
for cut > 0 && data[cut-1]&0x80 != 0 {
    cut--          // 退到 varint 起点
}
ch <- data[:cut]
carry = data[cut:] // 留给下一块
```

### 实测速度

```
战区.schematic（120 MB，4100 万方块）     287ms → 51ms     快 5.6 倍
幻想！东方乌托邦（40 MB，4 亿方块）                       900ms
租赁服压力测试.bdx（13.4 MB，52 万方块）                  1.5s
全库 2630 个文件                                        约 11 秒
```

### 错误分类

以前 25 个文件报「NBT 解析失败: unknown tag '60'」，看着像解析器 bug。
实际是对着 22 个 HTML 网页（下载时保存成了错误页，合计才 0.8 MB）。

现在能认出：

```
文件是 HTML 网页（开头 <!DOCTYPE），不是建筑文件；多半是下载时服务器返回了错误页
文件是纯文本（开头 "20:47 2023/7/18"），不是建筑文件
文件头是 ZIP（PK\0x03\0x04），但扩展名不是 .mcworld；可能是存档改名了
BDX 里没有任何放置指令（文件有效，但没往世界里放方块）
文件是 ACME 的 MCAC 格式（gzip 里是 MCAC），不是 BDX；扩展名错了
文件不到 2 字节，内容不完整
```

**过程中还发现一个自己写的 bug**：`sniff` 只读了 8 字节，但 HTML 检测
判断的是 `n >= 9`，那个条件永远不成立，检测代码等于没执行。
把 `head := make([]byte, 8)` 改成 16 才生效。

### 全库结果

```
2630 个文件，约 11 秒
成功 2581
失败 49
累计解析 82.9 亿方块
```

那 49 个失败按性质分：

```
22 个  HTML 网页          下载失败留下的错误页
 5 个  ZIP 改名           文件头是 PK，实际是存档
 2 个  中文文本           内容是「你好」之类
 2 个  BDX 没放置指令      文件有效但空
 1 个  纯文本日志          「20:47 2023/7/18」
 1 个  文件名缺范围        「图标@[1029,100,1100]_[1041...」
16 个  文件损坏           gzip 流损坏 / brotli 失败 / U+FFFD / unexpected EOF
```

**这些都不是 nc 能修的**——文件在下载/传输时就坏了，或者压根不是建筑文件。

---

## 十、实测数据

### 小建筑完整流程

```
treehouseschematic.schematic   33x35x36   3163 块
  导入完成，用时 73.4 秒，回执 954 条 / 失败 4 条
  导出验证：3120 块 / 63 种
```

失败率 **0.4%**，落地率 **98.6%**。

剩下 4 条是 `wooden_door` 带状态失败（门是两格高、依赖下方支撑）。

对比 1.0.3 beta 同一份文件：

```
回执 964 / 失败 818    失败率 84.9%
```

### 各种格式的验证

```
.schem       中世纪岛屿        248769 块   之前导 0 块
.bdx 117     古风主城小羊老九门  343729 块
.bdx 118     地皮模板            7743 块   方块撞号，现在明确拒绝
.mcworld     指令区             21385 块
.schematic   器生              35649 块   （测试位置选错，数据被别的建筑污染）
```

### 全库解析

```
2630 个文件，2581 成功，49 失败（全是文件本身的问题）
```

---

## 十一、新增的诊断开关

```
NC_LOG_FAIL=<文件>          失败命令落盘
                            这次就是靠它才看清哪些命令在失败——原先失败样本
                            被 quiet 吞掉，日志只剩「失败 818 条」这种数字

NC_LOAD_FAST=1              用盲发快算法（默认关）
NC_LOAD1_TILE=64            快算法的片边长
NC_LOAD1_MAX_RATE=18000     快算法的块速率上限
NC_LOAD1_MAX_CPS=2400       快算法的命令速率上限
NC_LOAD1_TP_Y=200           快算法的传送高度
NC_LOAD1_TP_SETTLE_MS=2000  快算法每片等区块的时间

NC_TP_SETTLE_MS=2000        旧算法 tp 后等待时间（低于 1000 会丢方块）
NC_TP_EVERY_JOB=1           每个任务都传送（默认开）

NC_LEGACY_KEEP=1            保留未映射的 legacy:id:data 占位符
NC_BDX_POOL_FALLBACK=1      允许 poolId 非 117 的 BDX（会导错，慎用）

NC_LOG_NET=1                网络层细节
NC_TRACE=1                  协议追踪
```

---

## 十二、已知限制

**导入速度受限于 2 秒等待。** 每个任务 tp 一次 + 等 2 秒，
4.5 万块约 4 分钟，34 万块要半小时以上。这是为了避免丢方块付出的代价。

**依附型方块会缺一部分。** 没有支撑的火把、藤蔓、脚手架会掉。
3163 块里缺 43 块，就是这个原因。

**`wooden_door` 带状态仍然失败。** 4 条，待查。

**`poolId 118` 的 BDX 无法导入。** 7 个文件，需要 118 的真实映射表，
公开渠道没有。

**这台服不支持 `tickingarea add`。** 只能靠 tp 让远处区块加载，
没有其他办法。

**新方块（1.20/1.21 新增）解析不到。** 内嵌表是 1.19 的，
`copper_bulb`、`crafter`、`trial_spawner` 这些没有对应 runtimeId。
不过这批建筑大多是 1.18 甚至更早导出的，里面本来就没有新方块。

---

## 十三、产物

```
nc-windows-amd64.exe          25.27 MB
nc-linux-amd64                24.93 MB
nc-linux-arm64                24.13 MB
check-nc-windows-amd64.exe     6.39 MB
check-nc-linux-amd64           6.21 MB
check-nc-linux-arm64           5.88 MB
nc-source-beta4.tar.gz         4.88 MB    源码包
CHANGELOG-beta4.md             14.7 KB    本说明
sha256.txt                      0 KB      校验和
```

`go test ./...` 12 个包全过。

---

## 十四、升级建议

从 1.0.3 beta 升上来，导入行为有三处明显变化：

**变慢了。** 2 秒等待 + 逐条回执，宁可慢不丢。

**方块名变了。** 导出/导入用的名字现在是 1.21.130 的叫法。
如果之前手工写过映射表，需要跟着改。

**断点续导能用了。** 以前选 y 也不动，现在会真的接着导。

第一次用建议先拿一个 5 万块以内的文件验证，确认方块名和朝向都对，
再上大文件。

---

## 测试环境

- 实测：Windows amd64（租赁服 50023649，服务端 1.21.130）
- 交叉编译：Linux amd64、Linux arm64
- `go test ./...`：12 个包全过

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
