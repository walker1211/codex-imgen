[English](./README.md)

# codex-imgen

用一条命令生成或编辑图片。默认调用 Codex，也支持 OpenAI Images API 和兼容中转。

[安装](#安装)　·　[文生图](#同步文生图)　·　[图生图](#同步图生图)　·　[Images API](#可选的-images-api-后端)　·　[服务模式](#服务模式)

## 一张原图，两种扩图效果

把插画扩成 **16∶10 的 Mac 壁纸**。保留原有构图，只补画左右两侧，右边给桌面图标留白。

<p align="center">
  <a href="./docs/assets/wallpaper/original.jpg"><img width="36%" src="./docs/assets/wallpaper/original.jpg" alt="原图"></a><br>
  <sub>原图 · 1400 × 992</sub>
</p>

<p align="center">
  <a href="./docs/assets/wallpaper/standard.webp"><img width="49%" src="./docs/assets/wallpaper/standard.webp" alt="gpt-image-2.0"></a>
  <a href="./docs/assets/wallpaper/sunburst.webp"><img width="49%" src="./docs/assets/wallpaper/sunburst.webp" alt="gpt-image-2.6-sunburst"></a><br>
  <sub>← gpt-image-2.0　 ·　 2880 × 1800　 ·　 gpt-image-2.6-sunburst →</sub>
</p>

这组对比要求严格保留中心画面，只补两侧背景，两次用的提示词、输入图和蒙版完全相同。左图保留大片白色逆光，右图补出了更多枝叶和屋梁。

<details>
<summary>查看两张图共用的英文提示词和生成参数</summary>

左图通过 OAuth 生成，中转请求使用的模型名是 `gpt-image-2`。右图由中转路由至 `gpt-image-2.6-sunburst`。

两次画质均为 `high`。点击图片可查看原尺寸。两次都通过中转请求 2944 × 1840，左图返回 1586 × 992，右图返回 2944 × 1840。上图是分别融合边缘、等比缩放后的成品。两张成品都以相同质量压缩为 WebP，保留完整分辨率。

> Outpaint just the two transparent vertical side margins of this 16:10 wide summer desktop wallpaper. Match the existing hand-drawn anime background painting precisely, with fine dark linework, deep teal cool shadows, and strong warm white sun bloom. Keep the exact center image at its current scale, position and framing. Do not redraw the existing character or extend the figure. Add background scenery ONLY. On the left continue the wood roof and railing into deep shade with dark green leafy trees, staying aligned at the join. On the right carry the roof beams and perspective through the edge into luminous backlit trees and soft mint foliage. Preserve the light direction, dappled shadows and brush texture. Keep the right quiet and uncluttered for desktop icons. No people or body parts in the newly painted areas, no new objects, no borders, mirrored edges, duplicated structures, text, signage or watermark. Fill the entire canvas edge to edge.

</details>

<details>
<summary>查看 OpenClaw / Telegram 原图投递演示</summary>

OpenClaw/TG 投递可以把生成图片作为原图文件发送，并为每个结果保留 caption。

![OpenClaw Telegram 原图投递演示](./docs/assets/openclaw-telegram-delivery-demo.png)

</details>

## 为什么用 codex-imgen？

Codex CLI 本身已经有图像生成能力。`codex-imgen` 关注的是它外面的工程化工作流：

- 用简单的本地 CLI 执行文生图和图生图
- 通过重复 `--image` 使用本机参考图
- 用 `submit`、`status`、`get`、`list`、`cancel` 提交和查询异步任务
- 用 `--count` 和 `--concurrency` 控制候选数量与并发
- 通过按任务订阅的 WebSocket 事件接入本地工具和 agent
- 提供 OpenClaw/TG 原图投递集成检查和 skill 同步护栏
- 结构化配置放在 `configs/config.yaml`，敏感信息放在 `.env`

如果只需要偶尔生成一张图，直接用原生 `codex exec` 就够了。如果需要可重复生成、批量候选、任务追踪或本地集成，可以使用 `codex-imgen`。

## 能力对比

| 需求 | 原生 `codex exec` | `codex-imgen` |
|---|---:|---:|
| 一次性 prompt | 支持 | 支持 |
| 简洁 CLI 体验 | 有限 | 支持 |
| 本机参考图 | 手动处理 | 支持 |
| 候选数量/并发控制 | 手动处理 | 支持 |
| 异步任务队列 | 不支持 | 支持 |
| status/list/cancel | 不支持 | 支持 |
| WebSocket 事件 | 不支持 | 支持 |
| agent/service 集成 | 手动处理 | 支持 |
| 本地 YAML 配置 | 不支持 | 支持 |

## 安装

#### 方式一：下载 Release 归档

从 [GitHub Releases](https://github.com/walker1211/codex-imgen/releases) 下载对应系统和架构的归档，在下载目录打开 Bash。以下以 Apple 芯片的 Mac 为例。其他平台请把前两条命令中的 `darwin-arm64` 都换成下载文件名里的平台后缀，例如 `linux-amd64` 或 `windows-arm64`。

```bash
tar -xzf codex-imgen-darwin-arm64.tar.gz
cd codex-imgen-darwin-arm64
./imgen --help
```

在 Windows PowerShell 中，进入解压后的目录运行 `.\imgen.exe --help`。

Release 归档包含 `imgen`、`skill-sync` 二进制、`.agents/skills/imgen`、`.openclaw/skills/imgen`、`configs/config.example.yaml`、`.example.env`、README 文件和 `LICENSE`。

#### 方式二：从源码构建

需要 Go 环境。使用默认后端时还需要已登录的 Codex CLI。

```bash
git clone https://github.com/walker1211/codex-imgen.git
cd codex-imgen
bash ./build.sh
./imgen --help
```

上面的源码构建命令默认使用类 Unix shell；Windows 下构建出的二进制名为 `imgen.exe` 和 `skill-sync.exe`。

即使已将二进制加入 `PATH`，也要在可信的工作目录中运行 `imgen`。程序从该目录查找两个可选文件 `configs/config.yaml` 和 `.env`。没有 YAML 文件时，程序使用内置默认值，并应用相应的环境变量和命令行参数。已有的 YAML 文件无法读取或格式有误时，请先修复。

没有 YAML 文件时，程序仍会读取 `.env`，进程中已有的环境变量优先。需要自定义服务、后端或邮件设置时，请参阅[配置](#配置)。

运行 `./imgen` 不带参数，或使用 `help`、`-h`、`--help`，只会显示帮助，不加载配置，也不调用后端。确实要用单词 `help` 作为提示词生成图片时，使用 `./imgen -- help`。提示词须包含非空白文字。实时请求中任一条目的提示词缺失、为 `null` 或仅含空白时，服务会在生成前拒绝整帧。

## Skill 同步

`.agents/skills/imgen/` 是标准 skill 源目录，`.openclaw/skills/imgen/` 是仓库内 OpenClaw 镜像。`skill-sync` 始终管理 `~/.agents/skills/imgen/`。仅当 `~/.openclaw/` 已存在时才管理 `~/.openclaw/workspace/skills/imgen/`，仅当 `~/.claude/` 已存在时才管理 `~/.claude/skills/imgen/`；缺失的可选运行时目录会被跳过，也不会被创建。

检查本机安装是否与仓库源文件一致：

```bash
go run ./cmd/skill-sync --check
```

把仓库源文件同步到已启用的本机安装目录，并更新仓库内 OpenClaw 镜像：

```bash
go run ./cmd/skill-sync --apply
```

也可以先运行 `bash ./build.sh`，再使用本地二进制：

```bash
./skill-sync --check
./skill-sync --apply
```

默认只检查漂移；只有显式传入 `--apply` 时才会覆盖本机 skill 安装目录。

可以使用 `--agents-dir`、`--openclaw-dir` 或 `--claude-dir` 覆盖对应安装目录。即使默认根目录不存在，显式传入 `--openclaw-dir` 或 `--claude-dir` 也会启用对应运行时同步。原来的 `--codex-dir` 仍作为 `--agents-dir` 的兼容别名保留。

## OpenClaw doctor

检查本机 OpenClaw 是否满足 imgen / Telegram 原图发送集成要求：

```bash
./imgen doctor openclaw
```

该命令只读检查 `image_generate` deny、main agent 的 `message` 暴露、Telegram direct `NO_REPLY` 静默、OpenClaw `message send --force-document` 支持、OpenClaw imgen skill 安装与同步状态、`IMGEN_DELIVERY_DIR` / `forceDocument` / `asDocument` 调用契约、同步 CLI JSON 成功判定契约，以及本地 `backend.delivery_dir` 是否位于 OpenClaw 可发送根目录。WARN 行不阻断；FAIL 行表示需要修复配置、OpenClaw CLI 能力或 skill 同步。

## 配置

仓库内配置布局：

- `configs/config.example.yaml`：结构化配置模板，提交到版本库
- `configs/config.yaml`：本地真实结构化配置，不提交到版本库
- `.example.env`：敏感信息模板，提交到版本库
- `.env`：本地真实敏感信息，不提交到版本库

原则：

- `.env` 只放敏感值。
- YAML 只放结构化配置。
- `EMAIL_SMTP_AUTH_CODE` 是邮件 SMTP 授权码，供邮件发送使用。

按需复制模板。以下命令会保留已有文件。

```bash
[ -e configs/config.yaml ] || [ -L configs/config.yaml ] || cp configs/config.example.yaml configs/config.yaml
[ -e .env ] || [ -L .env ] || cp .example.env .env
```

以下示例展示了如何自定义 `configs/config.yaml`。

```yaml
server:
  listen: 127.0.0.1:18080 # 服务监听地址；默认仅允许本机访问
  read_timeout: 5s # HTTP 读取请求超时
  write_timeout: 30s # HTTP 写响应超时

storage:
  data_dir: "" # 服务数据目录；为空时使用系统用户数据目录
  sqlite_path: "" # SQLite 数据库路径；为空时使用 data_dir/imgen.db

scheduler:
  global_max_concurrency: 10 # serve 内底层生图队列总并发；submit async 和 WebSocket realtime 共用
  default_job_concurrency: 2 # submit async 单个 job 默认同时生成几张图
  max_job_concurrency: 10 # submit async 单个 job 允许的最大生成并发
  max_count_per_job: 10 # submit async 单个 job 最多生成多少张图
  maintenance_interval: 5m # 后台维护任务执行间隔
  task_lease_timeout: 30m # 后台任务租约超时时间
  max_attempts: 3 # Codex 进程启动总尝试次数，含首次

backend:
  type: built_in_codex # 使用本机 Codex CLI 调用内置 $imagegen
  command: codex # Codex CLI 命令名或可执行文件路径
  model: "" # 为空时使用 Codex CLI 默认模型；需要固定模型时再填写
  reasoning_effort: "" # 为空时继承 Codex CLI 配置；填写所选模型支持的档位
  cwd: "" # Codex CLI 工作目录；为空时使用当前进程工作目录
  timeout: 90s # 单次 Codex/imagegen 调用超时时间
  delivery_dir: "" # 可选：生成后复制图片到该目录；OpenClaw/TG 可指向其允许发送的 workspace/media 目录
  delivery_max_files: 200 # Codex 历史投递保留目标，保护活动批次，0 关闭自动清理
  cleanup_source_thread_dir: false # 核实投递副本后，仅清理未变化的单张源图及空目录
  prompt:
    prefix: "$imagegen" # 自动加到 prompt 前面的前缀
    prelude: | # 固定提示词说明，用于统一默认风格和输出约束
      使用内置 imagegen 技能。
      输出单张图片。
      默认适合网页或品牌资产场景。

realtime:
  enabled: true # 是否启用 WebSocket realtime 生图接口
  max_sessions: 4 # 同时最多允许多少个活跃 WebSocket 生图 session
  max_items_per_session: 8 # 单个 WebSocket generate.start 最多包含多少个 item
  max_count_per_item: 1 # 单个 realtime item 最多生成多少张图
  item_timeout: 300s # 单个 realtime item 默认生成超时
  max_item_timeout: 300s # 客户端 timeout_ms 允许的最大值；通常与 item_timeout 保持一致

email:
  enabled: false # 是否启用维护失败邮件通知
  smtp_host: smtp.example.com # SMTP 服务器地址
  smtp_port: 465 # SMTP 端口；465 使用隐式 TLS
  from: from@example.com # 发件人邮箱，也是 SMTP 登录账号
  to: to@example.com # 收件人邮箱
  timeout: 3s # 单次 SMTP 连接和发送超时
  retry_times: 3 # 邮件发送最大尝试次数
  retry_wait_time: 500ms # 邮件发送失败后的重试间隔
  use_proxy: false # SMTP 发送暂不支持代理；保持 false
```

参数说明：

- `server.listen`：服务模式监听地址。`127.0.0.1:18080` 只允许本机访问；如需局域网访问可改为 `0.0.0.0:18080`。
- `server.read_timeout`：HTTP 读取请求超时。
- `server.write_timeout`：HTTP 写响应超时。
- `storage.data_dir`：异步服务数据目录；为空时使用用户目录下的默认数据路径。本地开发可设为 `./.data`。
- `storage.sqlite_path`：SQLite 数据库路径；为空时使用 `data_dir/imgen.db`。本地开发可设为 `./.data/imgen.db`。
- `scheduler.global_max_concurrency`：`imgen serve` 内底层生图队列的总并发上限，`submit` 异步任务和 WebSocket realtime 共用；不影响本地同步简写 `imgen "提示词"`。
- `scheduler.default_job_concurrency`：异步 `submit` job 没显式传 `--concurrency` 时的默认并发。
- `scheduler.max_job_concurrency`：异步 `submit` job 允许的最大并发。
- `scheduler.max_count_per_job`：单个异步任务允许生成的最大图片数量；用户传入更大 `--count` 会被限制到该上限。
- `scheduler.maintenance_interval`：服务模式维护任务执行间隔，用于巡检、失败状态推进和失败通知。
- `scheduler.task_lease_timeout`：运行中任务租约超时时间，用于判断任务是否过期。
- `scheduler.max_attempts`：同步和异步任务每张图的 Codex 进程启动总尝试次数。只有确认进程未启动才允许重试。进程启动后即使异常退出且无输出，也可能已产生费用。Images API 请求不自动重发。
- `realtime.enabled`：是否启用 WebSocket realtime 生图接口。
- `realtime.max_sessions`：同时最多允许多少个活跃 WebSocket 生图 session。
- `realtime.max_items_per_session`：单个 WebSocket `generate.start` 最多包含多少个 item。
- `realtime.max_count_per_item`：单个 realtime item 最多生成多少张图。
- `realtime.item_timeout`：单个 realtime item 默认生成超时；realtime 不再有独立 backend 全局队列。
- `realtime.max_item_timeout`：客户端 `timeout_ms` 允许的最大值；通常与 `item_timeout` 保持一致即可。
- `backend.type`：生成后端类型；默认 `built_in_codex`，也支持 `openai` 和 `relay`。
- `backend.command`：Codex CLI 命令，默认 `codex`；当前内置 backend 要求该命令支持 `exec --json`。
- `backend.model`：传给 Codex CLI 的模型名；为空时由配置的 Codex backend 使用默认模型。
- `backend.reasoning_effort`：可选的 Codex 推理档位，以单次调用配置覆盖的方式传入；为空时继承 Codex CLI 配置，具体支持值取决于所选模型。
- `backend.cwd`：Codex CLI 执行工作目录；为空时使用当前进程工作目录，支持 `~/` 展开。
- `backend.timeout`：单次 Codex/imagegen 调用超时；生成经常超时时可适当调大。
- `backend.delivery_dir`：可选投递目录；配置后生成图片会先复制到该目录，再返回复制后的路径。OpenClaw/TG 可指向其允许发送的 workspace/media 目录。
- Codex 对每张参考图使用批次私有快照，单张上限 32 MiB。相对路径优先从启动目录查找，找不到才使用 `backend.cwd`，同一批次不会切换到另一目录的同名文件。
- `backend.delivery_max_files` 默认 200，设为 0 时关闭清理。仅回收内容与文件名中 SHA-256 摘要一致的历史 Codex 投递文件，保留修改过的图片、API 输出、旧命名文件及其他文件。活动批次及参考图可暂时超额。不同投递目录和后端之间也会保护正在读取的参考图，清理时跳过占用中的文件。Codex 和 API 在接收批次时登记各张参考图的内容摘要，复制或上传前核对，即使文件大小和修改时间未变也能发现内容变化。同一批次固定使用首次投递时解析出的真实目录。异常退出、输出路径写入失败或无法登记成功图片时，保留批次标记供人工核对。
- `backend.cleanup_source_thread_dir` 默认关闭。开启后，正常退出须确认是本次新会话的唯一有效图片，核对投递副本和源文件后才会删除未变化的源图和空目录。多文件或内容存疑时保留现场。超时恢复仅接受本次新会话的单张有效 PNG。
- macOS 和 Linux 清理前会将候选文件移入同目录下的私有子目录，再核对文件身份和内容。原名已被占用时不会覆盖新文件。遇到同名冲突或异常退出，可能留有 `.imgen-cleanup-*/`，请先核对其中的原文件再决定是否恢复。文件系统不支持安全移动时跳过清理。Windows 用已核验的文件句柄删除。
- `backend.prompt.prefix`：自动加到提示词前面的前缀，通常保持 `$imagegen`。
- `backend.prompt.prelude`：固定提示词说明，用于统一默认风格和输出约束。
- `email.enabled`：是否启用维护失败邮件通知。
- `email.smtp_host`：SMTP 服务器地址。
- `email.smtp_port`：SMTP 端口；`465` 使用隐式 TLS，其他端口使用带超时控制的标准 SMTP 连接。
- `email.from`：发件人邮箱，同时作为 SMTP 登录账号。
- `email.to`：收件人邮箱。
- `email.timeout`：单次 SMTP 连接和发送超时。
- `email.retry_times`：邮件发送最大尝试次数。
- `email.retry_wait_time`：邮件发送失败后的重试间隔。
- `email.use_proxy`：邮件代理开关；当前 SMTP 发送暂不支持代理，设为 `true` 会返回配置错误。
- `.env` 中的 `EMAIL_SMTP_AUTH_CODE`：SMTP 授权码或密码；启用邮件时必填。

## 可选的 Images API 后端

默认仍由 Codex CLI 调用 `$imagegen`。需要固定图像模型或使用自己的服务商时，可在本机 `.env` 或进程环境中配置相应渠道。两条渠道分别读取凭据，互不回退。

| `--backend` | 本机设置 | 默认请求模型 |
| --- | --- | --- |
| `built_in_codex` | 已登录的 Codex CLI | 沿用 Codex 工具 |
| `openai` | `IMGEN_OPENAI_API_KEY` | `gpt-image-2.6-sunburst` |
| `relay` | `IMGEN_RELAY_BASE_URL` 和 `IMGEN_RELAY_API_KEY` | `gpt-image-2` |

**作者维护的中转服务**（可选）支持文生图和图生图。已有该服务令牌的用户可选择 `relay`，按服务端策略优先使用 Image 2.6 Sunburst，额度用完时可回退到普通版。请求的模型名称不保证实际命中的渠道。提示词和参考图会经过所选中转，费用及可用模型由服务商决定。也可以使用其他兼容服务或直连官方。

```sh
./imgen --backend openai --quality low --size 1024x1024 --json "浅蓝背景上的橙色纸船"
./imgen --backend relay --image ./boat.png --quality high --json "保留构图，把纸船改成绿色"
./imgen serve --backend relay
```

- 用 `backend.type` 选择默认后端，用 `backend.openai` 或 `backend.relay` 设置 `model`、`quality`、`size`。运行时可用 `--image-model`、`--quality`、`--size` 覆盖。请按渠道选择支持的参数。原有 `backend.model`、推理强度和 Codex 提示词前缀只用于 Codex。
- 中转基础地址可带或不带末尾的 `/v1`。需要 HTTPS，仅本机回环 IP 可用 HTTP。兼容服务须支持 Bearer 认证、JSON 文生图和 multipart 图生图，并在 `data[0].b64_json` 返回一张图片。请求格式为 PNG，收到 PNG、JPEG 或静态 WebP 时会完整解码校验，按实际格式保存原始字节（上限 32 MiB、2400 万像素）。上传前逐张完整解码本地参考图，支持 PNG、JPEG 和静态 WebP，每张同样限 2400 万像素，上传合计限制约 32 MiB。
- 每张图发一个非流式请求。付费请求失败或超时不自动重发，重新提交前请先核对账单。同步 `--json` 及任务查询的 `images[].usage` 仅展示上游提供的 token 数。图片存入 `backend.delivery_dir`，未配置时存入数据目录的 `images/`。API 文件不会按 Codex 投递文件数自动清理。
- 新的 API 输出文件名包含 SHA-256 摘要。服务在重试保存、发布成功事件前和恢复中断任务时核对摘要。即使同一任务中还有其他图片在等待租约到期，重启时也会先核对已完成的图片。不匹配的文件保留供排查，不计入成功。旧版 API 文件名没有摘要，只能检查图片有效性，无法确认内容仍与最初一致。
- HTTP 200 仍需核对响应和单张图片的状态及错误。响应明确失败，或 `data`、`b64_json` 字段重复时，不交付、不自动重发。用量异常不影响有效图片交付。核心计数格式错误时省略 `usage`，缺失值保持未知，显式零值保留。用量不全时保留图片待对账，禁止为补齐用量重新生成。
- 中转地址和令牌需一起设置在进程环境中，或一起写入同一份本机 `.env`。同步批量请求部分失败时退出码非零，已完成的文件路径和用量仍在 JSON 中，只需检查失败项。
- API 后端的 `serve` 还需独立的 `IMGEN_SERVICE_TOKEN`（至少 24 个字符，建议使用随机生成的长令牌）。在本机服务和客户端设置相同值，勿复用任何上游 Key。CLI 自动传递，直接访问 HTTP 和 WebSocket 时使用 Bearer 认证。同步模式无需本地服务令牌。
- 服务模式在启动时选定渠道，只监听回环 IP，不允许调用者传入地址或密钥。`submit` 沿用服务端设置，实时请求的参考图必须在配置的图片暂存目录内。请勿将本地服务转发到公网。

### 高清修复、扩图与局部编辑

- **高清修复或去模糊**默认只传 `--image`，让模型修复整张图。已经扩过的图片直接修复，不再加边，也不要把模糊原图贴回。比例已匹配、清晰度足够且只需缩放时，在本地处理。
- **改比例并补边、修复**时，先保持原图比例，把完整画面居中放入目标比例的透明画布，再用一次 `--image` 同时补边和修复。透明边缘属于输入画布，无需单独的 `--mask`。整图生成可能重绘人脸、文字和标志，交付前逐项核对。
- **明确要求蒙版、限定局部修改，或严格保护主体只补边**时，才使用 `--mask`。输入和蒙版须为同尺寸 PNG。蒙版的编辑区完全透明，保护区不透明。若要求像素级保真，生成后在本地贴回受保护区域并检查接缝。

以下是两种互斥的示例，前提是已选用中转。按需求只运行其中一条，尺寸和模型按本次任务确定。不要自动切换付费渠道或追加第二次请求。

```bash
# 补边并修复整张壁纸
./imgen --backend relay --quality high --json --image ./canvas.png \
  "自然延伸透明边缘的背景，修复整图模糊，保持主体构图和比例。"
```

```bash
# 严格保留原图，只补边
./imgen --backend relay --json --image ./canvas.png --mask ./mask.png \
  "只在透明边缘延伸背景，保持原有构图和主体位置。"
```

`--mask` 仅支持所选渠道和模型允许蒙版编辑的同步 `relay` 或 `openai` 请求，限单图输入、单图输出。内置 Codex、`serve` 和 `submit` 不支持。

## 同步文生图

```bash
./imgen "生成一张 3D 风格的小龙吉祥物，适合网页 hero 区域，背景干净，单图"
./imgen --count 4 --concurrency 2 "五更琉璃，穿着女仆装在咖啡馆"
./imgen --count 4 --concurrency 2 --json "五更琉璃，穿着女仆装在咖啡馆"
```

默认 text 模式每行输出一个图片路径，`--json` 输出结构化结果。同步命令的 `--count` 范围为 1–1000，默认 1。`--concurrency` 范围为 1–32，默认 2。重复传参时每个值都会在启动前校验。异步 `submit` 由服务端限流。自动化调用须确认 `ok: true`、完成数与预期一致、不同路径对应的文件存在且能完整解码。失败时保留和核对已交付项，不要整批重发。

## 同步图生图

使用本机图片路径作为参考图：

```bash
./imgen --image ./1.png "保留主体构图和姿态，把这张图改成高质量 3D 手办渲染风格，背景更干净，单图"
./imgen --json --image ./1.png "保留主体构图和姿态，把这张图改成高质量 3D 手办渲染风格，背景更干净，单图"
```

多张参考图可以重复 `--image`：

```bash
./imgen --image ./1.png --image ./2.png "参考这些图片的主体特征，生成一张统一风格的高质量视觉图，单图"
```

说明：

- 当前只支持本机文件路径，不支持 URL 或上传文件。
- 同步 `run` 与异步 `submit` 的 `--image` 参数语义一致。
- backend 调用 Codex CLI 时会生成 `<backend.command> exec --json [--config model_reasoning_effort=...] --image ... -- '<prompt>'`。
- `--` 分隔符对原生 Codex CLI 是必需的，否则 variadic `--image` 会吞掉 prompt。
- `ccs codex` 等包装命令不一定兼容；如果 `ccs codex exec --json` 报 `unknown option '--json'`，当前内置 backend 不能直接使用它。

直接使用 Codex CLI 验证底层能力时，先确认可执行文件支持 `exec --json`：

```bash
codex exec --help
codex exec --json -- '$imagegen 生成一张 Q 版小龙吉祥物，白底，单图'
codex exec --json --image ./1.png -- '$imagegen 保留主体构图和姿态，把这张图改成高质量 3D 手办渲染风格，背景更干净，单图'
```

## Agent / OpenClaw / Telegram 集成

本项目只负责生成图片并返回本机文件路径；Telegram、OpenClaw 或其他 agent 需要读取 `images[].path` 指向的文件并上传文件本体，不能把本机路径当作图片 URL 或远端 file id。

集成方应遵守这个最小契约：

1. 按[工作目录查找规则](.agents/skills/imgen/references/imgen-usage.md#finding-repo-root-or-config-cwd)定位可信目录。调用方指定了 `IMGEN_REPO_ROOT` 时，先验证该目录，无效就停止。未指定时，从可信的当前目录向上查找，再检查用户提供的安装路径。源码目录没有 YAML 文件时，可通过 `go.mod` 中的 codex-imgen 模块名和 `cmd/imgen` 目录共同确认。不要扫描整个文件系统。
2. 从该目录运行 `./imgen --json ...`，或服务模式下运行 `./imgen get --json <job-id>`。
3. OpenClaw/TG 场景建议通过 `IMGEN_DELIVERY_DIR` 或 `backend.delivery_dir` 把图片复制到 OpenClaw 可发送的 workspace/media 目录，并用 `delivery_max_files` 管理历史投递文件。需要在核实交付后清理单张源图时再开启 `cleanup_source_thread_dir`。
4. 同步生成成功必须满足 `ok: true` 且期望数量的 `images[].path` 非空；服务任务完成后从 `images[].path` 读取最终文件。
5. 如果 Telegram 返回类似 `Media failed`，优先在 Telegram/OpenClaw 所在环境检查 `images[].path` 是否存在、可读、格式有效，并确认两边共享同一文件系统或已复制文件。

对于需要不同主题的 Telegram 多图请求，OpenClaw 应并发运行多条独立的 `./imgen --json --count 1 --concurrency 1` 命令，每条完成后立刻用 `message` 工具发送对应的 `images[].path`，PNG 原图发送应使用 `forceDocument` 或 `asDocument`，直接发完文件后最终只返回 `NO_REPLY`。

### OpenClaw + Telegram 快速接入

1. 运行 `./skill-sync --apply` 同步 imgen skill，然后重启 OpenClaw。
2. 运行 `./imgen doctor openclaw`，确认 `message send supports --force-document` 为 OK，且没有 FAIL。
3. 在 Telegram 里发一条测试消息，例如：`请生成 3 张不同氛围的猫咪 Mac 壁纸`。
4. 期望收到 3 个图片文件/文档；可以有简短说明和 caption，但不应该看到字面量 `NO_REPLY`。

`NO_REPLY` 是给 OpenClaw 的静默结束信号：图片已经直接发到 Telegram 后，agent 不再追加一条最终文字回复。

完整 OpenClaw 复刻与配置检查清单见 [OpenClaw imgen 集成](./docs/openclaw-imgen-integration.zh-CN.md)。

## 服务模式

可以直接前台启动本地服务：

```bash
./imgen serve
```

也可以使用仓库内脚本在后台运行服务：

```bash
./start.sh
./stop.sh
./restart.sh
```

后台脚本使用 `nohup ./imgen serve`，日志写入 `logs/out.log`。

再在另一个终端提交和查询：

```bash
./imgen submit --count 4 --concurrency 2 "五更琉璃，穿着女仆装在咖啡馆"
./imgen submit --json --count 4 --concurrency 2 "五更琉璃，穿着女仆装在咖啡馆"
./imgen submit --image ./1.png "保留主体构图和姿态，把这张图改成高质量 3D 手办渲染风格，背景更干净，单图"
./imgen status <job-id>
./imgen get <job-id>
./imgen get --json <job-id>
./imgen list
./imgen cancel <job-id>
```

`POST /v1/jobs` 的 `count` 和 `generate.start` 的 `items[].count` 省略时默认生成 1 张。显式传值只接受正整数。传入 0、负数、`null` 等非法值时，HTTP 返回 400，WebSocket 在启动任何图片前拒绝整帧，返回 `session.failed` 和 `retryable: false`。Go 请求结构体的零值 `Count` 会在序列化时省略。旧客户端若显式发送 0，请改为省略字段或传 1。

CLI 显式传入的 `--count` 和 `--concurrency` 每次都必须是正整数。文生图可以省略 `images` 或传空数组。数组为 `null`、路径为空白或 `null` 时，整次请求在启动前拒绝。

**升级服务前先停止旧进程**。旧版本不认识数据库锁。若启动提示有未结束的旧版任务，在确认旧进程已停止后，沿用原后端和配置执行一次 `./imgen serve --adopt-legacy-jobs`。该选项只接管旧任务的收尾，不重发生图请求。后续正常重启省略此选项。禁止新旧版本同时使用同一个数据库。

每个服务使用独立的 SQLite 文件路径，同一文件只允许一个服务实例使用。Unix 下请保留旁边的 `.serve.lock` 文件。`submit` 每次为参考图创建独立快照，未指定并发时采用服务端默认值。单任务上限与共享队列上限同时生效。`cancel` 保留已完成图片，已完成、部分成功或失败的任务返回 HTTP 409。重复取消已取消的任务不会再发事件。

服务客户端拒绝跟随重定向。收到重定向或结果不明时，先核查已有任务，避免重复提交。服务进程最多同时为排队任务和活动批次保留 128 个参考图文件句柄。超出时，新提交会在创建任务前收到 HTTP 429（`reference_capacity`），实时请求会在生成前拒绝整帧。取消任务可以阻止后续进程启动，已经发出的请求仍可能计费。

CLI 等待服务响应的默认上限为 30 秒，响应元数据上限为 4 MiB。超时或响应异常时，任务可能已创建，请先查询已有任务。只有确认请求尚未发出，或服务在建任务前明确拒绝时，CLI 才回收本次创建且未被替换或改写的参考图快照。已受理或结果不明的任务会保留快照。

取消结果无法确认时，服务会停止派发新请求，并在数据库恢复后收尾。请先查询任务状态。旧版本遗留在终态任务下的待处理图片和执行记录也会收尾，父任务不会重新开启。投递过程中目录被替换时，原目录可能留有 `.part` 文件，使用前须核实内容。

服务启动和定期维护时会收尾无人接管的任务。仍有运行项时等租约到期，关闭定期维护时在启动时直接收尾。恢复时重新解码已交付的文件，并核对新版 Codex 投递文件名中的内容摘要。未结束的旧任务若有可核实的最新成功记录，可以找回已落盘的成果。同一文件只计一次，缺失、损坏或只记录了相对路径的图片不计入完成数。旧版相对路径仅保留在数据库中供人工核对，避免重启后在其他工作目录误认同名图片。已取消任务保留有效成果，其余项按取消收尾。任务启动、成功图片登记或终态保存短暂失败时只重试数据库操作，不重发生图请求。结果不明时先核对文件和扣费。

排查重试时，按服务端配置将 `db` 设为已有的 `storage.sqlite_path`，留空时取 `storage.data_dir` 下的 `imgen.db`。只读查看 attempt 记录。

```bash
sqlite3 -readonly "$db" \
  "select job_id,image_index,attempt,status,duration_ms from job_image_attempts where job_id='<job-id>' order by image_index,attempt;"
```

如需进一步判断单次 Codex CLI 调用慢在哪个阶段，可以查看 phase 明细：

```bash
sqlite3 -readonly "$db" \
  "select image_index,attempt,phase,elapsed_ms from job_image_attempt_phases where job_id='<job-id>' order by image_index,attempt,occurred_at_ms;"
```

常见判断方式：

- `process.started` 很晚：启动 Codex CLI 或系统调度慢。
- `stdout.thread_started` 很晚：Codex CLI 初始化、网络或会话创建慢。
- `stdout.turn_started` 到 `image.file_detected` 很久：主要耗时在图片生成或落盘等待。
- `image.file_detected` 到 `stdout.turn_completed` 很久：图片文件已出现，但 Codex turn 还在完成最终响应或内部收尾。
- `stdout.turn_completed` 到 `process.exited` 很久：Codex turn 已完成，但 CLI 进程退出较慢。
- 如果没有 `stdout.turn_completed`，`image.file_detected` 到 `process.exited` 很久：图片文件已出现，但 Codex CLI 收尾退出较慢。
- 如果没有 `image.file_detected`，`stdout.turn_started` 到 `stdout.saved_to` / `process.exited` 很久：主要耗时仍在模型或 imagegen 工具执行链路。
- `process.exited` 到 `parser.completed` 很久：本地解析或 generated_images 目录查找慢。

## WebSocket

服务暴露 `/ws?job_id=<job-id>`，支持按 job 订阅事件。当前支持的事件包括：

- `job.created`
- `job.started`
- `image.started`
- `image.completed`
- `image.failed`
- `image.cancelled`
- `job.completed`
- `job.partial_success`
- `job.failed`
- `job.cancelled`

当前 WebSocket 能力仍偏最小：已有连接升级、按 `job_id` 订阅和事件推送；历史回放与断线恢复后续再完善。

## 输出

- 默认 text 模式一行输出一个图片路径。
- `--json` 输出结构化结果，自动化调用应读取 `images[].path`。
- 多图同步模式下一行一个路径。
- 服务模式通过 `job_id` 查询状态与图片路径。
- maintenance ticker 已接入 `serve`，会做最小巡检、失败状态推进和最终失败通知。
- 失败邮件通知已接入 maintenance 路径；更精细的失败分类与即时通知后续再完善。

## 开发 / 测试

```bash
go test ./...
bash ./build.sh
```

如修改了命令行参数、配置加载或 README，建议同时验证：

```bash
./imgen --help
./imgen --json "生成一张 Q 版小龙吉祥物，白底，单图"
```


---

`codex-imgen` 是独立社区工具，不隶属于 OpenAI，也不是 OpenAI 官方项目。
