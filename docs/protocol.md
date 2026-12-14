# Initial protocol boundary

One decoder per transport session, with the profile known before receiving
bytes. Do not guess a legacy or newer format from the same live stream.

| Profile | Layout | Total |
|---|---|---|
| Legacy | header / address / command / 32-bit words / CRC / tail | 10 + 4N |
| Length and sequence | header / total length / address / command / sequence / 32-bit words / CRC / tail | 14 + 4N |

All fields except words use two bytes; words use four. The total includes
its own two bytes and the CRC and tail. The cap is 512 bytes; the largest
valid newer frame is 510 bytes (124 words). Legacy frame lengths must be
specified for every recognized command. CRC coverage in this profile is
header through data, with a little-endian CRC result. Numeric fields in
the demonstration profile are little-endian. The actual device profile
must be built from agreed, separately obtained known-good frames.
CRC checks corruption, not authentication.

The synthetic CLI uses header A5 5A, tail 0D 0A and CRC-16/MODBUS. These
are invented fixture settings, not manufacturing defaults. Each datagram
must contain one complete frame. TCP partial candidates expire on a
wall-clock assembly deadline; invalid candidates restart by shifting one
byte, and a terminator inside data never cuts a valid length-delimited frame.

Never present a buffered old reply as a new application result. Future
control transport must limit retries to a single authenticated live
session, deduplicate a stable request, and not replay old commands across
disconnects or device resets. Delivery is not application. A later value
read is not proof the old command applied. Start with synthetic devices
and a reversible value setter only.

Try the local decoder with this synthetic packet:

    printf '%s\n' 'a55a12000b0007000000440d0a331d430d0a' | go run ./cmd/framecheck

## Trial field mapping

A profile is keyed by ID and a positive revision. Its word count must match
the telemetry payload exactly. Each field specifies a zero-based payload-word
slot, stable ID, display label, type and optional numeric scale and offset.
The supported types are unsigned/signed 32-bit integer, finite IEEE float32
and strict 0/1 boolean. Non-finite results and invalid fields reject the
whole projection rather than silently writing a partial sample.

The demo applies independent mappings to its TCP and UDP synthetic streams.
The preview API accepts an optional draft in memory, but cannot commit it.
In-memory compare-and-swap tests cover the future save boundary: a label
may change without changing field identity, while wire position, numeric
type, conversion and unit require a new field ID. Neither this registry
nor its sample dashboard is a replacement for the persistent configuration
and permission service.

### 自定义合成遥测帧演练

本机页面的「自定义遥测帧演练」可填 2 字节帧头和帧尾、小端或大端、指定地址、命令字、
载荷字数和字段配置。每个字段占用一个既有的 4 字节载荷字，可解释成无符号整数、有符号整数、
32 位浮点或开关，并可对数字应用倍率和偏移。V2 总长度、地址、命令、序号、载荷字、
CRC 数字值使用同一字节序；旧帧按配置命令和字数定长。CRC 固定 CRC-16/MODBUS，
校验从帧头到 CRC 之前；接收序号非零的 V2 帧不会被预览为遥测。

示例包含不同地址、命令字和 3 种数据类型，预期为温差 −5.5°C、温度 25.5°C、运行开。
报文必须恰好一帧，地址必须匹配。此页面不保存模板、不连接终端、不入库，也不控制设备；
任意长度域、8/16 位字段、自定义 CRC 和实际硬件协议仍不属于此功能。

通过本机 PostgreSQL 实验模式和显式操作密钥，可以把经过合成报文验证的模板保存到
本机目录。每个地址只能创建首个不可替换的版本，至多 8 个，不能占用内置地址 101/202。
只存模板字段，不存验证报文字节。这一步不创建终端、不接入网络、不启用控制；已保存
不等于已开始采集。备份随试验应用 schema 保留目录。

可选实验入口：保存旧版合成模板后，以 PostgreSQL 操作员模式重启，附加
`-synthetic-udp-address 404`（把 404 换成该模板的地址）。终端输出临时本地 UDP 端口；
只绑定 127.0.0.1，只收该地址、匹配命令字和 CRC 的一整帧。消息按模板版本写入
PostgreSQL 标准历史表，不参与下行、不会回复或自动重发。可选映射到自建表，内置
TCP/UDP 演示不变。每次启动显式开启，不由保存或恢复模板自动打开。
操作员可读取 `/api/lab/wire-ingress` 查看本次进程处理的入库、拒收和失败数量；这些
数字不包括进入程序前丢失的 UDP 数据包，不代表吞吐或可靠送达。

在同一个本机实验台，已通过显式启动安装的自定义终端会出现在「配置设备入库映射」和
「查询自建表与导出」的终端列表中。先新建表、选择同类型的字段映射，再发送下一帧。
只保存模板但从未安装的终端不是数据源。标准历史和相应自建表在同一个事务内写入；
旧帧不回填，未映射字段为空，真实开关值 false 不会写成空。关闭采集后，已入库记录
和映射仍能查和导出。

新版模板对应 `-synthetic-tcp-address 303`，可和旧版 UDP 404 一起在本机实验运行。
TCP 每条连接独立拆帧，接收合法拆分和合在一起的帧，最多四个连接，半帧有时限，
空闲连接会关闭。只允许所选模板的上报，不回任何数据，也不传控制命令。分别用
`/api/lab/wire-ingress?transport=tcp` 和 `?transport=udp` 查状态；拒收计数以错误/过期
候选为单位，未服务的 TCP 会话另计。以上不是 TCP/UDP 送达保证，也不是可对外监听的接口。

