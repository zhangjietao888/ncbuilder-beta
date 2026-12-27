# 方块实体 NBT 恢复审计（beta6 之后）

本文记录现状和后续工作边界，不把设计目标写成已经验证的能力。

## 离线基准：Standard_Attack_Sample5

`cmd/a/testdata/Standard_Attack_Sample5@[0,-64,0]~[133,-58,54].mcworld` 经 `building.Open` 读取后：

| 项目 | 数量 |
|---|---:|
| 区域 | 134×7×55 |
| 非空气方块 | 10903 |
| Palette | 151 |
| 方块实体 NBT | 899 |
| command_block | 82 |
| container | 523 |
| sign | 103 |
| other | 191 |

`internal/building/mcworld_exam_test.go` 逐条检查坐标范围、Raw 非空、小端 NBT 可解码、存在非空 `id`。该测试只保证**读入层没有丢 NBT**，不代表写入服务器后完整恢复。

进一步按原始 `id` 统计实际为：

```text
Banner 59, Barrel 106, BlastFurnace 4, BrewingStand 108, Chest 169,
CommandBlock 82, Comparator 32, Crafter 26, Dispenser 4, Dropper 4,
Furnace 4, HangingSign 53, Hopper 6, Jukebox 12, Lectern 70,
ShulkerBox 90, Sign 50, Smoker 2, StructureBlock 18
```

原始 `Items` 数组包含顶层槽位、潜影盒等嵌套物品与其它复合数据中的物品，共统计到8850条；其中8434条带 `tag`，5636条带 `display`，4660条含 `Lore`，657条含 `ench`。`TestStandardAttackContainerMetadataInventory` 固定这些数量和全部实体 ID，确保以后不会把仅恢复物品 ID/数量/数据值当成复杂 NBT 已完整恢复。

## 现有写入链路

- `cmd/a/nbtpass.go` 在方块阶段之后逐条 `SendBlockNBT`，没有统一的成功回执账本，也没有逐实体读回。
- 命令方块：旧格式 `CB` 使用 `CommandBlockUpdate`，源码始终设置 `NeedsRedstone=true`、`ExecuteOnFirstTick=false`，这是安全 staging，不是源设置的一比一恢复；标准包在该租赁服上的落库能力仍需按当前服务端版本重新核对。
- 容器：`internal/dial/blocknbt.go` 默认使用 `replaceitem block ... slot.container ...`，只能填物品 ID、数量、数据值（Damage）；虽会解析自定义名称、附魔，但默认分支并不使用这些字段，Lore、纹饰及其它 tag 也不保留。`NC_CONTAINER_LEGIT=1` 才尝试物品堆栈请求链路，代码注释表明游戏点击行为不稳定，不能直接改为默认。
- 告示牌：已有交互点击/编辑会话与 `BlockActorData` 分支，不能把它当成普通方块实体粗暴直写。
- 其他方块实体：现有路径依赖 `BlockActorData` 或特定分支；未知字段是否被服务端接受没有统一预检。

## 参考仓库可借鉴部分

`_t1/references/Minecraft-Command-Simulator` 的 `src/importer/plan.ts`、`runner.ts`、`nbt/mcstructure.ts`：

- 从 NBT 原始类型还原 states 类型；
- 在写包前把容器槽、物品 NBT、命令方块、告示牌、结构方块分别建模；
- 对不支持的字段明确列出降级项，而不是静默丢弃；
- 写入后通过服务端回包核验（其具体通道需另行适配，不能仅凭参考仓库断言网易当前服务端行为相同）。

该仓库明确不支持 `.mcworld`、`.schematic`、`.schem` 直接导入；它只能作为方块实体恢复层的参考。

## 后续实施顺序

1. 为方块属性引入明确的类型值（布尔、枚举字符串、整数），旧 NBT/表值只在入口归一化一次；命令序列化不再靠属性名猜测。
2. 为 `BlockNBT` 建立离线预检：按 kind 解码必需字段，统计可无损恢复、降级恢复、必须拒绝三类。
3. 容器复杂物品 NBT 不能静默降级为 `replaceitem`；应在计划阶段显式提示或尝试经实测接受的新通道，失败后保留回执。
4. 命令方块、容器、告示牌的写入结果需要逐坐标读回或服务端确认；缺失确认不得计入“完整恢复”。
5. 任何写入通道调整先做小规模实机探针，保留回滚；未确认前不更新版本号或正式 Release。

