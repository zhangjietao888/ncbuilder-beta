适配 nemc 3.10.35 版本。

# nc 1.0.1

---

## 修复一览

### 方块

| # | 问题 | 修复 |
|---|---|---|
| 1 | 方块表停在 1.19，缺 1.20/1.21 新增方块 | 补到 1.21.130 全量 16913 条，识别率 54.6% → 99.3% |
| 2 | NEMC 运行时 ID 与 MC 运行时 ID 对不上 | 按旧表降射关系重建映射，8175/8230 |
| 3 | 查不到的方块返回 ID 0，撞上合法方块 | 加 `invalidNEMC` 哨兵区分 |
| 4 | 查表先把新名倒回旧名，导致查不到 | 改成先查原名再回退 |
| 5 | 方块名称映射只覆盖 150 条 `id:data` | 补齐并改用名字 + 完整状态 |
| 6 | 空方块也下发 `setblock` | 过滤空气 |

### 状态

| # | 问题 | 修复 |
|---|---|---|
| 7 | BDX 导出的状态名是旧写法，`setblock` 被拒 | 补 20 类拆名规则 |
| 8 | 方向状态一律转换，部分方块反而对不上 | 按方块白名单分流 `cardinal` / `block_face` / `facing_direction` |
| 9 | `color` 状态被白名单丢弃，彩色陶瓦全变白 | 补进白名单并映射成独立方块名 |
| 10 | 楼梯朝向、台阶上下、原木方向导出后全变默认值 | 按状态还原 |
| 11 | Sponge `.schem` 状态解码错误 | 修正 Palette / BlockData 解析 |

### 导入

| # | 问题 | 修复 |
|---|---|---|
| 12 | 3163 块样本失败 818 条 | 降到 4 条 |
| 13 | 2.4GB `.schematic` 整份进内存 | 流式解析，内存不随文件增长 |
| 14 | 大型文件启动前全量扫描 | >32MB 改用抽样统计 |
| 15 | 逐片现场读盘，无预取 | 10 片窗口预取 |
| 16 | `reload1` 同一文件解析两遍 | 复用首次解析结果 |
| 17 | 附件方块与普通方块混放，掉落 | 分两趟，先普通后依附 |

### 续导

| # | 问题 | 修复 |
|---|---|---|
| 18 | 导入中 `stop` 要等 40 分钟 | 立即结束 |
| 19 | `stop` 后 `reload1` 进度被写小 | 进度只前进不后退 |
| 20 | NBT/自检阶段掉线，从第 1 片整份重导 | 断点保留到 NBT+自检成功后才清 |
| 21 | 重连后 `reload1` 从很靠前重导 | 回退上限 16 片 |
| 22 | 启动时有断点就自动续导 | 默认只提示，需 `reload1` |
| 23 | 解析阶段、重连退避中按 `stop` 无效 | 各阶段响应取消 |
| 24 | 自动续导与旧任务退出竞态 | 失败保留标记，下轮重试 |
| 25 | 自检补导把总进度改小 | 补导判断先于进度判断 |
| 26 | 断点存绝对路径，跨平台不可用 | 存相对路径 |

### 终端

| # | 问题 | 修复 |
|---|---|---|
| 27 | 解析大文件无进度 | 加解析进度钩子 + 单行进度条 |
| 28 | 进度条停在 99% 消失 | 画满 100% 再收尾 |
| 29 | 多个进度互相覆盖留残影 | 单行仲裁，同一时刻只占一行 |
| 30 | 手机窄终端进度行折行，`\r` 失效刷屏 | 读终端宽度 + 按显示宽度截断 |
| 31 | 非 TTY 环境进度刷屏 | 不打印进度行 |
| 32 | 导入时提示符被进度条覆盖 | 进度条另起一行，提示符常驻 |
| 33 | 进服期间输入静默排队 | 明确提示会排队 |

### 进服

| # | 问题 | 修复 |
|---|---|---|
| 34 | 换链 + 取服务器地址两串行 RTT | 改并发请求 |
| 35 | `GameStart` 上报阻塞进服 | 改后台异步 |
| 36 | 进服等 OP、游戏内喊话、播报刷屏 | 移除 OP 检测/播报/监控 |
| 37 | 导入/导出切换 gamerule，结束后状态不一致 | 常驻，仅 `/命令` 需回执时临时开 |
| 38 | 服务端限流导致连续握手超时 | 退避重试 + 提示静默时长 |

### 交互

