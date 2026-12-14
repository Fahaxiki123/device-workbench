# DeviceWorkbench 本机仿真包

这不是生产安装包，不需要管理员权限，不装服务、不改防火墙。只使用 IPv4 回环和
模拟终端。不要将本包对外转发，也不要连真机或业务数据库。

## 准备与启动

1. 解压对应系统的 ZIP 到新目录。Windows 选 `windows-amd64`，Linux x86-64 选
   `linux-amd64`。上线前从可信发布页得到校验和，核对 ZIP 的 SHA-256。Windows 可用
   `Get-FileHash -Algorithm SHA256 <压缩包路径>`，Linux 可用 `sha256sum -c SHA256SUMS`。
   `build.json` 还列出提交、Git 树、Go 工具链及各文件校验和。校验和不是数字签名。
   解压前还可从**已确认的源码**获取 `tools/verify_lab_bundle.py`，用 Python 3.10+
   执行 `python tools/verify_lab_bundle.py <ZIP> --target windows-amd64 --expected-sha256 <可信校验值>`。
   Linux 使用 `linux-amd64`。它不解压或运行应用，只核对 ZIP、允许的包内文件及各文件摘要。
   可加 `--commit`、`--tree` 核对已知源提交和树；只比较来源标识，不代替签名或实机验证。

2. 在解压目录开终端。Windows PowerShell 运行 `.\device-workbench.exe`，
   Linux 运行 `./device-workbench`；若解压器没有保留权限，先给该文件加执行权限。
3. 打开程序打印的本机 `127.0.0.1` 链接。默认只使用内存数据，停止后清空。
   `Ctrl+C` 停止，不会自动重启。

## 本机 PostgreSQL 试验

包不附带数据库，也不会安装 PostgreSQL。另准备本机 PostgreSQL 16 里的独立、空白
`dw_lab` 数据库和有密码的专用库账号。把本机连接信息临时放在
`DW_LAB_POSTGRES` 环境变量，启动程序时带 `-postgres-lab`。只能使用
`127.0.0.1`，不是生产连接示例。要用配置写入、看板编辑和模拟控制，再加
`-edit-lab-profiles`，并事先在该进程环境提供随机 32 字节的十六进制
`DW_LAB_OPERATOR_KEY`。操作密钥只在相应页面输入，不放到 URL、文件或截图。
退出后清除本终端设置的试验变量。不能把本流程用在任何现有业务库。

## 安装前只读检查（可选）

设置上述环境变量后，PowerShell 执行
`.\device-workbench.exe -postgres-lab -edit-lab-profiles -check-lab-config`；
Linux 把程序名改成 `./device-workbench`。这一步只检查单机 PostgreSQL 16 和操作密钥格式，
不启动网页、采集或迁移，也不输出连接串、密码或业务数据。不支持同时检查 scoped reader。

报告 `empty_not_initialized` 代表空试验库可进入正常启动步骤；`recognized_schema`
代表识别出了现有版本的迁移标记和关键表。两者都不是采集或完整权限验收。
返回报错时先核对当前是独立的 `dw_lab`，不要删除原库；如发现缺表或迁移校验不一致，
先备份并在单独的试验库恢复或升级。已有实例占用时先按正常方式退出它再检查。

## 维护者打包

在**没有未提交改动**的 DeviceWorkbench Git checkout，用 Python 3.10+ 和
与 `go.mod` 匹配的 Go 工具链，预先把 `go.sum` 锁定的依赖准备到 Go 缓存，
运行 `python3 tools/build_lab_bundle.py /绝对路径/一个尚不存在的目录`。
打包阶段离线，不读取运行数据、环境配置文件或密码，不自动更新依赖。
只有出现 `SHA256SUMS` 才是完整的成品目录。Windows 交叉编译不能代替实机验收。

