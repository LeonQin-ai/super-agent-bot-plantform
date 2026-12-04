# super-agent-bot-plantform

[English](README.md) | **简体中文**

一个将持久化 Agent 身份与可销毁执行运行时分离的项目，基于 Go、Rust 和
C11 [light-agent](https://github.com/LeonQin-ai/light-agent) 运行时构建。

Agent 身份、任务状态和记忆引用独立于执行进程保存，执行后端由任务策略与已验证的主机能力选择。
当前可用路径是在加固的 Docker/runc Worker 中运行经过批准的内部命令。
Firecracker、gVisor 和 WASM 各有独立的实现与验证里程碑。

**当前状态**　已在真实 Linux 虚拟机上验证飞书私聊回复和按需启动 Docker Worker。
配置 Cognitive OS Worker 后，普通 API 消息和飞书私聊均可交给 C11 Agent 执行。
唤醒和休眠接口仍需要单独的生命周期驱动。

## 已实现的能力

| 模块 | 当前行为 |
|---|---|
| 控制面 | Go HTTP API；SQLite 持久化 Agent、任务、收件箱和运行时记录 |
| 受信执行 | 同步及持久化队列命令；任务查询、幂等提交、运行中取消 |
| 恢复 | 启动 Worker 前记录其标识；重启清理已记录 Worker；中断任务失败且不自动重放 |
| 主机能力 | 鉴权探测；30 秒刷新、90 秒过期；SQLite 版本化记录；探测失败关闭执行准入 |
| Docker Worker | 预加载不可变镜像摘要/ID；非 root、根文件系统只读、无网络/额外能力、资源限制和私有工作区 |
| 飞书 | WebSocket 长连接、私聊白名单、持久化去重、按需创建 Agent 和真实模型回复 |
| 生命周期 | 代次隔离和唤醒/休眠状态机；生产驱动尚未接线 |
| Firecracker / 文件代理 | Jailer、vsock、Guest RPC 和冲突校验提交基础；KVM 启动待验证 |
| gVisor / WASM | 策略和能力检测框架；执行 Provider 待实现 |

Go 调度器目前只接通 Docker 执行。策略选择了其他后端，并不表示该执行 Provider 已可用。
详细状态见[路线图](docs/roadmap.md)。

## 架构

```mermaid
flowchart LR
    API[受信命令 API] --> Go[Go 控制面]
    Go <--> DB[(SQLite)]
    Go --> Policy[策略与实时主机能力]
    Policy --> Host[Rust Sandbox Manager]
    Host --> Docker[Docker/runc Worker]
    Docker --> Exec[cos-execd]
    Feishu[飞书私聊] -->|WebSocket| Bridge[Python 飞书桥接进程]
    Bridge -->|签名回环请求| Go
    Go <-->|Chat Completions| Model[模型 API]
    Go -->|回复| Feishu
```

- **Go 控制面**负责准入、持久状态、取消与恢复。
- **Rust `cos-sandboxd`** 是可信主机代理，管理 Worker 生命周期与能力探测。
  Agent 不会获得 Docker socket 或主机代理的 API token。
- **Rust `cos-execd`** 在 Worker 内执行结构化命令，提供截止时间、有界输出、seccomp 和资源限制。
- **Cognitive OS** 提供推理运行时基础，版本固定在
  [`COGNITIVE_OS_REF`](COGNITIVE_OS_REF)。直接容器容量测试与尚未完成的生产消息驱动是两项独立工作。

## 快速开始

### 启动控制面

需要 Go 1.23+。真实 Worker 执行还需要 Linux 主机上的 Sandbox Manager、Docker/runc
和 cgroup v2。Rust 构建已使用 Rust 1.99.1 验证。

```bash
git clone https://github.com/LeonQin-ai/super-agent-bot-plantform.git
cd super-agent-bot-plantform
go mod download
go run ./control/cmd/light-agentd
```

另开终端检查健康状态：

```bash
curl -fsS http://127.0.0.1:8080/healthz
```

默认监听 `127.0.0.1:8080`，状态保存在 `./data/light-agent.db`。
进程从环境变量读取配置，**不会自动加载 `.env`**。变量示例见 [`.env.example`](.env.example)。

对非回环地址开放 API 前需配置 `LIGHT_AGENT_API_TOKEN`。
`/v1/*` 请求使用 `Authorization: Bearer <token>`；健康检查和飞书 Webhook 有独立访问规则。

### 接通真实 Docker 执行

按照 [Docker Provider 指南](docs/docker-provider.md)构建并预加载不可变 Worker 镜像，
启动可信的主机 Sandbox Manager，再配置控制面：

```bash
export LIGHT_AGENT_API_TOKEN='<control-plane-secret>'
export LIGHT_AGENT_SANDBOX_MANAGER_URL='http://127.0.0.1:9090'
export LIGHT_AGENT_SANDBOX_MANAGER_TOKEN='<sandbox-manager-secret>'
go run ./control/cmd/light-agentd
```

两个服务应使用不同密钥。连接非回环地址的 Manager 必须使用 HTTPS；明文 HTTP 仅允许回环地址。

| 接口 | 用途 |
|---|---|
| `POST /v1/agents` | 创建持久化 supervisor 身份 |
| `POST /v1/agents/{id}/messages` | 将自然语言任务提交给已配置的 Cognitive OS Agent |
| `POST /v1/agents/{id}/executions` | 提交受信结构化命令；必须提供 `request_id` 或 `Idempotency-Key` |
| `GET /v1/tasks/{id}` | 查询持久任务状态和结果 |
| `POST /v1/tasks/{id}/cancel` | 取消排队或运行中的任务 |
| `POST /v1/execution/run` | 同步执行短时受信命令 |
| `GET /v1/runtime/capabilities` | 查看当前主机能力和观测版本 |

请求示例和恢复语义见[持久化执行说明](docs/durable-execution.md)。
普通聊天文本不会直接转换为命令或镜像配置。Docker 路径接受受信内部任务；
后端不支持或不满足策略时拒绝执行。

### 在 Linux 上接入飞书机器人和真实模型

实机部署通过 systemd 在宿主机运行 Go 控制面、Rust Sandbox Manager 和 Python
飞书桥接进程。控制面通过 HTTPS 调用模型 API。白名单内的飞书用户首次私聊时会
创建持久化 Agent，后续消息复用该 Agent，每条消息独立创建任务。模型调用 SHA-256
工具时，Sandbox Manager 才会启动禁用网络的 Docker Worker，执行结束后清理容器。
直连模型模式提供 SHA-256 工具。需要在每个 Agent 的持久工作区中使用文件读写、
目录浏览和内容搜索时，可配置 [Cognitive OS Worker](docs/cognitive-os-integration.md#current-status)。
该模式也支持新闻简报。在飞书发送「查新闻」或「查新闻 科技」，也可用
`/news`、`/news tech`、`/news space`、`/news health`。控制面从预设的公开
RSS 源获取条目，Agent 整理中文摘要，回复附原文链接。
问「你可以抓取今天的新闻吗」时，按北京时间筛选当天发布的条目。
也可发送「搜索虚拟化岗位」或 `/jobs virtualization`，查询预设雇主的公开招聘板，
回复包含职位、地点和招聘原文链接。多应用接入见[飞书应用配置](docs/feishu-multi-application.md)。
同一 Agent 会保留最近的对话上下文和 light-agent 原生记忆。搜索岗位后追问
「有没有杭州地区的」会沿用上一次搜索的岗位关键词。

1. 在飞书开放平台的企业自建应用中启用机器人，开通 `im:message.p2p_msg:readonly`
   和 `im:message:send_as_bot`，选择长连接接收事件，订阅 `im.message.receive_v1`
   并发布应用版本。飞书保存长连接配置时可能要求桥接进程已在线。
   [飞书长连接配置](https://open.feishu.cn/document/ukTMukTMukTM/uYDNxYjL2QTM24iN0EjN/event-subscription-configure-) · [消息权限](https://open.feishu.cn/document/uAjLw4CM/ukTMukTMukTM/reference/im-v1/guide/faq)
2. 配置下表中的环境变量并启动控制面。需要沙箱工具时，按上节接通 Docker，
   确保固定版本的 Worker 镜像包含 `/bin/sh` 和 `/usr/bin/sha256sum`。
3. 在 Python 虚拟环境中运行 `python -m pip install lark-oapi`，加载下表中的
   共用变量后运行 `python scripts/feishu-bridge.py`。需要常驻时，通过 systemd
   启动各进程，并从权限受限的文件加载各自的环境变量。

| 使用范围 | 环境变量 |
|---|---|
| 控制面和桥接进程 | `LIGHT_AGENT_LISTEN_ADDR=127.0.0.1:8080`、`FEISHU_APP_ID`、`FEISHU_APP_SECRET` |
| 控制面和桥接进程 | `FEISHU_VERIFICATION_TOKEN` 和 `FEISHU_ENCRYPT_KEY`，两项共用的随机密钥，用于本地转发签名和鉴权 |
| 控制面和桥接进程 | `FEISHU_ALLOWED_OPEN_IDS`（逗号分隔的 Open ID，逗号两侧不留空格）、`FEISHU_ALLOWED_OPEN_ID_FILE`（可存放单个授权 Open ID 的绝对路径，即使只用名单，桥接进程也需要配置此路径） |
| 控制面 | `LIGHT_AGENT_MODEL_BASE_URL`、`LIGHT_AGENT_MODEL`、`LIGHT_AGENT_MODEL_API_KEY` |

模型 Base URL 省略 `/chat/completions` 后缀。Linux 实测使用
`https://ark.cn-beijing.volces.com/api/plan/v3` 和
`deepseek-v4.1-flash-economy`。模型 API Key 保存在控制面的环境配置文件里。
桥接日志出现 `Feishu WebSocket connected` 后，用白名单账号私聊机器人
「用沙箱计算 hello 的 SHA-256」。收到回复后，可通过控制面日志中的
`Feishu sandbox checksum completed` 和 `Feishu task reply delivered` 核对执行和回执。

### 用看板管理 Agent

在本机启动控制面后，打开 [Agent 看板](http://127.0.0.1:8080/dashboard/)。
如果 Linux 控制面监听服务器回环地址，通过 SSH 转发访问。下面以服务端端口
18476 为例，请替换为实际主机和端口。

```bash
ssh -N -o ExitOnForwardFailure=yes -L 18476:127.0.0.1:18476 user@linux-host
```

保持 SSH 会话运行，打开[转发后的看板](http://127.0.0.1:18476/dashboard/)，
在管理 Token 栏输入服务端配置的 `LIGHT_AGENT_API_TOKEN`。如果页面打不开，
先检查 SSH 会话是否仍在运行。

- **Agent 管理**。按租户创建 Agent，查看状态和最近的任务结果，也可给单个 Agent
  发消息。首个任务会按需启动 Worker。
- **批量会话**。为提交时已登记的每个 Agent 各入队一条消息，在各自的任务记录中查看结果。
- **定时任务**。以浏览器本地时间设置首次运行时间，按分钟设置重复间隔。每次运行时，
  给当时所有已登记的 Agent 入队。规则保存在 SQLite，重启后继续调度，停机期间错过的
  多次运行会合并补跑一次。删除规则会停止后续运行，已入队任务仍可查看。

发送消息和创建定时任务前，需要配置模型和
[Cognitive OS Worker](docs/cognitive-os-integration.md#current-status)。

### 用 Compose 部署控制面

```bash
cp deploy/.env.example deploy/.env
# 编辑 deploy/.env，替换示例密钥和配置。
docker compose --env-file deploy/.env -f deploy/compose.yaml up --build -d
```

Compose **仅部署 Go 控制面**。接入飞书和沙箱时需分别启动桥接进程和 Sandbox Manager。
API 端口发布在主机回环地址，不挂载 Docker socket。
容器化控制面需要可达、受保护的 HTTPS Manager 地址；容器回环地址并非 Docker 主机的回环地址。

## 实机验证与容量

2026 年 11 月 10 日，Linux 实机收到真实飞书私聊，由火山方舟模型调用 Docker Worker
计算 `hello` 的 SHA-256。飞书回复已送达，Worker 随后清理。独立的签名事件冒烟测试
使用同一真实模型验证了事件去重和 Agent 复用。

在 **4 vCPU、3655MiB 内存**的 OpenCloudOS 虚拟机上，Go 竞态/静态检查、12 项 Rust
测试、release 构建和 7 组真实 Docker 冒烟检查均通过。
完整部署 Dockerfile 构建遇到基础镜像下载超时，冒烟测试使用了预加载测试基底。
详情见 [Linux 验证报告](docs/linux-validation-2026-11-06.md)。

[Agent 容量报告](docs/agent-capacity-2026-11-06.md)测量的是**真实、独立的 Cognitive OS
容器运行时，LLM 使用 Mock**：

| 负载 | 通过验证的实例数 | 持续检查 | 完成任务 / 错误 | P95 |
|---|---:|---:|---:|---:|
| 轻量推理，Mock LLM | 128 | 60 秒 | 15,360 / 0 | 181ms |
| 真实文件工具，Mock LLM | 64 | 120 秒 | 15,360 / 0 | 275ms |

扩容过程中曾有 154 个实例就绪，随后内存安全余量阻止继续扩容。这是启动记录，不是持续负载容量。
96 个文件工具实例未通过较长检查。针对本次负载，可从 64 个同时活跃实例开始，
再用实际任务组合和更长运行验证扩容；这些数据不能证明真实模型、编译/浏览器或 MicroVM 的容量。

```bash
# Linux 原生检查：需要 Go、Rust；竞态检测还需要 C 编译器。
bash scripts/validate-linux.sh
```

复测中，Linux 的 72 个文件工具实例通过了 120 秒负载验证，Windows 的两台 QEMU TCG 来宾通过了并发验证。 [Linux 与 Windows 容量复测报告](docs/agent-capacity-followup-2026-11-07.md)

真实执行复现脚本为 [`scripts/smoke-docker.py`](scripts/smoke-docker.py)，
容量测试见[复现指南](docs/agent-capacity-testing.md)。
CI 已配置 Go/Rust 检查、Worker 镜像构建和 Docker 生命周期冒烟测试。

## 安全边界

- 不提供通用主机 shell/exec API；执行失败时不回退到主机执行。
- 任务策略必须匹配可用后端，不静默降低隔离级别。Docker/runc 共享主机内核，用于经过批准的工作。
- Agent 容器仅获得分配的私有状态/工作区，无法访问主机 rootfs、Docker socket、
  Firecracker API socket 或 `/dev/kvm`。
- 镜像由运维预加载并固定为不可变引用；任务不能指定任意镜像、挂载或特权容器配置。
- 能力探测失败或过期会撤销准入；重启后不能使用历史快照恢复执行授权。
- 中断任务不会自动重放。分布式数据库所有权和事务化创建意图/孤儿 Worker 对账仍待实现。

生产部署前需验证目标主机上的实际后端与任务负载。
详见[安全边界](docs/security-boundaries.md)和[执行策略](docs/execution-policy.md)。

## 文档与代码

[原生记忆学习演示](docs/learning-demo.md)使用真实 Worker 和模型，验证 Agent
学到随机规则后，在空工作区、没有会话历史的新 Worker 中恢复规则。程序会录制
终端时间线并输出验证报告；缺少记忆恢复证据时会明确失败。

| 主题 | 文档 |
|---|---|
| 架构与里程碑 | [架构](docs/architecture.md) · [路线图](docs/roadmap.md) |
| 执行与部署 | [Docker](docs/docker-provider.md) · [持久任务](docs/durable-execution.md) · [后端选择](docs/runtime-backends.md) |
| 能力注册表 | [主机探测](docs/host-capability.md) · [刷新和历史](docs/capability-refresh.md) |
| 推理集成 | [Cognitive OS 契约](docs/cognitive-os-integration.md) |
| Firecracker | [Sandbox 部署](docs/sandbox-deployment.md) |
| 测量结果 | [Linux 验证](docs/linux-validation-2026-11-06.md) · [Agent 容量](docs/agent-capacity-2026-11-06.md) · [复现指南](docs/agent-capacity-testing.md) |

```text
control/       Go 控制面、策略、生命周期、API 和 SQLite 存储
rust/          主机 Sandbox Manager 与 Worker 内命令执行器
proto/         控制面 / Sandbox 协议契约
deploy/        控制面与 Worker 容器构建文件、Compose 配置
guest-image/   Firecracker Guest 安装脚本和 systemd 单元
scripts/       Linux 验证、Docker 冒烟和 Agent 容量测试
docs/          设计、部署、验证与待完成集成说明
```

许可证：[Apache-2.0](LICENSE)。
