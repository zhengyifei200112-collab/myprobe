# MyProbe 安装与升级

当前候选使用同一次交付的固定附件或已审查源码。先核版本、平台及可信交付提供的
SHA256SUMS；尚未发布的候选不能使用 main/latest 安装入口，也不能猜测 Release 地址。
后台未接入经核验且与当前版本绑定的安装工件清单，因此自动安装动作停用；仅凭稳定版
标签也不会生成安装或升级命令。Agent 可在弹窗保存[中文接入说明](AGENT_LOCAL_INSTALL.zh-CN.md)。

独立 install.sh、Docker 和已发布二进制仅在所选发布及实际工件已另外确认后使用。
生产环境建议固定版本，并始终把 Server 放在支持 WebSocket Upgrade 的 HTTPS 反向
代理之后。

管理端“系统健康 → 版本与升级”提供官方稳定版提醒、Server 与所选 Agent 最近声明
版本的比较，以及升级说明。版本差异不代表协议不兼容。Server 默认启动时及每 24
小时访问固定的公开 GitHub Release API，不发送本机版本、节点资料或应用凭据；
可设置 `MYPROBE_RELEASE_CHECKS_AUTO=false` 并重启关闭自动检查，仍可手动检查。
容器部署须将该变量传入 Server 容器。检查有冷却与缓存时效，来源不可用时不宣称
“已是最新”。页面仅给出手动升级参考，不执行远程更新。详见
[版本提醒约定](RELEASE_AWARENESS.md)。

## 方式选择

| 方式 | 适用场景 | 升级方式 |
| --- | --- | --- |
| 一键安装脚本 | 使用 systemd 的 Linux amd64/arm64 VPS | 重新运行脚本或使用 `update` |
| Docker Compose | 已使用容器运维的主机 | 拉取新的固定版本镜像 |
| Release 二进制 | 非 systemd、Windows、macOS Agent 或自定义服务管理 | 校验后替换二进制 |
| 源码构建 | 开发、代码审计和定制 | 从已审查的提交重新构建 |

一键脚本、预构建镜像和二进制都依赖所选 GitHub Release 的实际工件。main 的文档和
功能可能领先正式版本；需要尚未发布的实现时，从已审查的提交本地构建，并按
[开发状态与验收范围](DEVELOPMENT_STATUS.md)核对待完成的发布门槛。

## 一键安装 Server

本节说明独立脚本的维护范围，不是当前候选的安装入口。不要从 main 下载脚本后
直接执行。候选请按同包 README.zh-CN.md / INSTALL.zh-CN.md 操作；缺少对应附件、
平台或校验记录则停止。只有所选发布、实际工件及校验值已确认后，才可使用同版已审查
脚本，并显式传入该版本；脚本未传版本时的默认 latest 不适用于本候选。

脚本会：

1. 检查 Linux、systemd 和必要命令。
2. 识别 amd64 或 arm64 架构。
3. 下载显式指定 Release 的 Server 二进制和 `SHA256SUMS`。
4. 在校验通过后安装到 `/usr/local/bin/myprobe-server`。
5. 创建权限为 `0600` 的 `/etc/myprobe/server.env`。
6. 安装并启动加固后的 `myprobe.service`。

默认监听 `0.0.0.0:25775`，主机防火墙放行 TCP 25775 后可通过
`http://服务器IP:25775` 访问。首次安装会隐藏输入管理员密码，并自动生成至少
32 字符的稳定加密密钥。该密钥必须与 SQLite 数据库分开备份。

直接 IP 模式使用 HTTP，登录密码和会话不会被传输加密。准备使用域名和 HTTPS 反向
代理时，安装命令改为：

```bash
sudo ./install.sh server --version "$MYPROBE_RELEASE_TAG" --reverse-proxy
```

该模式默认监听 `127.0.0.1:25775`、启用 Secure Cookie，并信任本机反向代理。反向
代理必须支持 WebSocket Upgrade。

## 一键安装 Agent

在管理后台创建节点或轮换 Token 后，自动安装按钮明确禁用；没有命令生成器或参数
回落路径。可单独复制仅显示一次的 Token，以及保存不含凭据的中文说明。
Server 地址优先显示“站点设置”的 Agent 连接地址，留空时显示当前浏览器来源；
这个地址只用于接入配置，不用于构造安装下载地址。

按[固定附件接入说明](AGENT_LOCAL_INSTALL.zh-CN.md)选择同包 Agent，并在受限配置文件
中填写 HTTPS 地址和 Token。不能将 Token 写进远程下载命令、进程参数或共享日志。

## 固定版本与无人值守安装

以下独立脚本例子仅供已经确认发布和实际工件的管理员使用。MYPROBE_RELEASE_TAG
必须来自该交付的已验证记录，不能填候选名或任意猜测的版本：

```bash
sudo ./install.sh server --version "$MYPROBE_RELEASE_TAG"
```

无人值守环境不要把密码或 Token 直接写进命令行参数。使用权限受限的临时密钥文件：

```bash
sudo ./install.sh server --version "$MYPROBE_RELEASE_TAG" \
  --admin-password-file /run/secrets/myprobe-admin-password \
  --encryption-key-file /run/secrets/myprobe-encryption-key

sudo ./install.sh agent --version "$MYPROBE_RELEASE_TAG" \
  --server-url https://status.example.com \
  --token-file /run/secrets/myprobe-agent-token
```