| # | 问题 | 修复 |
|---|---|---|
| 39 | 启动界面是纯文字 | 字符画 + 版本号 + 构建时间 + 目标平台 |
| 40 | 租赁服号不做格式校验 | 当场校验 8 位数字 |
| 41 | 密码错误直接退出程序 | 提示重输，最多 3 次 |
| 42 | 配置目录是源码包名 `a` | 改成 `nc`，旧目录自动迁移 |
| 43 | `help` 列出了不支持的三种格式 | 与实际一致 |
| 44 | 命令列表三处不一致 | 统一 |
| 45 | 参数校验时机晚于「任务已启动」 | 先校验再启动 |
| 46 | 导出参数错误只说「参数错误」 | 说明缺几个、怎么给 |
| 47 | 文件找不到只说「找不到」 | 带工作目录和缺失参数 |
| 48 | 回执统计不标范围 | 标明本次连接 |
| 49 | 断点文件位置不可见 | 显示完整路径 |
| 50 | `poolId` 提示推荐了会出错的开关 | 修正提示 |
| 51 | 账号在界面上明文显示 | 始终打码 |
| 52 | `kill @e[type=item]` 的正常失败计入失败数 | 排除出失败统计 |
| 53 | 方块实体 id 拼成 `Command_block` | 改成驼峰 `CommandBlock` 等 |

### 自检

| # | 问题 | 修复 |
|---|---|---|
| 54 | `test` 只测一种格式 | 支持 `.mcworld` / `.bdx` / `.schematic` / `.schem` 四格式 |
| 55 | 四份样例依赖外部 `assets` 目录 | 编进二进制 |
| 56 | `test` 被包两层后台，坐标被 REPL 抢输入 | 同步问坐标后再起后台任务 |
| 57 | `test` 只给绝对坐标时误报「还没记录过位置」 | 直接接受 |
| 58 | 自检临时目录、导出临时文件残留 | 任务结束即删 |

### 安装

| # | 问题 | 修复 |
|---|---|---|
| 59 | 安装后可能同时存在多个 nc | 装之前清空目标目录下所有旧版本及 `.bak` |
| 60 | 看不出系统里有几个 nc、各自什么版本 | 装完扫描并列出 |
| 61 | 调速上限 2000 | 提到 5000 |

### 平台

| # | 问题 | 修复 |
|---|---|---|
| 62 | Windows 控制台不认 ANSI | 打开 VT 处理 + UTF-8 |
| 63 | Linux 上 CA 证书缺失 | 内置证书 |

---

## 方块表

| | 条目数 | 数据来源 |
|---|---|---|
| 旧 | 8289 | 1.19 |
| 新 | 16913 | 1.21.130 |

**识别率**

| 阶段 | 匹配数 | 覆盖率 |
|---|---|---|
| 旧表 | 4524 / 8289 | 54.6% |
| 加状态键改名 | 6820 | 82.3% |
| 加多候选匹配 | 7666 | 92.5% |
| 加方块名拆分 | 8175 / 8230 | 99.3% |

**新增可识别方块**

```
copper_bulb      crafter        trial_spawner    vault
copper_grate     heavy_core     pale_oak_*       creaking_heart
resin_block      resin_brick    pale_moss_*      eyeblossom
```

**文件体积**

| | 大小 |
|---|---|
| 旧表 | 387 KB |
| 新表 | 89 KB |

---

## 状态对照

| 之前 | 现在 |
|---|---|
| `dirt["dirt_type"="normal"]` | `dirt` |
| `dirt["dirt_type"="coarse"]` | `coarse_dirt` |
| `stone["stone_type"="granite"]` | `granite` |
| `stone["stone_type"="granite_smooth"]` | `polished_granite` |
| `oak_planks["wood_type"="spruce"]` | `spruce_planks` |
| `log["old_log_type"="oak"]` | `oak_log` |
| `leaves["old_leaf_type"="oak"]` | `oak_leaves` |
| `wood["wood_type"="oak","stripped_bit"=1]` | `stripped_oak_wood` |
| `stained_hardened_clay["color"="lime"]` | `lime_terracotta` |
| `coral_fan_hang["coral_hang_type_bit"=0]` | `tube_coral_wall_fan` |
| `coral_fan_hang2["coral_hang_type_bit"=1]` | `fire_coral_wall_fan` |
| `stone_block_slab["stone_slab_type"="sandstone"]` | `sandstone_slab` |
| `stone_block_slab["top_slot_bit"=1]` | `["minecraft:vertical_half"="top"]` |
| `warped_door["direction"=1]` | `["minecraft:cardinal_direction"="west"]` |
| `observer["facing_direction"=0]` | `["minecraft:facing_direction"="down"]` |
| `amethyst_cluster["facing_direction"=0]` | `["minecraft:block_face"="down"]` |
| `colored_torch_rg["color_bit"=0]` | `colored_torch_red` |
| `chemistry_table["chemistry_table_type"="compound_creator"]` | `compound_creator` |

