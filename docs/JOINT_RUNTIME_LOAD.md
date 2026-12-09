# 联合运行验收

夹具运行独立构建的正式 Server 和真实 `Client.Run`。合成数据只用于主机指标和历史语料。每个节点按 15 秒采集和上报，三个 TCP 目标按 60 秒执行。HTTP 观测先失败后恢复，默认通知发送器在隔离网络中经历拒收和恢复。验收还要求五个实际渲染的页面、Agent 重连、同库重启、队列排空，以及逐条核对报告、封套、回执与入库结果。

自用验收先跑 5 节点短测，再跑 20 节点短测。两次通过后，用同一冻结源码跑 20 节点连续 24 小时。源版本、运行时、目标、数据密度、准备与测量窗口、资源和故障时间须一并保存。参考环境为 2 vCPU、2 GiB、SSD。概览 P95 须低于 500 ms，稠密 30 天历史 P95 须低于 2 s，Server 采样峰值 RSS 须低于 700 MiB。记录全年历史查询供诊断，保持原有 30 天和一年保留层覆盖。

## 运行准备

1. 确认当前测试机、挂载点、可用内存和磁盘。稠密数据在实际夹具卷检查每节点 500 MiB、每节点每小时积压 1 MiB，加 8 GiB 空闲下限。备份、老化和失败样本保留须按实测高水位另计。一次只启动一轮。
2. 在冻结检出编译 `go build -o /absolute/joint-server ./cmd/server` 和 `go test -c -o /absolute/agentclient.test ./internal/agentclient`。保留源码摘要、可执行文件摘要及相同检出的脚本。Linux 需 `unshare`、`ip`、systemd/cgroup v2。五页面模式需要已安装的 Playwright 与浏览器。
3. 用本轮专用绝对路径设置 `MYPROBE_TEST_LOAD_OUTPUT`、`MYPROBE_TEST_LOAD_PRIVATE_FIXTURE_DIR`、`MYPROBE_TEST_LOAD_PROCESS_LOG_DIR`。私有目录先以 0700 创建。记录所属单元、进程和 cgroup，便于中断后检查。
4. 设置 `MYPROBE_TEST_LOAD_NODES=5`、`MYPROBE_TEST_LOAD_DURATION=5m`、`MYPROBE_TEST_LOAD_HISTORY=year`、`MYPROBE_TEST_LOAD_RECONCILE=1`、`MYPROBE_TEST_LOAD_BROWSER=1`、`MYPROBE_TEST_LOAD_SYSTEMD=1`，并显式给足 `MYPROBE_TEST_LOAD_TIMEOUT` 和外层监督器预算。准备窗口、实际测量窗口和排空分开计时。随后执行 `sh scripts/run-joint-load.sh /absolute/agentclient.test /absolute/joint-server`。脚本用 root 创建无外网路由的新网络命名空间，内部执行真实启动失败取证和负载测试。
5. 第二轮节点数设为 20，使用新输出目录。长测时指定 `24h` 测量时间，外层预算覆盖最长两小时准备、24 小时测量及收尾，例如 27 小时。独立运行分别记录条件，保留每轮终态。

拒收接收端和 Go WebSocket 订阅模式用于有限组件检查。拒收模式关闭自动版本查询，使本机检查只接触自有测试端点。正式验收使用隔离通知接收端与五个渲染页面。在线备份重叠是单独的有界检查，设置 `MYPROBE_TEST_LOAD_BACKUP=1`，要求稠密年历史、回执核账和 3 至 15 分钟测量窗口。

启动日志记录待恢复、打开数据库和初始保留任务的开始、完成和耗时，以及 HTTP 监听开始。健康接口仍负责判断服务是否就绪。夹具将有界原始日志和启动终态放入私有目录。运行前的负例将目录用作数据库路径，核对实际 Server 以退出码 1 结束，并留下数据库打开阶段已开始但未完成的记录。

## 可选的私有 GC 诊断

需要区分 Go 堆变化和进程 RSS 时，可在冻结本轮配置前设置 `MYPROBE_TEST_LOAD_RUNTIME_GC_TRACE=1`。开关只由测试驱动读取，要求既有的 POSIX 0700 私有日志目录；Windows 和缺少私有目录的配置会拒绝运行。驱动向每个实际 Server 子进程传入唯一的 `GODEBUG=gctrace=1`，直接启动和 systemd 模式一致；不改 Server 二进制，不设置内存目标或 GC 周期，不强制应用执行 GC。

普通模式保持每进程 1 MiB 日志上限。启用 GC 诊断后上限固定为 32 MiB，原始日志可能含合成凭据，仅保存在 0600 私有文件。每个 Server 生命周期关闭并排空输出后产生同名 `.closeout.json`，记录实际 Server PID、已核对的 systemd 单元（如适用）、关闭状态、实际字节、上限、丢弃字节和写入错误。首次就绪的 `.startup.json` 不能代替这份最终记录。测量汇总记录 `RuntimeGCTrace`，并绑定采集源码摘要。磁盘预算须计入重启前后各一份日志上限。

关闭后执行 `node scripts/review-joint-gc-trace.cjs /absolute/private/server-....log`。工具核对终态及完整字节、连续 GC 序列、运行时相对时间和当前格式，输出摘要和输入 SHA-256，不输出原始日志、凭据或私有绝对路径。日志截断、写入错误、缺终态、序列缺口或格式不支持均拒绝复核。Go 的 trace 格式可能随工具链变化，当前堆数值以 MiB 为粒度；没有 GC 的区间没有新的活跃堆观测。另须用 PID、启动时钟及可执行文件摘要匹配外部 RSS 观察器，不拼接不同进程。

