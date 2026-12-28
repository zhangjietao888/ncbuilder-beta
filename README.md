<p align="center">
<pre>
<span style="color:#00ffff">███╗   ██╗ ██████╗  ██████╗  ██╗   ██╗ ██╗ ██╗      ██████╗  ███████╗ ██████╗ </span>
<span style="color:#00d7ff">████╗  ██║ ██╔════╝  ██╔══██╗ ██║   ██║ ██║ ██║      ██╔══██╗ ██╔════╝ ██╔══██╗</span>
<span style="color:#00afff">██╔██╗ ██║ ██║       ██████╔╝ ██║   ██║ ██║ ██║      ██║  ██║ █████╗   ██████╔╝</span>
<span style="color:#5f87ff">██║╚██╗██║ ██║       ██╔══██╗ ██║   ██║ ██║ ██║      ██║  ██║ ██╔══╝   ██╔══██╗</span>
<span style="color:#af87ff">██║ ╚████║ ╚██████╗  ██████╔╝ ╚██████╔╝ ██║ ███████╗ ██████╔╝ ███████╗ ██║  ██║</span>
<span style="color:#ff5fff">╚═╝  ╚═══╝  ╚═════╝  ╚═════╝   ╚═════╝  ╚═╝ ╚══════╝ ╚═════╝  ╚══════╝ ╚═╝  ╚═╝</span>
</pre>
<b>网易中国版 · 租赁服 · 建筑导入 / 导出</b>
</p>

# ncbuilder

网易《我的世界》中国版租赁服的建筑导入导出工具。命令行程序，二进制名 `nc`。

当前版本：`nc 1.0.2 beta7`

把一个本地建筑文件按片导入租赁服世界，并按需把服务端区域导出为 `.mcworld`。

## 1.0.2 beta7：方块状态类型化、支撑分阶段放置与已知问题清单

本版聚合 beta6 之后已提交源码的修复：映射载入时恢复真正布尔类型；楼梯、门、床、活板门、灯笼等状态使用正确字面量；新增支撑方块分阶段放置、二阶依附延迟和阶段沉降；修正小麦 `growth`、门方向和上下半、铁砧兼容回退；新增容器 NBT 降级、命令方块 staging、未读回确认统计以及离线 NBT 审计工具。

**这不是“全部方块与 NBT 已保真”的版本。** 当前明确未解决的问题包括：默认容器恢复丢失改名、附魔、Lore、嵌套物品等复杂 NBT；旗帜只保留外壳不保留图案；告示牌文字大量为空；多数实体自定义名称丢失；盆栽植物、多种花卉/作物、门、工作台、铁砧等仍可能在自动导入后缺失；命令方块默认关闭自动执行，精确模式未验收。

完整问题清单、实验通道失败结果和安全警告见 [`更新报告-1.0.2-beta7.md`](更新报告-1.0.2-beta7.md)。

## 1.0.2 beta6：方块状态热修、先传送后建常加载区、批量失败即跳过

- **Sponge/legacy_data 状态修复**：流式 `.schem` 调色板与整文件路径统一走现代状态规范化；处理非标准 `legacy_data` 火把、台阶、楼梯，保留 Bedrock 状态键的命名空间。Bedrock 布尔属性按 `true/false` 字面量输出，保留楼梯上下半/朝向、门、灯、告示牌类布尔位等；此前输出数字 `1/0` 会导致整条命令被拒。
- **批量异常默认跳过**：批处理中任一本栋掉线、发送失败、解析失败或状态异常，计入异常并直接跳到下一栋，不再无限重连同一栋；若连接已经断开，下一栋开始前先等待重连，避免级联跳过。单栋 `load` 仍保留最多10次重试。
- **先 TP、后建常加载区**：每片先清理旧 `ncbuild`，TP 到目标片并等待固定沉降时间，再创建常加载区，等待后执行预清空和放置，最后清理常加载区。修复原先先 `tickingarea add` 再 TP 的初始化顺序。
- **兼容回退**：`dirt_path` 回退为当前网易使用的 `grass_path`；`hay_block` 去掉不接受的 `deprecated` 属性；彩色床名转换为 `bed` 并完整保留 `direction`、`head_piece_bit`、`occupied_bit`，保留朝向和头脚两半但颜色会统一；不支持的 `potted_*` 回退 `flower_pot`，保留花盆占位但失去盆内植物。
- **辅助失败分类**：只有删除不存在的 `ncbuild`、空场景清掉落物属于无害无操作；`tickingarea add` 失败不再被当作辅助无操作隐藏。
- 保留 beta5 的块/命令双层限速、默认预清空与 `--prefill=off`、批内静默断线现场落盘、断点续导和手动导出。
- 设计限制：仍是发送侧进度统计，不等同于全量导出逐格校验；未完成的方块状态仍可能回退或缺失。
- 详细说明见 [`更新报告-1.0.2-beta6.md`](更新报告-1.0.2-beta6.md)。