## 升级、状态与卸载

```bash
sudo ./install.sh update server --version "$MYPROBE_RELEASE_TAG"
sudo ./install.sh update agent --version "$MYPROBE_RELEASE_TAG" --name default
./install.sh status server
./install.sh status agent --name default
```

安装或升级默认保留已有配置。只有明确需要替换配置时才使用 `--force-config`。

```bash
sudo ./install.sh uninstall server
sudo ./install.sh uninstall agent --name default
```

普通卸载会保留配置，Server 数据库也会保留。只有确认不再需要恢复时才使用
`--purge`；该参数会永久删除相应配置，卸载 Server 时还会删除
`/var/lib/myprobe`。

## Docker Compose

本地从源码构建：

```bash
git clone https://github.com/zhengyifei200112-collab/myprobe.git
cd myprobe
cp .env.example .env
# 修改 .env 中的管理员密码与加密密钥
docker compose up -d --build
```

使用正式发布的 GHCR 镜像时，在 `.env` 中设置：

```dotenv
MYPROBE_IMAGE=ghcr.io/zhengyifei200112-collab/myprobe:v1.2.0
```

然后运行：

```bash
docker compose pull
docker compose up -d --no-build
```

固定版本标签便于审计和回滚；`latest` 更方便，但会随新版本变化。

Compose 默认通过 `0.0.0.0:25775` 提供直接 IP 访问。切换到域名反代时，在 `.env`
中设置：

```dotenv
MYPROBE_BIND_ADDRESS=127.0.0.1
MYPROBE_COOKIE_SECURE=true
MYPROBE_TRUSTED_PROXIES=反向代理连接到容器时使用的准确IP或CIDR
MYPROBE_PUBLIC_HTTP_ACKNOWLEDGED=true
```

`MYPROBE_PUBLIC_HTTP_ACKNOWLEDGED` 只是确认你已处理公网暴露风险，不会启用 TLS。
请先确认 HTTPS 反代已经可用，或明确接受直接 HTTP 风险后再设置。

### Docker Agent 监控 Linux 宿主机

不要通过修改 Server 镜像的 entrypoint 来运行 Agent：该方式会继承 Server 的
`/healthz` 检查，而且普通容器命名空间只能看到容器自己的部分指标。项目提供独立的
Agent 镜像和 `compose.agent.yaml`：

```bash
cp deploy/agent.env.example .env.agent
chmod 600 .env.agent
# 填写 HTTPS Server 地址、一次性节点 Token，并把镜像固定到正式版本
editor .env.agent

docker compose --env-file .env.agent -f compose.agent.yaml pull
docker compose --env-file .env.agent -f compose.agent.yaml up -d --no-build
docker compose --env-file .env.agent -f compose.agent.yaml logs --tail=50 myprobe-agent
```

模板使用 `network_mode: host` 访问本机 Server 和真实网络，使用 `uts: host` 获得
宿主机名，并把 `/` 以只读、`rslave` 传播方式挂载到 `/host`。Agent 会从宿主机的
`/proc`、`/sys`、`/etc` 等路径采集指标，并把磁盘挂载点显示为宿主机逻辑路径（例如
`/`，而不是 `/host`）。容器不开放端口、启用只读根文件系统与
`no-new-privileges`，仅保留 Ping 任务所需的 `NET_RAW` 能力。

该模板仅支持 Linux。若宿主机禁止 host network、UTS namespace 或 bind
propagation，请改用一键安装的 systemd Agent 或经校验的二进制文件。Agent Token
保存在 `.env.agent` 中，必须保持 `0600` 权限且不得提交到 Git。

从源码验证 Agent 镜像时可运行：

```bash
docker compose --env-file .env.agent -f compose.agent.yaml up -d --build
```

Server 容器内部必须监听 `:25775` 才能接收 Docker 端口转发。因此，当宿主机端口仍
绑定 `127.0.0.1` 且尚未设置 `MYPROBE_PUBLIC_HTTP_ACKNOWLEDGED=true` 时，Server
日志中的公开 HTTP 提醒描述的是容器内部监听状态，不表示端口已经暴露到公网。仍应在
HTTPS 反向代理可用后启用安全 Cookie，并明确设置可信代理范围；确认项只用于记录
你已经接受该部署形态。

## 直接使用二进制

从同一个 GitHub Release 下载目标平台二进制与 `SHA256SUMS`，先验证再安装：

```bash
sha256sum --check --ignore-missing SHA256SUMS
install -m 0755 myprobe-server-linux-amd64 /usr/local/bin/myprobe-server
```

Linux Server 和 Agent 发布 amd64/arm64；Windows 发布 Server 和 Agent；macOS 发布
Agent。非 systemd 环境的进程守护、日志轮转和开机启动由使用者配置。

## 源码构建

```bash
npm --prefix web ci
npm --prefix web run build
go test ./...
go build -o myprobe-server ./cmd/server
go build -o myprobe-agent ./cmd/agent
```

生产构建必须包含最新的 `internal/webui/dist` 前端产物。完整开发门禁见
[`AGENTS.md`](../AGENTS.md)。