这些数据仅补充归因。必须保留总 RSS、匿名/文件/共享页、原始峰值和完整稳态标准；解析成功、低活跃堆或诊断代码自己的 GC 测试均不授予容量或稳态通过。公开汇总不包含私有原始日志。

## 逐请求取证

`joint-api-requests.jsonl` 每行对应测量循环的一次请求。`endpoint` 标明概览、健康、30 天或一年历史。历史请求的 `node` 是本轮从 1 开始的合成节点编号。`started_ns` 是相对测量开始的单调偏移，`headers_ns` 记录收到响应头时的耗时，`elapsed_ns` 包含响应读取。失败样本保存状态及有限错误分类。文件只写这些诊断字段。

JSON 汇总中的 `APIRequestTrace` 绑定记录数、字节数、上限、SHA-256 和同步关闭状态。逐请求耗时使用计算原有分位数的同一计时值。按节点编号和查询范围查看尾部样本，结合资源时间线、封套证据和已知故障窗口分析。写入出错或证据不完整时验收失败。健康排空和周期服务状态查询另记，分位数仍对应原测量请求集。

关闭运行后，将汇总 JSON 与逐请求文件放在同一证据目录，执行 `node scripts/check-joint-api-trace.cjs /absolute/joint-load-result.json`。核验工具对照原字节摘要、记录数、失败数和各接口的 P50/P95/最大耗时，并给出每个历史范围内各节点最慢请求的行号。核验通过表示逐请求记录与汇总相符，性能验收仍按汇总中的 SLO 和其他门槛判断。

结束时核对本轮 Server、Agent、浏览器、控制进程与 cgroup 都已退出。systemd 命令或采集包装器非零退出不能因 Server 单元已停止而视为成功；停止命令超过原 20 秒等待期限同样使 Go 测试失败，原停止和退出期限不变。

显式设置 `MYPROBE_TEST_LOAD_PRIVATE_FIXTURE_DIR` 时，Go 成功和失败均保留完整的自有夹具目录，包括 DB、WAL、SHM 和其他侧文件，等待 Go 退出后的独立日志、采集、数据和资源裁决。Go 成功不授权自动清理；未设置该私有目录的普通临时单测仍沿用 t.TempDir 的生命周期。独立裁决前不打开 SQLite、checkpoint 或删除侧文件。之后仅按工作区既有规则，在来源、文件归属、无占用及完整归档/恢复证据满足后单独处置，不通过添加“成功即删除”开关绕过屏障。分别记录磁盘和可用 RAM。
# Opt-in lossless GC log storage (offline qualification only, 2026-12-09)

The existing `jointServer.start` → `openJointProcessLog` → `Write`/`close`
path supports `MYPROBE_TEST_LOAD_PROCESS_LOG_ENCODING=gzip` together with
`MYPROBE_TEST_LOAD_RUNTIME_GC_TRACE=1`. It requires the existing private POSIX
log directory and an explicit absolute `MYPROBE_TEST_LOAD_SERVER_BINARY` plus
its independently fixed lowercase `MYPROBE_TEST_LOAD_SERVER_SHA256`. Missing or
mismatched pins fail before the optional Server build or execution. The driver
does not rebuild a release Server in this mode. Unset encoding retains v1 raw
behavior; unknown encodings and gzip without GC tracing are refused.

Each lifecycle still opens one unique `.log` and its existing startup/closeout
receipts. A v2 log contains consecutive gzip members, each covering at most
4 MiB of original bytes. Closeout v2 binds member offsets, lengths and both
SHA256s, plus the whole original/stored stream digests. Every byte, including
non-GC output and the final partial member, is retained when accepted. Different
processes are not concatenated. PID/start-clock/executable matching against
external lifecycle evidence remains mandatory and is not supplied by a log pin.

The per-process stored log cap remains **32 MiB**; no second raw tee is created.
The decoded refusal ceiling is 64 MiB (the existing independent stream-reader
ceiling), at most 16 members; terminal metadata stays within its existing 8 KiB
reader cap. Compression is synchronous in the existing bounded pipe copier;
there is no new queue, background worker or raw history buffer. The original
CPU/RAM/swap/disk and 10/20-second/outer deadlines remain unchanged. This does
not prove compression overhead acceptable or that a real 24-hour stream fits.
Incompressible data, decoded overflow, counter overflow, storage errors or
interruption refuse success and preserve failure bytes. They do not increase a
cap or silently fall back to raw output. The driver continues draining after
an archive error and its existing stop/close path marks the test failed.

`node scripts/review-joint-gc-trace.cjs <private-log>` accepts completed v2
receipts and streams each member through CRC/digest/sequence checks. It retains
the original natural/forced-GC grammar, a 64 KiB decode block, 128 KiB line
ceiling and 10-second independent read deadline. Raw v1 remains supported with
its original 32 MiB contract. The old frozen v1 reviewer is unchanged and rejects
the new format. Callers importing `review()` must await it for v2 (v1 still
returns synchronously). The CLI emits no partial projection on refusal.

This is a **driver-only offline change** based on driver 6cc4f9b. It does not
modify or re-sign the f789ba7 release binaries or repair the old missing tail.
The frozen 24-hour controller/source/manifest and dispatch/GC postprocessors
still require explicit current-driver/v2 compatibility and artifact binding;
they must not be reused unchanged or treated as launch authorization. Native
POSIX admission, real pipe execution, actual collection overhead, same-candidate
5→20/retained20/24h, original zero-dirty closeout and independent post-1800s
steady-memory/physical-reference gates are not qualified by synthetic replay.