## 1.0.2 beta5：批量静默断线自动恢复与启动提示清理

- **批量执行中服务器静默断开**：看门狗除标记断线外，原子保存当前建筑、后续完整队列、统计和中断原因到 `%APPDATA%\nc\batch_resume.json`。同进程自动重连续导；若进程异常退出，重新打开 nc 并进入同一服务器后，启动阶段识别在途批次并自动恢复：当前栋优先沿用 `reload1` 断点，随后继续整条剩余队列。
- 自动恢复严格限定为“正在执行的批量任务被服务器静默超时断开”。用户 `stop`、正常完成、空闲重连、普通单栋导入、非静默退出、切换服务器都不触发；`stop`/正常完成会清除恢复现场。
- 启动续导提示区分批量与单栋：批量显示当时批次快照、当前第几栋及剩余数量，并说明普通内存队列重启不保留；只有静默中断的在途批次的落盘恢复才自动继续整批。普通单栋提示不变。
- 用户界面的导入方式统一显示“标准导入”，不再出现“新算法 load1 / 旧算法 load”。移除了 REPL 和 `batch` 行里的 `load1` 公开别名；`reload1` 仍保留。内部函数名、历史断点键和环境变量仅作兼容。
- 保留 beta4 的全部能力：批量断线不跳过当前栋、每栋命令行内 `--prefill=on|off` / `--no-prefill`、断点保存预清空选择、批次计数清零。
- 详细说明见 [`更新报告-1.0.2-beta5.md`](更新报告-1.0.2-beta5.md)。

## 1.0.2 beta4：断线续导当前建筑与可选预清空

- **修复 beta3 断线误跳过**：连接中断、网络异常、鉴权刷新/token 过期等不再当作永久导入失败；批量模式保留当前建筑和断点，自动重连后继续同一栋，不进入下一栋。仅解析失败、格式不支持、文件缺失等永久问题才记录异常并跳过。
- **单栋命令行内选择预清空**：`load <文件> <x> <y> <z> [速度] --prefill=off` 或 `--no-prefill` 跳过每片 `stone→air`；默认仍开启，`--prefill=on` 显式开启，非法值直接报错。
- 每个批量项独立保存选择并显示 `[不预清空]` / `[预清空]`；断点保存 `prefill_off`，断线重连和 `reload1` 沿用原选择。
- 启动参数 `-no-prefill` 可全局默认关闭。
- 修正同进程批次计数残留：完成或 `stop` 后清零，下一批从 `#1`、累计计划0重新计数。
- 实测断线后同一栋自动重连并完成、异常计数0；真实服务器静默同样重连续导。整批全量尚未作为已验证结论。
- 详细说明见 [`更新报告-1.0.2-beta4.md`](更新报告-1.0.2-beta4.md)。

## 1.0.2 beta3：实验性批量导入与开发日志

- `batch`：在 nc 内置独立批量导入对话框，逐行加入文件、坐标和可选速度；`list`、`clear`、`start`、`cancel`。
- 批量全程复用同一个 nc 进程和连接，一栋完成后才继续下一栋。
- 历史 beta3 行为：普通错误或意外 panic 记录异常后跳过该栋。连接断线误归为永久错误的缺陷已在 beta4 修复。
- 对话框打开时冻结进度行、暂存后台完成行，避免进度覆盖输入区。
- `-dev`：开启开发者异常日志；`-log-dir DIR` 指定日志目录；`-log-file FILE` 指定日志文件。
- 日志记录导入/导出成功、取消、失败、重试、参数错误，以及批量开始、成功、异常跳过和 panic 堆栈；不记录密码或 token。
- 不带 `-dev/-log-dir/-log-file` 时不创建日志文件。
- 批量完成后仍不自动导出。
- 详细说明见 [`更新报告-1.0.2-beta3.md`](更新报告-1.0.2-beta3.md)。