## 合成数据备份与异库恢复（维护者）
使用仿真包附带的 `lab_backup.py`、Python 3.10+ 和 PostgreSQL 16 客户端工具。仅支持明确指定的
IPv4 回环端口、专用账号和独立试验库 `dw_lab`。在当前终端通过
`DW_LAB_BACKUP_PASSWORD` 环境变量提供对应账号密码，不写进命令、文档或备份。

```text
python lab_backup.py --pg-bin <PG16的bin目录> --port <源端口> --user <专用账号> backup <新备份目录>
python lab_backup.py --pg-bin <PG16的bin目录> --port <备用实例端口> --user <专用账号> restore <已有备份目录>
```

备份覆盖四个应用 schema 中的配置版本、自建表、看板和已写入历史。
它不是全库或整机备份：不包括数据库账号/密码、桌面进程操作密钥、外部配置、应用
进程内事件或未入库数据。备份含合成历史明细，应限制访问；Windows 上请放在只有
操作者可访问的目录。完整目录应同时含 `lab.pgdump` 和最后写出的 `backup.json`。
校验和仅用于发现损坏，不验证发布者。仅恢复自己用本工具生成且一直可信保管的文件。

恢复前可先执行 `python lab_backup.py verify <已有备份目录>`。这一步不需要数据库客户端、
连接参数或密码，只检查清单、归档文件头、字节数和 SHA-256。不运行归档内容，也不检查
数据库表或数据。显示 `restoreVerified: false` 是正常的，必须实际恢复到备用库才算演练通过。

恢复端必须是单独的本机试验 PostgreSQL 实例和新建空白 `dw_lab`，恢复期间不运行
网关或其他写入程序。不会覆盖原库，也不会传递旧库的权限；数据库恢复在一个事务中完成。
恢复后用新的密钥启动，人工核对自建表、历史和看板再试用。若验证失败，不启用该备用库。
本流程不是生产备份、自动切换、增量归档或数据无损承诺。

在 Linux 开发机可用 `python -B tools/test_lab_backup.py <PG16的bin目录> <PG16的share目录> <已构建网关绝对路径>`
重复验证。该测试新建并清理隔离的本机临时集群，不读现有业务库。

## 只读数据库账号

这一步由实验库维护者执行，不是普通操作员的业务配置。正常采集、建表及维护继续使用
`DW_LAB_POSTGRES`，启用网页只读账号时另外设置 `DW_LAB_READ_POSTGRES`。两者须指向
同一个 IPv4 回环端口、同一个 `dw_lab`，但登录身份不同。用独立随机密码，不在仓库、命令
历史、可见日志或截图里写入实值。应用会拒绝 owner 同名、角色继承、管理标记、数据库或
schema 创建权或实验表写权限；启动错误不打印连接串。没有只读权限时接口返回不可用，不回退到 owner。

先启用正常操作员模式，创建要授权的表，然后由维护者根据目录确定表号。下面以已创建
`dataset_1` 为例。执行下列授权后，用 PostgreSQL 的 `\password dw_reader` 交互设置新随机密码，再配置连接串。
可以为明确批准的第二张表单独授权，请勿使用 `ALL TABLES` 或默认授予未来表。

```sql
CREATE ROLE dw_reader LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;
GRANT CONNECT ON DATABASE dw_lab TO dw_reader;
GRANT USAGE ON SCHEMA workbench, workbench_lab, workbench_lab_data TO dw_reader;
GRANT SELECT (site_id, address, revision) ON workbench_lab.wire_template TO dw_reader;
GRANT SELECT (site_id, device_id) ON workbench.device TO dw_reader;
GRANT SELECT (site_id, profile_key, revision, definition) ON workbench.profile_revision TO dw_reader;
GRANT SELECT (site_id, dataset_key, dataset_number, definition, schema_revision)
  ON workbench_lab.dataset TO dw_reader;
GRANT SELECT ON workbench_lab_data.dataset_1 TO dw_reader;
```

