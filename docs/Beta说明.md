# nc 1.0.1 beta 说明

## 版本
- 客户端启动横幅与 `--version`：`nc 1.0.1 beta`
- 本仓库为 beta 线；正式版基线代码为对比对象

## 安装（Termux / Linux）
```sh
curl -fsSL https://raw.githubusercontent.com/zhangjietao888/ncbuilder-beta/main/install.sh | bash
```
Windows 产物见 Releases 里的 `nc.exe`。

## 主要改动
- 导入：load1/reload1 断点保留到 NBT+自检成功后才清；片进度只前进；机器人回退上限 16 片（`NC_RELOAD_BOT_MAX_BACK`）
- 内存：`.schematic` 流式解析（解压到临时文件按片读）；10 片窗口预取，剩 2 片补 10 片；启动不整份扫描
- 终端：单行进度条（100ms 节流、按宽度截断），无刷屏；非 TTY 不打印
- 游戏内：移除 OP 检测；保留 `gamerule sendcommandfeedback false` + `gamemode 1`；gamerule 常驻，仅 `/命令` 需回执时临时切换
- 续导默认不自动执行；需要时加 `-auto-resume`
- 相对路径保存断点，三平台可迁移；临时文件任务结束即删

## 已知限制
- 告示牌文字、容器物品附魔/改名暂不支持
- Sponge `.schem` 仍全量解析（MCEdit `.schematic` 才流式）

## 测试环境
- 已实测：Termux / Android arm64
- 交叉编译：Linux amd64、Windows amd64（由 GitHub Actions 跑 build/vet/test，不做真机交互实测）