## 1.0.2 beta2：导入算法主要改动

- `load` 与 `load1` 合并为同一入口，删除了旧实验算法与正常导入时的旧 `runLoad`。
- X/Z 采用中线切分，每片不超过 64×64，Y 保持整列一次处理。
- 按片滑动预取，内存只保留约 10 片，避免大建筑一次性全部解析。
- 片内按方块类型压成 `fill` 命令，默认 8 个 worker 并发发送不同种类。
- 普通方块与依附型方块分两阶段执行，保证比较器、中继器、拉杆、告示牌等支撑已落地。
- 方块速率与命令速率双层限速；每 8 片按连接延迟重算上限，遇服务端中断记录更保守的续导速度。
- 每片独立维护唯一的 `ncbuild` 常加载区；传送到片中心、等待区块稳定后再操作。
- 正式放置前默认对片包围盒分批 `16×20×16` 执行 `stone` 填充，再用 `air replace stone` 清空，等待 120ms 后开始真正放置；beta4 起可用命令内 `--prefill=off` / `--no-prefill` 按栋跳过。
- 方块汇总后仍有独立 NBT 补写；片进度和断点只有在方块与 NBT 全部完成后才清除。
- 删除导入后的自动导出、区域比对与自动补导；只保留手动 `export`。
- 详细流程见 [`更新报告-1.0.2-beta2.md`](更新报告-1.0.2-beta2.md)。

---

## 安装

### Linux / Termux

三行命令任选一行，哪行能连上就用哪行：

```sh
curl -fsSL https://raw.githubusercontent.com/zhangjietao888/ncbuilder-beta/main/install.sh | bash
```

```sh
curl -fsSL https://cdn.jsdelivr.net/gh/zhangjietao888/ncbuilder-beta@main/install.sh | bash
```

```sh
curl -fsSL https://ghproxy.net/https://raw.githubusercontent.com/zhangjietao888/ncbuilder-beta/main/install.sh | bash
```

脚本会判断架构、从三个源里挑一个能用的下包、解压、装到 PATH。

装到哪儿：

```
Termux    $PREFIX/bin/nc
Linux     /usr/local/bin/nc（有写权限时）或 ~/.local/bin/nc
```

装出来叫 `nc`，和正式版同名同位置。装之前会把这个目录里所有旧版本清干净，所以机器上永远只有一个 `nc`——装哪个就是哪个。

装指定版本：

```sh
NC_VERSION=v1.0.2-beta7 curl -fsSL https://raw.githubusercontent.com/zhangjietao888/ncbuilder-beta/main/install.sh | bash
```

不联网时先手动下 tar.gz，再本地装：

```sh
NC_LOCAL_TARBALL=/path/to/nc-linux-arm64.tar.gz bash install.sh
```

Termux 上建议先补个基础环境：

```sh
pkg update
pkg install tar
```

Termux 用 `nc-linux-arm64`，不是 `GOOS=android` 编出来的版本。后者依赖
Android 的 `/system/bin/linker64`，Termux 里没有那个 loader；`linux/arm64`
是静态链接，解出来直接能跑。

### Windows

从 Releases 下载 `nc-windows-amd64.exe`，改名成 `nc.exe` 即可，无需安装。

### 验证安装

```sh
nc -v
```

输出三行：

```
nc 1.0.2 beta7
构建时间：2026-12-26T18:11:53+08:00
目标平台：linux/arm64
```

---

## 用法

第一次运行会依次问账号、密码、服号、租赁服密码：

```sh
nc
```

也可以一次给全，适合写脚本：

```sh
nc -u your-account@example.com -P YOUR_PASSWORD -c 10000000 -p SERVER_PASSWORD
```

进服之后是 REPL 提示符 `nc>`。输入 `help` 看全部命令。

### 常用命令