如果由老 PostgreSQL 版本或非默认脚本建库，请先让维护者确认 `PUBLIC` 没有共享 schema
创建权或实验表写权限。数据库角色按表隔离，**同一张获准表中的各设备行由应用层授权隔离**。
只读页面首次查询后可按授权表内的数值字段筛选、排序；「未记录」与实测 0 分开。
更改条件必须重新查询；分页、导出和趋势只使用同一授权查询的凭据。

不要把 PostgreSQL 密码交给网页使用者，也不要把这个本机实验模式直接作为公网或多租户方案。

## 本机故障排查

操作员页面的「本机运行检查」区分数据库能否连接、两台内置模拟终端本次启动后的近期入库、
各自定义监听本次启动后的入库／拒收／失败计数、最近一帧成功入库的上报时间，以及只读账号授权。
没有成功上报时不显示时间；已有时间并不代表终端目前在线。没有近期样本时不会把「能连接」说成「采集正常」；只读检查也不会读取行、
发送帧或代替真机及浏览器验收。只读授权缺失时核对上节的目录列与目标表授权，不要改用所有者账号。

实验库故障后，数据库恢复连接不等于采集已经恢复。先检查本机 PostgreSQL 服务、剩余磁盘与
专用库状态，并通过自建表查询确认停止前的数据仍可读。然后正常退出并手动重启试验程序，
重新检查运行状态。自定义仿真监听重启后默认关闭，需由操作员重新选择并开启；不补发历史命令，
也不保证故障期间的未入库样本。恢复演练请使用独立试验库和备用实例，不要覆盖原库。

## 可重复持续采集验证（Linux）

从干净构建目录或解包目录取本机仿真实验程序，使用源码仓库的测试脚本：

```text
python3 tools/test_lab_backup.py <PG16-bin> <PG16-share> <本机仿真程序绝对路径> --soak
```

测试自建临时 PostgreSQL 和本机监听；不接收第三方主机目标，不发送下行命令。
在两种协议各发 32 帧，每一轮相隔至少 550 毫秒，逐轮确认持久化计数。
同时查询，核对分页、定格快照、统计、趋势样本数及 CSV，逐值检查是否重复或串设备。
报告中的耗时是合成样本在本机的观察值，不能代表 200 台真机、公网延迟或吞吐上限。

## 普通操作员验收

准备好空试验库后，按[两台模拟终端无代码验收单](lab-operator-checklist.md)
实测网页建表、模板、入库映射、趋势、导出和模拟回执。

## 离线经纬度示意（仅合成坐标）

启用本机操作员后可手工输入十进制度坐标（最多六位小数），再显式保存或移除。
自带合成范围是东经 10.000000～10.120000、北纬 45.000000～45.080000，
使用 WGS84 的经、纬轴顺序，北在上、东在右。范围外拒绝，不钳制到边界，
没有点位就显示「位置未知」。相同坐标的多个终端合并显示数量，列表仍单独显示。
配置与普通现场网格分开，并随实验库备份；不查询定位接口或加载互联网瓦片，
也不提供真实底图、距离测量、导航或设备定位。

## 用前后两版程序演练升级（Linux，维护者）

用已经核对过来源的两份 DeviceWorkbench 本机仿真程序，先在空的临时库运行
**早于查询预设功能**的版本，再把它的备份恢复到另一个空临时库，并在那里启动新版：

```text
python3 tools/test_lab_backup.py <PG16-bin> <PG16-share> <新版程序> --prior-gateway <旧版程序>
```

脚本只使用自己启动的本机临时 PostgreSQL 集群，不读取配置环境里的业务库；
核对旧表和原始样本、映射与看板配置保留，旧查询凭据失效，新功能可用。
最后打印两份程序的 SHA-256 和保留记录数。升级的是**恢复出来的副本**，
不是原库；不要把实验结果当成带业务数据的原地升级或自动回滚保证。
