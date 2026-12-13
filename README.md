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

网易我的世界中国版租赁服的建筑导入导出。命令行工具，二进制名 `nc`。

## 编译

```bash
go build -o nc ./cmd/a          # Linux / Termux
go build -o nc.exe ./cmd/a      # Windows
```

需要 **Go 1.25 或更高**（`go.mod` 里声明了 `go 1.25.0`）。
用 Go 1.21+ 且能联网时，`go build` 会自动下载对应的工具链，不用手动升级。
源码里的 `internal/netx/cacert.pem`（内置根证书）和 `internal/dial/skin_default.txt`
（内置皮肤）都已经提交，编译不需要额外准备文件。

其它工具各自独立编译，例如：

```bash
go build -o nbtdiff.exe ./cmd/nbtdiff
```

## Linux 和 Termux

一键安装。三行命令任选一行，哪行能连上就用哪行：

```bash
curl -fsSL https://raw.githubusercontent.com/zhangjietao888/ncbuilder-beta/main/install.sh | bash
```

```bash
curl -fsSL https://cdn.jsdelivr.net/gh/zhangjietao888/ncbuilder-beta@main/install.sh | bash
```

```bash
curl -fsSL https://ghproxy.net/https://raw.githubusercontent.com/zhangjietao888/ncbuilder-beta/main/install.sh | bash
```

脚本会自己判断架构、从三个源里挑一个能用的下二进制、解压、装到 PATH。

想装指定版本：

```bash
NC_VERSION=v1.0.1-beta curl -fsSL https://raw.githubusercontent.com/zhangjietao888/ncbuilder-beta/main/install.sh | bash
```

装到哪：

```
Termux    $PREFIX/bin/nc
Linux     /usr/local/bin/nc（有写权限时）或 ~/.local/bin/nc
```

如果系统里已经有 `nc`（多半是 netcat），脚本会改装成 `ncbuilder`，不覆盖它。
旧版本会备份成 `nc.bak`。

不联网也能装：先手动下 tar.gz，然后

```bash
NC_LOCAL_TARBALL=/path/to/nc-linux-arm64.tar.gz bash install.sh
```

三个平台都是纯静态链接（没有 libc 依赖），解出来直接跑，不需要装任何东西。

```
Linux x86-64      nc-linux-amd64.tar.gz
Linux ARM64       nc-linux-arm64.tar.gz      （Termux 也用这个）
Windows x64       nc.exe
```

Linux 和 Termux 的用法一样：

```bash
tar -xzf nc-linux-arm64.tar.gz
chmod +x nc          # Termux 上第一次可能需要
./nc -u <账号> -P <密码> -c <服号> -p <租赁服密码>
```

Termux 上建议先装个基础环境：

```bash
pkg update
pkg install tar
```

Termux 里用 **nc-linux-arm64**，不是 android 版。
`GOOS=android` 编出来的程序依赖 Android 的 `/system/bin/linker64`，
Termux 里没有那个 loader；而 linux/arm64 是静态的，解出来就能跑。

配置文件的位置按平台自动选：

```
Windows   %APPDATA%\a\
Linux     ~/.config/a/
Termux    ~/.config/a/            （XDG_DATA_HOME 没设时用 ~/.local/share）
```

断点、凭据、日志都在这个目录里，换机器把整个目录拷过去就能接着上次的进度。

## 网络与 DNS

程序自带 DNS 解析，不依赖系统的 `/etc/resolv.conf`。

Android 和 Termux 里通常没有那个文件，系统解析会去问 `[::1]:53`，
然后报 `connection refused`。自带解析器直接问公共 DNS，绕开这个问题。

默认按这个顺序试：

```
223.5.5.5       阿里
119.29.29.29    腾讯
1.1.1.1         Cloudflare
8.8.8.8         Google
```

想指定别的：

```bash
NC_DNS=223.5.5.5 ./nc              # 单个
NC_DNS=223.5.5.5,1.1.1.1 ./nc      # 多个，按顺序试
```

登录时报 `lookup ... connection refused` 的话，多半是这几个 DNS 在你那边都不通，
换一个能用的：`NC_DNS=192.168.1.1 ./nc`（用路由器的）。

## 用法

第一次运行会依次问账号、密码、服号、租赁服密码：

```bash
./nc
```

也可以一次给全，适合写脚本：

```bash
./nc -u your-account@example.com -P YOUR_PASSWORD -c 10000000 -p SERVER_PASSWORD
```

进服之后是 REPL，常用命令：