```
load <文件> set <x> <y> <z> [--prefill=on|off]
                               导入建筑到指定坐标；默认预清空，可单条关闭
load <文件> <x> <y> <z> <宽> <高> <长>
                               只导入指定尺寸（大文件用这个取一块）
export <名> <x1 y1 z1> <x2 y2 z2> [目录]
                               把服务端一块区域导出成 .mcworld
stop                           中止当前导入/导出，机器人留在服里
status                         连接状态、位置、回执统计、断点位置
pos                            只打印当前位置
restart                        用上次的账号和服务器重新进服
reload <x y z>                 补导单块 16³
reload <x1 y1 z1 x2 y2 z2>     补导一块范围
reload1                        续导上次没导完的任务（读断点接下去）
help                           帮助
quit                           退出
```

也可以直接输入游戏命令（以 `/` 开头），例如 `/list`、`/gamerule sendcommandfeedback`。

### 命令行参数

```
-c <服号>           租赁服号，8 位数字
-p <密码>           租赁服密码，记在凭据里，下次不用再给
-u <账号> -P <密码>  网易账号
-name <名字>        机器人显示名
-addr <host:port>   直接指定服务器地址，跳过 world-enter
-notify @a          游戏内进度播报给谁
-no-notify          关掉游戏内播报
-relogin            忽略已保存的凭据，重新登录
-auto-resume        连上后自动续导上次未完成的任务
-no-prefill         本进程默认跳过 stone→air 预清空；行内 --prefill=on 可覆盖
-dev                开启导入/导出异常日志
-log-dir DIR        指定开发者日志目录并启用日志
-log-file FILE      指定开发者日志文件并启用日志
-v, -version        打印版本号、构建时间、目标平台
-h, -help           帮助
```

---

## 支持的格式

```
.schematic     MCEdit，Java 版结构文件
.schem         Sponge v2/v3，Java 版结构文件
.bdx           凤凰格式（poolId 117）
.mcworld       网易存档 / 标准基岩存档
.mcstructure   基岩版结构文件
.litematic     Litematica 投影文件
```

上述格式用于导入；常规区域导出写 `.mcworld`，`cmdStructGet` 内部结构导出可写 `.mcstructure`。

`.bdx` 的 poolId 118 无法导入——它和 117 的方块编号体系不同，套用会导错方块。

---

## 性能

导入速度取决于**方块能不能合并**。程序按方块名 + 状态做贪心合并，
同一种方块连成一片时压成一条 `fill`：

```
赛博朋克城 64×64×64 一块   16384 块 → 3 条命令 → 0.0 秒（每条 fill 覆盖 5461 块）
纯命令方块墙 2308 块       2308 条命令 → 68 秒（每块状态都可能不同，合并失败）
```

大面积同种方块（地板、墙、整片石料）速度极高；纯命令方块墙、复杂装饰
因为每个方块状态都不同，只能退化成 `setblock` 单块。

调速器默认在 200 ~ 5000 条/秒之间自适应（按实际 RTT 调整）。想顶到上限：

```sh
nc -rate 5000 -no-adaptive
```

每个任务传送后等 2 秒让区块加载（`NC_TP_SETTLE_MS` 可调）。低于 1000 毫秒
会开始出现整条 `fill` 被丢弃。

解析本身不是瓶颈——单文件内部已做并行计数，120 MB / 4100 万方块的
`.schematic` 只需 51 毫秒。

---

## 已知限制

**依附型方块会缺一部分。** 无支撑的火把、藤蔓、脚手架在放置后会消失。
3163 方块的样本中缺 43 个，占比 1.4%。

**方块表有 57 条无映射**（0.7%）。都是边缘方块，建筑里几乎不会出现。

**命令方块文本在部分文件上不落地。** 方块本身、朝向、条件位都能写进去，
命令文本有时丢失。`NC_CB_BLOCKACTORDATA=1` 可切到另一条路径对照。

**`wooden_door` 带状态时仍有 4 条失败。** 成因待查。

**`poolId` 118 的 BDX 无法导入。** 本程序只带 117 的映射表。

**导入速度受 2 秒等待约束。** 见「性能」一节。

**新增方块无法解析。** 内嵌映射表基于 1.19，1.20 与 1.21 新增的方块
（`copper_bulb`、`crafter`、`trial_spawner` 等）无对应运行时 ID。
现有样本多为 1.18 及更早版本导出，不包含此类方块。