看板的终端选项来自已安装的数据源目录。已安装的自定义 TCP/UDP 终端可使用各自的
数值字段创建统计卡；只保存模板而未安装时，卡片不会保存。已保存的旧看板不清空，
重开应用后会用实际数据库样本重新计算。自建表汇总允许同时展示两台内置终端及最多
八台自定义终端；没有实际数值的行不作为样本计数。

查询自建表后可按同一次快照查看数值趋势。选定起止时间（最长七天，含起始、不含截止），
选一个数值字段，再点「查看趋势」。按 UTC 起始对齐至多 48 个时间段，末段可能较短；
每点是该段实际数值的平均值。无读数和仅有空值的时间段都不画点，不跨缺口连线。
展开下方明细可以区分空值记录与无记录；真实的 0 仍显示。超过 20,000 条记录会要求
缩短时间，不截断结果。新入库数据需重新查询，翻页不会偷偷更新旧统计或趋势。

也可从本机操作员页面启动与停止仿真，而不必重启进程或输入命令行。先保存模板，再在
「启动自定义采集」读取目录、选中设备并确认启动。协议由已保存的模板决定，不接收
客户端指定的主机、端口或协议覆盖。停机需要最近读到的那次采集标识；过期页面不会
误停同地址重新启动的监听。停止一条链路不会停另一条；历史和映射都保留，不会在
程序重启时自动开启。页面此时只启动收包监听，不会生成样本，也不下发任何设备指令。

在「启动自定义采集」选中运行中的实例后，可以粘贴一帧该模板的合成上报，点
「手动送出一帧」。该按钮不生成数据、不改报文、不下发指令；收件端只能是当前实例的
本机端口。每条监听两次发送至少间隔半秒，无自动重试。页面的「已送出」只表示本地
写操作成功，数据库是否写入请重新查询确认；其他样本的计数变化不是这一帧的回执。

从空实验库复核完整流程：对 303 和 404 分别「预览字段 → 验证并保存模板 → 启动所选
仿真采集」。新建一张自建表，把两个终端的数值字段各自映射到数值列，再分别手动送出一帧。
在「查询自建表」按终端筛选，应分别看到 25.5 与 17；加上包含入库时刻的 UTC 起止时间后，
同一快照的趋势和 CSV 应一致。先完成入库映射再发样本，未映射的旧数据不会回填。

本机可另开只读账号，用于模拟两位操作员只查看各自的终端。仅在 PostgreSQL 操作员模式
设置进程环境变量 `DW_LAB_VIEWERS`，内容是最多八条 `{key,dataset,device}` 配置的 JSON 数组。
每个账号使用独立随机的 64 个十六进制字符密钥，只允许一个明确存在的表与一个设备地址，
不允许通配或继承操作员权限。不把配置放进仓库或启动日志。启用后，旧公共演示读数也需要
操作员密钥；只读账号只能使用 `/api/viewer/scope` 和只读的 query/export/summary/trend。
导出、翻页、统计与趋势的快照只对签发给的账号有效。该模式是同一本机合成数据库内的
应用层权限，不是生产登录、租户隔离或远程 TLS。启用时必须另外配置
`DW_LAB_READ_POSTGRES`；查看 [只读数据库账号部署与授权](lab-install.md#只读数据库账号)。
启用后打开 `/viewer`，输入该只读密钥即可查看授权终端。密钥只在当前页内存中保留，
点「退出只读」或关闭页面后清掉；页面不会保存密钥、外发数据或提供写入按钮。

### 看板排版

读取设备看板后，可把最多六张卡片逐张前移、后移，或切换半宽与整行，再点「保存排版」。
桌面用两列，窄屏按同一个顺序显示单列。排版与卡片的数据筛选、统计方式分开保存。
新卡片默认半宽，追加到已经保存的顺序末尾。旧库升级保留原始卡片，用默认排版直到手动保存。
另一个页面已改过布局或添加卡片时，旧页面会收到冲突提示；先刷新再重排，不覆盖别人的修改。
本机维护者的异库备份可带走已保存的排版，不保存浏览器里的未提交改动。

### 本机现场示意

「现场示意图」用 12 列 × 8 行的空白格标记模拟终端；列从左数、行从上数，范围均从 1 开始。
先读取，再选择已安装的模拟终端，填写列和行，点「暂设位置」。同格不能放两台。也可将所选
终端的位置移除，恢复为「位置未配置」。预览和放弃改动不会写库，点「保存示意图」才生效。
位置随本机试验库备份恢复；不表示终端在线、设备经纬度、真实 GIS 底图或自动定位。

## 本机自由画布布局
画布布局与现有网格看板分开保存。只允许引用已经保存的数值卡，不允许配置
设备命令、外部地址或自定义脚本。画布为 100×60 个布局单位，每张卡的宽高
至少 16×10，最多六张，边界可相接但不能重叠。操作员保存时携带布局版本和
卡片版本。原卡片被修改后，画布不自动采用新来源，须显式重新确认；
旧布局保留，不展示旧值来掩盖来源变化。
从操作页「自由画布」读取布局，选中已保存的看板卡片加入，点击画布中的卡片编辑坐标和宽高后，
点击「保存画布」。宽屏也可用鼠标拖动卡片；拖到重叠位置不改变草稿，按 Esc 可取消当次拖动。
无效坐标、重叠、来源变更或版本冲突不能直接保存；放弃草稿不写入数据库。
窄屏按上到下、左到右以单列显示，同样可用数值输入，坐标不会因此被改写。
读数是手动刷新时的快照。看板卡片编辑后须重新读取画布；工作台不会将另一台设备作为替代。