## 容器降级预检

新增分析器 `internal/dial/nbt_fidelity.go` 的 `InspectContainerNBT` / `ContainerFidelity.DegradationNotice`：只读 BlockActorData 的 `Items` 列表，统计总物品、带非空 `tag`、自定义名称、附魔、Lore、嵌套 `Items`。纯普通物品返回空通知；存在复杂 tag 时生成“仅恢复 ID/数量/Damage，将丢弃 N 件物品复杂 NBT”的明确说明。合成 NBT 测试覆盖各字段，并用考题存档验证全量8850件、8434带tag、657附魔、4660 Lore均被识别。

该预检已接入真实默认写入分支：只有最终确实走纯 `replaceitem`（包括实验通道失败后的回退）且物品带复杂 tag 时，连接才累计降级容器数与受影响物品数；默认以外的首个旧格式 BDX 物品列表、成功走 `FillContainer` 或整份 `BlockActorData` 的容器不计入。`load1` 在整份 NBT 趟结束后输出并记录本次新增的降级汇总，例如“N 个容器的 M 件复杂物品仅恢复ID/数量/Damage”。这是可见的降级告警，不会把未恢复的 NBT 宣称为成功；它没有改变写入通道，也不等同于读回验证。

同一汇总还区分另外两类边界：`NBTCommandStaged` 只统计实际经 `CommandBlockUpdate` 强制为“需红石、不首tick”的命令方块；`NBTUnconfirmed` 只统计直接/回退发送 `BlockActorData` 且只确认写包调用返回的方块实体（包括直接发文字的告示牌回退、通用未知实体与显式实验整份通道）。它们是会话累计，导入结束按本趟增量报告；重连后计数器归零时取新连接的值。写包返回不等于服务端已接受、落库或可读回，因此输出明确标注“尚无服务端读回确认”，不将其算作已验证成功。

读回比较层新增 `internal/nbtx/compare.go` 的 `CompareSubset(expected, actual, ignore)`：只比较期望快照里存在的字段，忽略调用方指定的运行时字段；复合键按排序输出稳定路径，列表保序，整数/浮点按数值比较以容忍解码器 int8/uint8/int32 宽度差异，并返回缺失路径和期望/实际值。测试覆盖命令方块运行时计数忽略、命令文本差异、容器嵌套物品自定义名称差异及缺失字段。该比较器目前是离线工具，还没有接入在线 NBT 接收端或宣称服务器已经读回。

整数比较进一步区分有符号/无符号：同为整数时用 `int64`/`uint64` 精确比较，只有混合浮点时才转 `float64`，避免超过2^53的实体ID/Long 低几位变化被浮点舍入掩盖；测试包含2^53相邻ID必须报告差异，以及不同语义的 int8(-1) 与 uint8(255) 不因位模式相同而误判相等。

服务端快照缓存 `internal/dial/actorcache.go` 修正为按坐标 upsert：同一坐标的新 BlockActorData 覆盖内存旧快照，达到容量上限后仍接受已有坐标更新，旧磁盘日志载入时也以最后一条为准。新增 `ActorCacheAt(x,y,z)` 返回拷贝、`ActorCacheRevision()` 在真实入站包创建/替换快照时递增，供调用方在写入前取基线、仅在修订号增加且同坐标出现新快照后才把数据交给比较器。服务端只在区块首次发送给连接时推实体，所以普通原地写包不会自动产生新修订；需要重新加载区块/重连并等待新包，本仓库没有把旧缓存当成写后读回。

## 外部参考资料（只读评估，尚未引入依赖）