---

## 配置目录

断点、凭据、日志都放在这个目录里。换机器时把整个目录拷过去就能接着上次的进度。

```
Windows   %APPDATA%\nc\
Linux     ~/.config/nc/
Termux    ~/.config/nc/
```

早期版本用的是 `\a\` 或 `/.config/a/`（取自源码里的包路径）。首次运行新版本时
会自动把旧目录里的文件复制过来，旧目录保留不删。

---

## 网络与 DNS

程序自带 DNS 解析，不依赖系统的 `/etc/resolv.conf`。

Android 和 Termux 里通常没有那个文件，系统解析会去问 `[::1]:53`，然后报
`connection refused`。自带解析器直接问公共 DNS，绕开这个问题。

默认按这个顺序试：

```
223.5.5.5       阿里
119.29.29.29    腾讯
1.1.1.1         Cloudflare
8.8.8.8         Google
```

想指定别的：

```sh
NC_DNS=223.5.5.5 nc              # 单个
NC_DNS=223.5.5.5,1.1.1.1 nc      # 多个，按顺序试
```

登录时报 `lookup ... connection refused` 的话，多半是这几个 DNS 都不通，
换一个能用的：`NC_DNS=192.168.1.1 nc`（用路由器的）。

---

## 编译

```sh
go build -o nc ./cmd/a          # Linux / Termux
go build -o nc.exe ./cmd/a      # Windows
```

需要 **Go 1.25 或更高**（`go.mod` 里声明了 `go 1.25.0`）。
用 Go 1.21+ 且能联网时，`go build` 会自动下载对应工具链，不用手动升级。

源码里的 `internal/netx/cacert.pem`（内置根证书）和
`internal/dial/skin_default.txt`（内置皮肤）都已提交，编译不需要额外准备文件。

带构建时间：

```sh
go build -ldflags "-X main.BuildTime=$(date -Iseconds)" -o nc ./cmd/a
```

不注入时 `-v` 会显示 `dev`，一眼能看出不是发布版。

---

## 目录结构

```
cmd/
  a/          主程序（REPL、导入、导出、进服）
  check/      建筑文件扫描与格式识别
  nbtdiff/    mcworld 逐项比对
  itemdiff/   容器物品比对
  ...         其它独立小工具
internal/
  dial/       协议层：连接、收发、导入、导出、容器操作
  building/   建筑文件解析（schematic / schem / bdx / mcworld / mcstructure / litematic）
  blockmap/   方块名与状态映射
  mcworld/    mcworld 格式读写
  importer/   导入执行
  naccount/   网易账号与进服 API
  netease/    PyRpc 握手序列
  auth/       登录链
  signnbt/    告示牌 NBT 规范化
  worldgrab/  区块抓取
  nbtx/       NBT 编解码辅助
  assets/     内嵌测试文件
third_party/  gophertunnel 与 go-raknet，针对网易 898 改过
docs/         技术说明
```

---

## 依赖

```
github.com/sandertv/gophertunnel
github.com/sandertv/go-raknet
```

`third_party` 里这两份不是上游原样。网易的协议在若干地方和上游不同：
`PlayerAuthInput` 的字段布局、`BlockActorData` 的 NBT 编码方式、子区块尾巴的结构，
都按实测结果调整过。

---

## 致谢

**neomega**（作者 2401PT@CMA、Liliya233(Gu.G)、awaqwqa(Rou.W)、RainyHallways，
与 PhoenixBuilder 同源）的启动界面提供了思路：把版本、构建环境信息放在同一屏。
`nc` 的启动横幅在信息组织方式上借鉴了这个布局，代码是独立实现。

**PhoenixBuilder** 是最早把基岩版导入做通的实现，`load1` 的切分思路、
NEMC 运行时 ID 映射表、BDX 格式解析、状态名转换逻辑都源自它。

**pmmp/BedrockData** 提供 `block_properties_table.json` 与
`canonical_block_states.nbt`，1.0.4 的方块名对齐工作以这份数据为校验基准。

**flowers-for-machines** 的 NBT 分类型处理写得很清楚，`signnbt` 包是从它移植的。

协议层用 **gophertunnel**。

---

## License

MIT License

Copyright (c) 2026 ncbuilder contributors

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