**颜色拆分**

同一栋楼导出的陶瓦分布：

| | white | lime | 其余 |
|---|---|---|---|
| 之前 | 152516 | 0 | 0 |
| 现在 | 6373 | 145774 | 按各自 `color` |

---

## 性能

**失败数**（3163 块样本）

| | 命令失败数 |
|---|---|
| 之前 | 818 |
| 现在 | 4 |

**速度**

| 建筑 | 方块数 | 命令数 | 耗时 |
|---|---|---|---|
| 赛博朋克城 64³ | 16384 | 3 | 0.0 秒 |
| 赛博朋克城 128³ | 65536 | 201 | 约 2 秒 |
| 纯命令方块墙 | 2308 | 2538 | 68 秒 |

**调速**

| | 下限 | 初始 | 上限 |
|---|---|---|---|
| 之前 | 20 | 200 | 2000 |
| 现在 | 20 | 200 | 5000 |

---

## 环境变量

| 变量 | 作用 |
|---|---|
| `NC_TP_Y` | 传送高度，默认 300；负数表示相对建筑底部偏移 |
| `NC_RELOAD_BOT_MAX_BACK` | `reload1` 允许回退的片数上限，默认 16 |
| `NC_LOCAL_TARBALL` | 安装时指向本地 tar.gz，跳过下载 |
| `NC_VERSION` | 安装时指定版本，如 `v1.0.1` |

---

## 安装

**两条线**

| | 仓库 | 命令 |
|---|---|---|
| 正式版 | `ncbuilder` | `curl -fsSL https://raw.githubusercontent.com/zhangjietao888/ncbuilder/main/install.sh \| bash` |
| 测试版 | `ncbuilder-beta` | `curl -fsSL https://raw.githubusercontent.com/zhangjietao888/ncbuilder-beta/main/install.sh \| bash` |

两条线装出来都叫 `nc`，装之前会清空同目录下所有旧版本。

**安装路径**

| 环境 | 路径 |
|---|---|
| Termux | `$PREFIX/bin/nc` |
| Linux（可写） | `/usr/local/bin/nc` |
| Linux（不可写） | `~/.local/bin/nc` |

---

## 已知限制

| 限制 | 数量/说明 |
|---|---|
| 方块表无映射 | 57 条（0.7%）：`chain`、`sculk_sensor`、`stone_slab_type_4=stone` 等 |
| 纯命令方块建筑 | 每块状态各异，无法批量合并 |
| 命令文本 | 部分文件不落地；`NC_CB_BLOCKACTORDATA=1` 可切换路径 |
| 依附型方块 | 无支撑的火把、藤蔓、脚手架会消失 |
| `poolId` 118 的 BDX | 只带 117 的映射表 |
| `wooden_door` 带状态 | 少量失败 |
| Sponge `.schem` | 仍全量解析，只有 MCEdit `.schematic` 走流式 |
| 告示牌文字 / 容器附魔改名 | 暂不支持批量写入 |

---

## 产物

| 文件 | 大小 |
|---|---|
| `nc-windows-amd64.exe` | 25.0 MB |
| `nc-linux-amd64` | 24.7 MB |
| `nc-linux-arm64` | 23.9 MB |
| `nc-linux-amd64.tar.gz` | 8.5 MB |
| `nc-linux-arm64.tar.gz` | 8.0 MB |
| `check-nc-windows-amd64.exe` | 6.4 MB |
| `check-nc-linux-amd64` | 6.2 MB |
| `check-nc-linux-arm64` | 5.9 MB |
| `nc-source-1.0.1.tar.gz` | 5.1 MB |
| `sha256.txt` | — |

---

## 升级注意

| 项目 | 说明 |
|---|---|
| 方块名写法 | 导出为 1.21.130 写法 |
| 导入速率 | 默认上限 5000；服务端吃紧时 `-rate 1000` |
| 传送高度 | 默认 300；底部缺块时 `NC_TP_Y=-60` |
| 安装 | 更新会删掉同目录旧版本，统一到 `nc` |
| 断点文件 | 旧版存的绝对路径仍可用，新版存相对路径 |
| 配置目录 | `%APPDATA%\a` 首次运行会自动迁到 `%APPDATA%\nc` |