```
load1 <文件> set <x> <y> <z>    导入，中点切分 + 两阶段下发，推荐
load  <文件> set <x> <y> <z>    导入，旧算法，16³ 切块
export <名> <x1 y1 z1> <x2 y2 z2> [目录]
                                导出为 .mcworld
restart                         用上次的服务器和账号重新进服（一个词就够）
reload1                         续导上次没导完的任务
reload <x y z>                  补导单块 16³
stop                            中止导入，机器人留在服里
status                          连接状态、位置、回执统计
testcheck                       对当前世界做一次自检
quit                            退出
```

命令行参数常用的是这几个：

```
-c <服号>           租赁服号，8 位数字
-p <密码>           租赁服密码，会记在凭据里，下次不用再给
-u <账号> -P <密码>  网易账号
-name <名字>        机器人显示名
-addr <host:port>   直接指定服务器地址，跳过 world-enter
-notify @a          游戏内进度播报给谁
-no-notify          关掉游戏内播报
-relogin            忽略已保存的凭据，重新登录
-memstats 1m        每分钟打印内存和协程数，排障用
```

## 掉线与 OP

进服之后有两个后台东西在跑，不用管它们，出问题时它们会自己动。

看门狗每 20 秒查一次连接。导入期间静默超过 30 秒、空闲时超过 60 秒就判定被踢，
然后按 0/5/10/20/30/30 秒退避重连。如果是导入被断线打断的，重连后自动续导。

OP 监控每 30 秒查一次权限。没权限时每 5 秒复检，最多 6 次；
拿到权限就用 /say 在游戏里播一条「已获得OP权限」，然后继续后续操作。

想手动重连单个命令就够：

```
nc> restart
  重新进服：租赁服 10000000，账号 d***t@example.com
  服号 10000000 -> server_id 1000000000000000000
  地址 127.0.0.1:11085
  已重新进服（用时 5.1s）
```

账号和服务器都是启动时定下来的，restart 不改这两样，只重新走一遍连接流程。

## 环境变量

导入相关的：

```
NC_LOAD1_MAX_CPS       命令速率上限，条/秒，默认 2400
NC_LOAD1_MAX_RATE      块速率上限，块/秒，默认按延迟自适应，天花板 20000
NC_KILL_ITEM_INTERVAL  导入期间清掉落物的间隔，默认 30s
```

排障相关的：

```
NC_LOG_JOB=1           打印每个任务的细节
NC_LOG_PHASE=1         打印两阶段下发的计数
NC_LOG_CMDFAIL=1       只打印失败的命令
NC_GRAB_RAW=<目录>     把收发的原始包落盘
NC_CLICK_TXN_ONLY=1    点击只发 InventoryTransaction
```

## 支持的格式

```
.mcworld       网易或标准布局，都能读能写
.schematic     Java 版结构文件
.bdx           凤凰格式
.mcstructure   基岩结构文件
```

## 性能

481x256x700 的建筑（3,569,214 个方块）导入用时 356 秒，约 10016 方块每秒。
这个数字是在一个区块半径 8、命令回执约 100ms 的环境下测的，
服务端负载不同会有出入。

小建筑（一万方块左右）大约十几秒。

## 已知限制

有三样东西写不进去，是服务端的策略限制，换任何客户端都一样：

告示牌文字。发 BlockActorData 服务端会静默丢掉文本字段，不报错也不断连，就是写不进去。
正规做法是点击告示牌让它打开编辑器，但打开编辑器要发 PlayerAction(StartItemUseOn)，
这个包一发出去连接就被服务端掐掉。

物品改名和附魔。正规做法要用铁砧，同样需要点击，同样断连。
replaceitem 带 NBT 参数一律失败，只有不带 NBT 的能成功。

单件附魔可以用 /enchant，比如 `/enchant @s sharpness 5`，但对容器里的物品没用。

## 目录

```
cmd/          各种工具，主程序在 cmd/a
internal/     内部包
  dial/       协议层：连接、收发、导入、导出、容器操作
  building/   建筑文件解析（mcworld / schematic / bdx）
  mcworld/    mcworld 格式读写
  naccount/   网易账号与进服 API
  netease/    PyRpc 握手序列
  bauth/      链签名
  signnbt/    告示牌 NBT 规范化，移植自 flowers-for-machines
  worldgrab/  区块抓取
  nbtx/       NBT 编解码辅助
third_party/  gophertunnel 与 go-raknet，针对网易 898 改过
docs/         技术说明
```

## 依赖

```
github.com/sandertv/gophertunnel
github.com/sandertv/go-raknet
```

third_party 里这两份不是上游原样。网易的协议在若干地方和上游不同：
PlayerAuthInput 的字段布局、BlockActorData 的 NBT 编码方式、子区块尾巴的结构，
都按实测结果调整过。

## 致谢

PhoenixBuilder 是最早把基岩版导入做通的实现，load1 的切分思路借鉴了它。
flowers-for-machines 的 NBT 分类型处理写得很清楚，signnbt 包是从它移植的。
protocol 层用 gophertunnel。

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