- `neomega-importer`（Go）：方块转换调用 neomega-core 的运行时方块表并生成 `BedrockString()`；支持 schematic/litematic/mcstructure/nbt，不读取 mcworld。其放置器是并发 setblock+重试，未发现完整容器 NBT 恢复。本地缓存的 neomega-core v0.0.4 探针确认输入楼梯布尔类型时输出 `waxed_weathered_cut_copper_stairs ["upside_down_bit"=true,"weirdo_direction"=1]`，说明完整方块定义可生成类型正确的命令状态；也发现二值属性误填2会报错，接入前需转换输入值而非盲目透传。
- `ToolDelta`（Python）：`neo_conn.py` 的 `CommandBlockNBTData` 包含 Command/CustomName/TickDelay/ExecuteOnFirstTick/TrackOutput/ConditionalMode/Auto，`place_command_block` 通过 neomega 原生库传这些选项；包表确认 BlockActorData 服务端→客户端、CommandBlockUpdate 客户端→服务端。说明 nc 强制 NeedsRedstone=true/ExecuteOnFirstTick=false 是保守策略而非协议唯一能力。其封装中 `NeedRedStone=(not ConditionalMode)` 与 Auto 字段语义疑似错配，且仅看到命令方块接口，未发现完整容器 Items 写入 API；不能未经服务端读回就照抄字段映射。

## 受控在线写入与重新导出读回（2026-12-27）

经操作者授权，在租赁服远离开发现场的位置 `(60000,-60,60000)` 以 `--prefill=off` 导入考题 Standard_Attack_Sample5（不执行预清空），等待 NBT 趟结束，再用 nc `export` 重新导出服务端区域到 `_t1/live_probe_export/probe_readback@[60000,-60,60000]~[60133,-54,60054].mcworld`（93,883字节）。导出报告10903方块、899方块实体。入口侧临时构建输出：

- 461个容器的8434件复杂物品仅恢复ID/数量/Damage；
- 82个命令方块安全 staging（需红石、不首tick）；
- 161个方块实体只确认写包返回、无读回确认；
- 状态回执失败37条，其中辅助无对象5条不计建筑失败；未逐条归类其余32条，不能宣称全部命令服务端成功。

对导出 mcworld 的899条 NBT 解码并与源存档逐类统计：19种 actor 的数量全部一致。命令方块样本的命令文本原样存在（含特殊字符），读回字段显示 `auto=0 TrackOutput=0`，与 staging 相符。物品 ID 与槽位数量大部分仍在，但源8850件中8434件非空 tag，读回复杂元数据大量丢失：例如 Chest 源4270件/4051带tag/942改名/637附魔/403 Lore，读回仍4270件但自定义名0、附魔0、Lore0；Barrel 源1894件/1881带tag，读回1894件；ShulkerBox 源2304件/2292带tag/570改名/2286 Lore，读回2304件但改名0、附魔0、Lore0。部分槽位 tag 是服务端自行补的最小字段，不能据此认为原 tag 恢复。

因此默认 replaceitem “发送完成/槽位物品数存在”不等于复杂 NBT 保真；命令文本可随安全 staging 写入，但其设置并非原样自动模式。本次导出是读回证据，不保存进 Git 仓库，也没有把在线探针写入自动化默认流程。

## 整份容器 BlockActorData 实验的受控对照

随后用单独诊断进程设置 `NC_CONTAINER_NBT=1`，在同一测试区域的另一段 `(60200,-60,60000)` 以同样 `--prefill=off` 导入同一考题，不更换发布默认。入口报告10903方块，并只输出“82个命令方块安全 staging；684个方块实体仅确认写包返回”（523个容器 + 161个其它未确认实体），不再出现容器 replaceitem 降级告警，说明实验分支确实被选中。

重新导出 `_t1/live_probe_export/direct_readback@[60200,-60,60000]~[60333,-54,60054].mcworld` 的报告却只有9910个方块、790个带NBT方块实体，文件14.1KB；同样几何范围的默认通道导出为10903方块、899实体、93.9KB。也就是说整份直写不仅没有建立可靠落库证据，导出读回还显示方块及实体数量显著少于源/默认通道。可能涉及服务端拒绝或清理不完整 actor NBT，具体原因未定位。结论：`NC_CONTAINER_NBT` 不得设为默认，也不能以“写包返回成功”当作复杂物品恢复成功；实验后已停止该进程并恢复不带实验环境变量的普通诊断实例。两段在线测试区均保留用于对照。

进一步按 actor ID 对照：其余16类数量全部一致，缺失集中在 Chest（169→127，少42）、ShulkerBox（90→50，少40）、CommandBlock（82→55，少27），合计正好少109条。并非所有写入都失败，也不是单纯导出文件小；具体哪些坐标/原始 NBT 字段触发服务端丢弃尚未定位，后续应从这三类中选取最小单件样本逐项删字段定位，而不是整份全量试写。

