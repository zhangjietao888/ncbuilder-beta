# nc 1.0.1 beta 更新说明


## 概览

- 变更文件：20 个；新增/删除：13 处
- 版本号：`nc 1.0.1 beta`（启动横幅 / `--version`）

## 主要改动（最终状态）

### 一、导入可靠性（load1 / reload1 / load 兜底）
- reload1 复用首次解析结果，解析只做一次；断点保留到 NBT+自检成功后才清
- 片进度只前进不后退（自检补导不会把进度改小）
- 机器人位置回退上限 16 片（`NC_RELOAD_BOT_MAX_BACK`），且不写回片计数器
- stop 在解析/退避/重连阶段尽快生效；自动续导需显式 `-auto-resume`
- 自动续导与旧任务退出竞态修复（失败保留标记，下轮重试）

### 二、内存与解析
- .schematic 流式解析：解压到临时文件后按片读取，内存不随文件增长
- 10 片窗口预取：剩 2 片时补 10 片；load1/reload1/load 兜底线共用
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