## ItemStackRequest 交互容器路径的在线尝试

在第三段测试区 `(60400,-60,60000)` 用单独诊断进程启用 `NC_CONTAINER_LEGIT=1`，仍只对考题执行 `--prefill=off`。方块阶段报告10903块完成，随后进入 NBT 容器交互时立即出现“服务端中断：导入速度上限下调到4200块/秒”，之后至少15秒状态无进展；无服务端成功回包可作导出核验。为免持续阻塞/断线循环，已终止该实验进程（未得到可导出的恢复结果，不能把此区当成完整恢复样本），并恢复不带实验变量的普通诊断实例。该结果与 containerfill.go 注释“当前服务端对点击不响应且会断连，导入会卡死”一致：ItemStackRequest 方案目前在当前租赁服不具可用性，不能设为自动回退或默认。

## 属性类型来源审计

对内嵌 `internal/blockmap` 的原始运行时映射逐项检查发现：楼梯、灯笼、门、木桶、干草块等属性默认值被生成成裸整数（`%#v` 为 `0x0`），布尔/枚举/整数类型信息已在映射生成阶段丢失。因此不能仅凭 `map[string]any` 的 Go 值类型判断该用 `true/false` 还是十进制整数。

本地后续修改（未发布）新增 `bedrock_property_types.go`：显式 `BooleanStateProperty` 声明在映射载入时把已知布尔属性恢复成真正的 Go `bool`，`CompleteBedrockStates` 因而把数字/字符串输入归一为布尔，最终序列化输出 `true/false`；`*_bits` 多点位字段仍保持整数。回归测试锁定楼梯、活板门位、木桶、灯笼、干草块的映射类型以及杠杆状态，最终序列化层继续兼容尚未覆盖的旧调用输入。

## 历史命令方块抓包：网络 NBT 与持久化 NBT 的编码不同

重新离线解码旧 `nc-src/.probe/nbtsamples`：导出 mcworld 内 Actor Raw 使用 `nbt.LittleEndian`（开头 `0a 00 00`），而历史包片段实际是 `nbt.NetworkLittleEndian`（varint 字符串长度）。换用正确编码后命令方块样本可解出完整 Compound，不是损坏 NBT。已将4条代表样本复制到 `internal/nbtx/testdata/historical_actors` 并新增 `historical_command_samples_test.go`：验证 `auto`、`LPRedstoneMode`、`LPCondionalMode`、`ExecuteOnFirstTick`、`TrackOutput` 可独立取值，命令正文精确保留（含特殊 Unicode 字符）。不能从 ConditionalMode 推导 Auto/NeedsRedstone，也不能把三个设置混成一个布尔。样本中的历史 TickDelay 曾出现516/233/522/1568/2018等异常值，`conditionMet`与`auto`并非恒等；它们只证明服务端回报字段的编码与独立性，不证明旧实验写入正确。尚未据此改动生产 staging。
## 可选命令方块原字段模式（未在线验收，默认关闭）

源码新增仅由 `NC_CB_EXACT=1` 启用的 raw 命令方块映射：`auto`/`Auto`=1 映射为无需红石，否则需要红石；`ExecuteOnFirstTick` 按源字段；`LPCondionalMode` 为旧键回退；`LPCondionalMode/conditionalMode`、`TrackOutput`、`TickDelay`、`CustomName`、`Command` 独立保留。默认未设置环境变量时仍强制安全 staging 并计入 staging 计数；精确模式下不把未强制改写的方块计入该计数。该模式只有历史网络样本解码和编译回归支持，尚未在租赁服做导出读回验收，不能宣称已可发布或默认启用。
## 默认通道导出对照：旗帜、告示牌、改名

对受控默认导出 `probe_readback` 与源考题逐字段解码：Banner实体数59对59，但源有Base/Patterns/Type且130个图案层；读回只剩 `id,x,y,z`，图案层0。告示牌实体103对103，但源有52段非空文字（24种不同文本），读回FrontText/BackText虽出现61对61个结构，Text非空精确匹配0/52，颜色/发光/格式化也回到默认。非空CustomName源332个actor，读回仅19个。结论：当前默认通道连旗帜图案、告示牌文字和大多数实体自定义名称也未保留；此前“899实体数量一致”只证明壳存在，不代表这些元数据保真。这些是需要优先重做的真实缺口。