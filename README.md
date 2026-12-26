[中文](./README.zh-CN.md)

# codex-imgen

Generate or edit images from the command line. Use Codex by default, or connect to the OpenAI Images API or a compatible relay.

[Install](#installation)　·　[Generate](#synchronous-text-to-image)　·　[Edit](#synchronous-image-to-image)　·　[Images API](#optional-images-api-backend)　·　[Service](#service-mode)

## One image, two outpainting results

Turn an illustration into a **16:10 Mac wallpaper**. Extend the background on both sides and leave room for desktop icons on the right.

<p align="center">
  <a href="./docs/assets/wallpaper/original.jpg"><img width="36%" src="./docs/assets/wallpaper/original.jpg" alt="Original"></a><br>
  <sub>Original · 1400 × 992</sub>
</p>

<p align="center">
  <a href="./docs/assets/wallpaper/standard.webp"><img width="49%" src="./docs/assets/wallpaper/standard.webp" alt="gpt-image-2.0"></a>
  <a href="./docs/assets/wallpaper/sunburst.webp"><img width="49%" src="./docs/assets/wallpaper/sunburst.webp" alt="gpt-image-2.6-sunburst"></a><br>
  <sub>← gpt-image-2.0　 ·　 2880 × 1800　 ·　 gpt-image-2.6-sunburst →</sub>
</p>

This comparison used a mask to extend only the sides while protecting the center. Both runs used the same prompt, source and mask. The left keeps the bright backlight, while the right adds foliage and roof detail.

<details>
<summary>View the shared prompt and generation settings</summary>

The left image used OAuth with the request model `gpt-image-2`. The relay routed the right image to `gpt-image-2.6-sunburst`.

Both used `high` quality. Click any image to view it at full size. Both requests went through the relay at 2944 × 1840. The left request returned 1586 × 992 and the right returned 2944 × 1840. The finished wallpapers above include edge blending and proportional resizing. Both use the same WebP quality setting at full resolution.

> Outpaint just the two transparent vertical side margins of this 16:10 wide summer desktop wallpaper. Match the existing hand-drawn anime background painting precisely, with fine dark linework, deep teal cool shadows, and strong warm white sun bloom. Keep the exact center image at its current scale, position and framing. Do not redraw the existing character or extend the figure. Add background scenery ONLY. On the left continue the wood roof and railing into deep shade with dark green leafy trees, staying aligned at the join. On the right carry the roof beams and perspective through the edge into luminous backlit trees and soft mint foliage. Preserve the light direction, dappled shadows and brush texture. Keep the right quiet and uncluttered for desktop icons. No people or body parts in the newly painted areas, no new objects, no borders, mirrored edges, duplicated structures, text, signage or watermark. Fill the entire canvas edge to edge.

</details>

<details>
<summary>See original-file delivery in OpenClaw and Telegram</summary>

OpenClaw/TG delivery can send generated images as original files, with captions preserved for each result.

![OpenClaw Telegram original-file delivery demo](./docs/assets/openclaw-telegram-delivery-demo.png)

</details>

## Why codex-imgen?

Codex CLI already has image generation. `codex-imgen` focuses on the engineering layer around it:

- Run text-to-image and image-to-image from a simple local CLI
- Use local reference images with repeated `--image` flags
- Submit async jobs and query them later with `status`, `get`, `list`, and `cancel`
- Control candidate generation with `--count` and `--concurrency`
- Subscribe to job-scoped WebSocket events from local tools and agents
- Check OpenClaw/TG original-file delivery contracts and skill sync drift
- Keep structured settings in `configs/config.yaml` and secrets in `.env`

If you only need one image once, native `codex exec` is enough. If you need repeatable generation, batching, job tracking, or local integration, use `codex-imgen`.

## Comparison

| Need | Native `codex exec` | `codex-imgen` |
|---|---:|---:|
| One-off prompt | yes | yes |
| Simple CLI UX | limited | yes |
| Local reference images | manual | yes |
| Batch count/concurrency | manual | yes |
| Async job queue | no | yes |
| Status/list/cancel | no | yes |
| WebSocket events | no | yes |
| Agent/service integration | manual | yes |
| Local YAML config | no | yes |

## Installation

#### Option 1: Download a release archive

Download the archive for your OS/arch from [GitHub Releases](https://github.com/walker1211/codex-imgen/releases), then open a Bash shell in the download directory. This example uses an Apple silicon Mac. For other platforms, replace `darwin-arm64` in both commands with the suffix from the archive (for example, `linux-amd64` or `windows-arm64`).

```bash
tar -xzf codex-imgen-darwin-arm64.tar.gz
cd codex-imgen-darwin-arm64
./imgen --help
```

In Windows PowerShell, run `.\imgen.exe --help` from the extracted directory.

Release archives include the `imgen` and `skill-sync` binaries, `.agents/skills/imgen`, `.openclaw/skills/imgen`, `configs/config.example.yaml`, `.example.env`, README files, and `LICENSE`.

#### Option 2: Build from source

Requires Go. The default backend also needs a signed-in Codex CLI.

```bash
git clone https://github.com/walker1211/codex-imgen.git
cd codex-imgen
bash ./build.sh
./imgen --help
```

The source-build commands above assume a Unix-like shell. On Windows, built binaries are named `imgen.exe` and `skill-sync.exe`.

Run `imgen` from a trusted working directory, even when the binary is on `PATH`. The CLI looks for two optional files there, `configs/config.yaml` and `.env`. With no YAML file, it uses built-in defaults, applicable environment settings and command-line flags. If the YAML file is unreadable or invalid, fix it before continuing.

The CLI reads `.env` even when YAML is absent. Existing process variables take precedence. See [Configuration](#configuration) to customize service, backend or email settings.

Running `./imgen` without arguments or with `help`, `-h` or `--help` prints help without loading configuration or invoking a backend. Use `./imgen -- help` only when you intend to generate from the literal prompt `help`. A prompt must contain non-whitespace text. A missing, null or blank prompt rejects the entire realtime frame before generation.

## Skill Sync

`.agents/skills/imgen/` is the canonical skill source, and `.openclaw/skills/imgen/` is the repository OpenClaw mirror. `skill-sync` always manages `~/.agents/skills/imgen/`. It manages `~/.openclaw/workspace/skills/imgen/` only when `~/.openclaw/` already exists, and `~/.claude/skills/imgen/` only when `~/.claude/` already exists. Missing optional runtime directories are skipped and are not created.

Check whether local installs match the repository sources:

```bash
go run ./cmd/skill-sync --check
```

Copy the repository source into the enabled local installs and update the repository OpenClaw mirror:

```bash
go run ./cmd/skill-sync --apply
```

You can also build first with `bash ./build.sh` and then use the local binary:

```bash
./skill-sync --check
./skill-sync --apply
```

The default behavior is drift checking only; local skill install directories are overwritten only when `--apply` is passed explicitly.

Use `--agents-dir`, `--openclaw-dir`, or `--claude-dir` to override an install directory. An explicit `--openclaw-dir` or `--claude-dir` enables that runtime sync even when its default root does not exist. The former `--codex-dir` option remains available as a compatibility alias for `--agents-dir`.

## OpenClaw doctor

Check whether the local OpenClaw setup satisfies the imgen / Telegram original-file delivery contract:

```bash
./imgen doctor openclaw
```

This read-only command checks the `image_generate` deny rules, main agent `message` exposure, Telegram direct `NO_REPLY` silence, OpenClaw `message send --force-document` support, OpenClaw imgen skill installation/sync state, the `IMGEN_DELIVERY_DIR` / `forceDocument` / `asDocument` call contract, the synchronous CLI JSON success contract, and whether local `backend.delivery_dir` is under an OpenClaw-sendable root. WARN lines do not block; FAIL lines are actionable and mean the configuration, OpenClaw CLI capability, or skill sync needs fixing.

## Configuration

Repository config layout:

- `configs/config.example.yaml`: structured config template committed to git
- `configs/config.yaml`: real local structured config, not committed to git
- `.example.env`: secret template committed to git
- `.env`: real local secrets, not committed to git

Rules:

- Put only sensitive values in `.env`.
- Keep structured configuration in YAML.
- `EMAIL_SMTP_AUTH_CODE` is the SMTP auth code used for email delivery.

Copy only the templates you need. These commands preserve existing files.

```bash
[ -e configs/config.yaml ] || [ -L configs/config.yaml ] || cp configs/config.example.yaml configs/config.yaml
[ -e .env ] || [ -L .env ] || cp .example.env .env
```

The following example shows how to customize `configs/config.yaml`.

```yaml
server:
  listen: 127.0.0.1:18080 # Service listen address; local-only by default
  read_timeout: 5s # HTTP request read timeout
  write_timeout: 30s # HTTP response write timeout

storage:
  data_dir: "" # Service data directory; empty uses the OS user data directory
  sqlite_path: "" # SQLite database path; empty uses data_dir/imgen.db

scheduler:
  global_max_concurrency: 10 # Shared serve-mode generation queue cap for submit async and WebSocket realtime
  default_job_concurrency: 2 # Default per-job concurrency when submit omits --concurrency
  max_job_concurrency: 10 # Maximum per-job concurrency for submit async jobs
  max_count_per_job: 10 # Maximum image count for one submit async job
  maintenance_interval: 5m # Background maintenance interval
  task_lease_timeout: 30m # Background task lease timeout
  max_attempts: 3 # Total Codex startup attempts, including the first

backend:
  type: built_in_codex # Use local Codex CLI with the built-in $imagegen skill
  command: codex # Codex CLI command name or executable path
  model: "" # Empty uses the Codex CLI default model; set this only when pinning a model
  reasoning_effort: "" # Empty inherits Codex CLI config; set a level supported by the selected model
  cwd: "" # Codex CLI working directory; empty uses the current process directory
  timeout: 90s # Timeout for one Codex/imagegen invocation
  delivery_dir: "" # Optional: copy generated images there; OpenClaw/TG can point this at an allowed workspace/media directory
  delivery_max_files: 200 # Codex retention target, protecting active batches. Use 0 to disable cleanup
  cleanup_source_thread_dir: false # Remove the unchanged single source and empty directory after verifying delivery
  prompt:
    prefix: "$imagegen" # Prefix prepended to every prompt
    prelude: | # Fixed prompt prelude for default style/output constraints
      Use the built-in imagegen skill.
      Output a single image.
      Default to web or brand asset scenarios.

realtime:
  enabled: true # Whether to enable the WebSocket realtime generation endpoint
  max_sessions: 4 # Maximum active WebSocket generation sessions
  max_items_per_session: 8 # Maximum items in one WebSocket generate.start frame
  max_count_per_item: 1 # Maximum image count for one realtime item
  item_timeout: 300s # Default timeout for one realtime item
  max_item_timeout: 300s # Maximum client timeout_ms; usually keep this equal to item_timeout

email:
  enabled: false # Whether to enable maintenance failure email notification
  smtp_host: smtp.example.com # SMTP server host
  smtp_port: 465 # SMTP port; 465 uses implicit TLS
  from: from@example.com # Sender email and SMTP login identity
  to: to@example.com # Recipient email
  timeout: 3s # Timeout for one SMTP connection/send attempt
  retry_times: 3 # Maximum email send attempts
  retry_wait_time: 500ms # Wait duration between failed email attempts
  use_proxy: false # SMTP proxying is not supported yet; keep false
```

Configuration fields:

- `server.listen`: service-mode listen address. `127.0.0.1:18080` allows local access only; use `0.0.0.0:18080` only when you intentionally expose it to the network.
- `server.read_timeout`: HTTP request read timeout.
- `server.write_timeout`: HTTP response write timeout.
- `storage.data_dir`: async service data directory. If empty, the user data directory is used. For local development, `./.data` is a good choice.
- `storage.sqlite_path`: SQLite database path. If empty, `data_dir/imgen.db` is used. For local development, `./.data/imgen.db` is a good choice.
- `scheduler.global_max_concurrency`: serve-mode bottom generation queue cap shared by async `submit` jobs and WebSocket realtime; it does not affect local sync shorthand generation with `imgen "prompt"`.
- `scheduler.default_job_concurrency`: default async `submit` job concurrency when `--concurrency` is omitted.
- `scheduler.max_job_concurrency`: maximum async `submit` job concurrency.
- `scheduler.max_count_per_job`: maximum image count for one async job; larger `--count` input is clamped to this value.
- `scheduler.maintenance_interval`: service-mode maintenance interval for checks, failure progression, and failure notification.
- `scheduler.task_lease_timeout`: running-task lease timeout used to detect expired work.
- `scheduler.max_attempts`: total startup attempts per image for synchronous and submitted Codex jobs. Only a confirmed failure to launch the child process permits another attempt. Once the process starts, even a nonzero exit with no output can represent a billed request. Images API calls are never replayed.
- `realtime.enabled`: whether to enable the WebSocket realtime generation endpoint.
- `realtime.max_sessions`: maximum active WebSocket generation sessions at the same time.
- `realtime.max_items_per_session`: maximum items in one WebSocket `generate.start` frame.
- `realtime.max_count_per_item`: maximum image count per realtime item.
- `realtime.item_timeout`: default timeout for one realtime item; realtime no longer has its own backend global queue.
- `realtime.max_item_timeout`: maximum client `timeout_ms`; usually keep it equal to `item_timeout`.
- `backend.type`: generation backend type. Defaults to `built_in_codex`. Also accepts `openai` and `relay`.
- `backend.command`: Codex CLI command. Defaults to `codex`; the built-in backend currently requires this command to support `exec --json`.
- `backend.model`: model name passed to Codex CLI. If empty, the configured Codex backend chooses its default model.
- `backend.reasoning_effort`: optional Codex reasoning effort passed as a per-invocation config override. If empty, the Codex CLI configuration is inherited; supported values depend on the selected model.
- `backend.cwd`: Codex CLI working directory. If empty, the current process working directory is used. `~/` is expanded.
- `backend.timeout`: timeout for one Codex/imagegen invocation. Increase it if generation frequently times out.
- `backend.delivery_dir`: optional delivery directory. When set, generated images are copied there and the copied path is returned. OpenClaw/TG can point this at an allowed workspace/media directory.
- Codex uses a private snapshot of each reference within a batch, with a 32 MiB limit per file. Relative paths use the calling directory first and fall back to `backend.cwd` only if missing. A batch never switches to a namesake in the other directory.
- `backend.delivery_max_files` defaults to 200. Set it to 0 to disable cleanup. Only Codex deliveries whose contents match the SHA-256 digest in their filename are eligible. Edited images, API outputs, older names and unrelated files are preserved. Active batches and references in use can temporarily exceed the target. Readers pin their inputs across output directories and backends. Codex and API requests record a digest for each reference at batch admission and check it before copying or uploading, even if the file size and modification time are unchanged. Cleanup skips busy files without waiting. A batch uses the real directory selected at first delivery. Markers left after a crash, an output write failure or an unrecorded success protect the batch for manual inspection.
- `backend.cleanup_source_thread_dir` defaults to false. When enabled, cleanup verifies the delivered copy and removes only the unchanged single source image and empty directory of the new Codex thread. Ambiguous or multiple files are preserved. Timeout recovery accepts only a single valid PNG from the new thread.
- On macOS and Linux, cleanup moves each candidate into a private subdirectory and verifies its identity and contents again. If the original name is taken, the new file is kept. Inspect any `.imgen-cleanup-*/` directories left by a conflict or interruption before restoring their contents. Cleanup skips files on volumes without safe move support. Windows deletes through the verified file handle.
- `backend.prompt.prefix`: prefix automatically prepended to prompts, usually `$imagegen`.
- `backend.prompt.prelude`: fixed prompt prelude for default style and output constraints.
- `email.enabled`: whether to enable maintenance failure email notification.
- `email.smtp_host`: SMTP server host.
- `email.smtp_port`: SMTP server port. Port `465` uses implicit TLS; other ports use a timeout-controlled standard SMTP connection.
- `email.from`: sender email address and SMTP login identity.
- `email.to`: recipient email address.
- `email.timeout`: timeout for one SMTP connection/send attempt.
- `email.retry_times`: maximum email send attempts.
- `email.retry_wait_time`: wait duration between failed email attempts.
- `email.use_proxy`: email proxy switch. SMTP proxying is not supported yet; setting this to `true` returns a config error.
- `.env` `EMAIL_SMTP_AUTH_CODE`: SMTP auth code or password. Required when email is enabled.

## Optional Images API backend

Codex CLI and `$imagegen` remain the default. To select an image model or use a different provider, configure the relevant variables in your local `.env` or process environment. The two API profiles use separate credentials and never fall back to one another.

| `--backend` | Local settings | Default request model |
| --- | --- | --- |
| `built_in_codex` | Signed-in Codex CLI | Codex tool default |
| `openai` | `IMGEN_OPENAI_API_KEY` | `gpt-image-2.6-sunburst` |
| `relay` | `IMGEN_RELAY_BASE_URL` and `IMGEN_RELAY_API_KEY` | `gpt-image-2` |

**Author-maintained relay service** (optional) supports generation and edits. Existing users can select `relay` with their service token. The service can route eligible requests to Image 2.6 Sunburst and fall back to standard generation when limits are reached. The requested model alone does not prove which route served a request. Your chosen relay receives prompts and reference images and sets its own pricing and model availability. You can also use another compatible provider or connect directly to OpenAI.

```sh
./imgen --backend openai --quality low --size 1024x1024 --json "Orange paper sailboat on a pale blue background"
./imgen --backend relay --image ./boat.png --quality high --json "Keep the composition and make the boat green"
./imgen serve --backend relay
```

- Set `backend.type` for the default. Each of `backend.openai` and `backend.relay` accepts `model`, `quality` and `size`. Override them with `--image-model`, `--quality` or `--size` according to provider support. Agent model, reasoning effort and Codex prompt wrappers apply only to Codex.
- Use an HTTPS relay base with or without a trailing `/v1`. HTTP is allowed only on loopback IPs. The service must accept Bearer auth, JSON generations and multipart edits, returning one image in `data[0].b64_json`. Requests specify PNG. Returned PNG, JPEG and static WebP images are fully decoded for validation and saved unchanged with the detected extension (32 MiB and 24 million pixels maximum). Every reference must also decode as a PNG, JPEG or static WebP within the pixel limit before upload. The combined upload limit is about 32 MiB.
- Each output uses a single non-streaming request. API failures and timeouts are never automatically replayed. Check billing before resubmitting. Sync JSON and job lookups include `images[].usage` when supplied by the upstream. Files go to `backend.delivery_dir` or the data directory's `images/` folder. The Codex delivery file limit does not prune API outputs.
- New API filenames include a SHA-256 digest. The service checks it on storage retries, before announcing success and when recovering interrupted jobs. At restart it checks finished images even if another image in the job still has an active lease. A mismatch leaves the file in place for inspection and excludes it from successful results. Older API filenames allow validation of the image but cannot prove its original contents.
- HTTP 200 can still indicate failure at the response or image level. Failed responses and duplicate `data` or `b64_json` fields are rejected without delivery or automatic retry. Invalid accounting does not discard a valid image. Malformed core counters omit `usage`. Missing values stay unknown and explicit zeros are preserved. Keep the image for reconciliation without regenerating it.
- Keep the relay address and key together in the process environment or together in the local `.env`. A partial batch exits with a nonzero status and includes the completed paths and usage in JSON. Check failed items before retrying.
- For API-backed `serve`, set the same separate random `IMGEN_SERVICE_TOKEN` of at least 24 characters on the server and its clients. Never reuse a provider key. The CLI sends it automatically. HTTP and WebSocket clients use Bearer authentication. Synchronous calls need no local service token.
- API-backed servers bind to a loopback IP and select a profile at startup. Clients cannot set endpoints or credentials. `submit` uses the running service's settings. Realtime reference images must be inside the configured staging directory. Keep this local service private.

### Restoration, outpainting and masked edits

- **Restore or deblur** the whole image with `--image` alone. If the image has already been extended, restore it without adding margins or pasting the blurry original back. Resize locally when the aspect ratio and clarity already meet the goal.
- **Extend and restore** in one request. Fit the entire source proportionally in the center of a transparent canvas with the target aspect ratio. Pass the canvas as a single `--image`. Its transparent margins need no separate `--mask`. Whole-image generation can redraw faces, text and logos. Check them before delivery.
- **Use a mask** only for an explicit mask request, a local change or strict protection while extending the edges. Supply matching PNGs with a fully transparent edit region and opaque protected region in the mask. For pixel accuracy, composite the protected area back locally and inspect the seams.

Choose just one of these examples if you already selected the relay. Choose size and model for the task. Never switch to a paid route or add a second request automatically.

```bash
# Extend and restore a wallpaper
./imgen --backend relay --quality high --json --image ./canvas.png \
  "Extend the scenery into the transparent margins and restore sharpness throughout. Preserve the framing and proportions."
```

```bash
# Extend only the edges and protect the original
./imgen --backend relay --json --image ./canvas.png --mask ./mask.png \
  "Extend only the scenery in the transparent margins. Keep the original framing."
```

`--mask` requires a compatible model on the selected `openai` or `relay` route, with one synchronous input and one output. It is unavailable with built-in Codex, `serve` and `submit`.

## Synchronous text-to-image

```bash
./imgen "Generate a 3D-style baby dragon mascot for a web hero section, clean background, single image"
./imgen --count 4 --concurrency 2 "Kuroneko wearing a maid outfit in a cafe"
./imgen --count 4 --concurrency 2 --json "Kuroneko wearing a maid outfit in a cafe"
```

Text mode prints one image path per line. `--json` prints structured output. For sync generation, `--count` accepts 1–1000 (default 1) and `--concurrency` accepts 1–32 (default 2). Every occurrence is checked before dispatch. The service controls limits for `submit`. Verify `ok: true`, the expected completed count and distinct files that exist and decode fully. Keep partial results and avoid replaying the batch.

## Synchronous image-to-image

Use local image files as references:

```bash
./imgen --image ./1.png "Keep the subject composition and pose, convert this image to a high-quality 3D figure render style, cleaner background, single image"
./imgen --json --image ./1.png "Keep the subject composition and pose, convert this image to a high-quality 3D figure render style, cleaner background, single image"
```

Pass multiple reference images by repeating `--image`:

```bash
./imgen --image ./1.png --image ./2.png "Use these images as subject references and generate one consistent high-quality visual"
```

Notes:

- Only local file paths are supported in this version. URLs and uploads are not supported.
- Synchronous `run` and asynchronous `submit` use the same `--image` semantics.
- The default backend invokes Codex CLI as `<backend.command> exec --json [--config model_reasoning_effort=...] --image ... -- '<prompt>'`.
- The `--` separator is required for the native Codex CLI command because variadic `--image` would otherwise consume the prompt.
- Wrappers such as `ccs codex` are not automatically compatible; if `ccs codex exec --json` reports `unknown option '--json'`, the current built-in backend cannot use it directly.

When verifying native Codex CLI behavior, first confirm that the executable supports `exec --json`:

```bash
codex exec --help
codex exec --json -- '$imagegen Generate a cute baby dragon mascot, white background, single image'
codex exec --json --image ./1.png -- '$imagegen Keep the subject composition and pose, convert this image to a high-quality 3D figure render style, cleaner background, single image'
```

## Agent / OpenClaw / Telegram integration

This project only generates images and returns local file paths. Telegram, OpenClaw, or another agent must read the file pointed to by `images[].path` and upload the file bytes; a local path is not an image URL or a remote file id.

Integrations should follow this minimal contract:

1. Follow the [working directory discovery rules](.agents/skills/imgen/references/imgen-usage.md#finding-repo-root-or-config-cwd). If the caller specifies `IMGEN_REPO_ROOT`, verify it and stop if it is invalid. Otherwise, search upward from the trusted working directory, then check user-provided installation paths. For a source checkout without YAML, verify both the codex-imgen module in `go.mod` and the `cmd/imgen` directory. Do not scan the whole filesystem.
2. Run `./imgen --json ...` from that directory, or use `./imgen get --json <job-id>` in service mode.
3. For OpenClaw/TG, use `IMGEN_DELIVERY_DIR` or `backend.delivery_dir` to copy images into an OpenClaw-sendable workspace/media directory, and use `delivery_max_files` to manage old deliveries. Enable `cleanup_source_thread_dir` only to remove verified single sources after copying.
4. Synchronous success requires `ok: true` and non-empty `images[].path` values for the expected images; service jobs expose final files through `images[].path` after completion.
5. If Telegram reports something like `Media failed`, first check from the Telegram/OpenClaw runtime that `images[].path` exists, is readable, has a valid image format, and is on a shared or copied filesystem.

For Telegram multi-image requests that need distinct themes, OpenClaw should run independent `./imgen --json --count 1 --concurrency 1` commands concurrently, send each completed `images[].path` immediately with the `message` tool, use `forceDocument` or `asDocument` for original PNG delivery, and return exactly `NO_REPLY` after direct delivery.

### OpenClaw + Telegram quick start

1. Run `./skill-sync --apply` to sync the imgen skill, then restart OpenClaw.
2. Run `./imgen doctor openclaw` and confirm `message send supports --force-document` is OK and there are no FAIL lines.
3. Send a Telegram test message, for example: `Generate 3 cat Mac wallpapers with different moods`.
4. Expect 3 image files/documents. Brief status text and captions are fine, but the literal `NO_REPLY` should not be visible.

`NO_REPLY` is the silent completion signal for OpenClaw: after files have been delivered directly to Telegram, the agent should not add a final text reply.

For the full OpenClaw reproduction and configuration checklist, see [OpenClaw imgen Integration](./docs/openclaw-imgen-integration.md).

## Service mode

Start the local service in the foreground:

```bash
./imgen serve
```

Or use the repository scripts to run it in the background:

```bash
./start.sh
./stop.sh
./restart.sh
```

The background script uses `nohup ./imgen serve` and writes logs to `logs/out.log`.

Submit and query from another terminal:

```bash
./imgen submit --count 4 --concurrency 2 "Kuroneko wearing a maid outfit in a cafe"
./imgen submit --json --count 4 --concurrency 2 "Kuroneko wearing a maid outfit in a cafe"
./imgen submit --image ./1.png "Keep the subject composition and pose, convert this image to a high-quality 3D figure render style, cleaner background, single image"
./imgen status <job-id>
./imgen get <job-id>
./imgen get --json <job-id>
./imgen list
./imgen cancel <job-id>
```

For `POST /v1/jobs` and each `generate.start` item, omit `count` to request one image. Explicit values must be positive JSON integers. Zero, negative values and `null` return HTTP 400 or reject the entire WebSocket frame with `session.failed` and `retryable: false` before any item starts. Go request structs omit a zero-valued `Count` when marshaling. Clients that previously sent zero explicitly must omit the field or send 1.

Each CLI `--count` and `--concurrency` must be positive, even when repeated. Omit `images` or pass an empty array for text-to-image. A null array or a blank or null image path rejects the entire request before dispatch.

**Upgrading a service**. Stop the old process first. Older binaries ignore the database lock. If startup reports unfinished jobs from an unlocked version, verify that the previous service has stopped, then run `./imgen serve --adopt-legacy-jobs` once with the same backend and configuration. This allows recovery without resubmission. Omit the flag on subsequent restarts. Never run both versions against the same database.

Use a regular SQLite file path for each service. A second server cannot claim the same database. On Unix, leave its adjacent `.serve.lock` file in place. Each CLI submission stages a fresh snapshot of its inputs. The server supplies omitted concurrency and applies both per-job and shared limits. Cancellation preserves completed images. Completed, partially successful and failed jobs return HTTP 409. Repeating a cancellation emits no further event.

Service clients refuse redirects. Check for an existing job before considering a new submission after a redirect or an uncertain response. The server holds up to 128 reference file handles across queued and active batches. At capacity, extra inputs cause HTTP 429 (`reference_capacity`) before job creation or rejection of the entire realtime frame before generation. Cancellation prevents further launches. Already submitted requests may still be billed.

The CLI waits up to 30 seconds for a service response and accepts up to 4 MiB of metadata. A timeout or malformed reply can leave submission uncertain. Check existing jobs before retrying. The CLI removes its own unchanged input snapshots only when it can confirm the request was never sent or the service rejected it before creating a job. It keeps inputs for accepted and uncertain jobs.

If cancellation cannot be confirmed, dispatch stops while the service reconciles the stored state. Look up the job before taking further action. Recovery also closes pending images and attempts left under terminal jobs by older versions without reopening those jobs. If a delivery directory changes during a request, check the original directory for a retained `.part` file. Verify its contents before use.

Startup and periodic maintenance close abandoned jobs once all running leases expire. If periodic maintenance is disabled, startup closes them immediately. Recovery decodes saved outputs, verifies the content digest in newer Codex filenames and counts each file once. For unfinished legacy jobs, it can restore a verified image from the latest successful attempt if no later attempt superseded it. Missing or damaged files do not count toward completion. Legacy relative paths remain in SQLite for manual inspection. Recovery cannot safely resolve them after a working directory change. Cancelled jobs keep verified successes and close unfinished items. No generation request is replayed. Transient write failures at job startup, image registration or job completion retry only the database operation. Check files and billing before considering a new request.

For existing jobs, set `db` to the server's configured `storage.sqlite_path`, falling back to `imgen.db` under `storage.data_dir`. Inspect attempts in read-only mode.

```bash
sqlite3 -readonly "$db" \
  "select job_id,image_index,attempt,status,duration_ms from job_image_attempts where job_id='<job-id>' order by image_index,attempt;"
```

To locate which part of one Codex CLI invocation is slow, inspect phase details:

```bash
sqlite3 -readonly "$db" \
  "select image_index,attempt,phase,elapsed_ms from job_image_attempt_phases where job_id='<job-id>' order by image_index,attempt,occurred_at_ms;"
```

Common interpretation:

- Late `process.started`: Codex CLI startup or OS scheduling is slow.
- Late `stdout.thread_started`: Codex CLI initialization, network, or session creation is slow.
- Long gap from `stdout.turn_started` to `image.file_detected`: most time is waiting for image generation or file availability.
- Long gap from `image.file_detected` to `stdout.turn_completed`: the image file is already present, but Codex is still completing its final response or internal turn cleanup.
- Long gap from `stdout.turn_completed` to `process.exited`: the Codex turn is complete, but the CLI process exit is slow.
- If `stdout.turn_completed` is missing, a long gap from `image.file_detected` to `process.exited` means the image file is already present, but Codex CLI cleanup/exit is slow.
- If `image.file_detected` is missing, a long gap from `stdout.turn_started` to `stdout.saved_to` / `process.exited` still points to the model or imagegen tool execution chain.
- Long gap from `process.exited` to `parser.completed`: local parsing or generated_images directory lookup is slow.

## WebSocket

The service exposes `/ws?job_id=<job-id>` for job-scoped event subscriptions. Current event types include:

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

The WebSocket implementation is intentionally minimal: it supports connection upgrade, `job_id` subscriptions, and event pushes. Historical replay and reconnect recovery are future work.

## Output

- Text mode prints one image path per line.
- `--json` prints structured output; automation should read `images[].path`.
- Multi-image sync mode prints one path per line.
- Service mode supports querying status and image paths by `job_id`.
- The maintenance ticker is wired into `serve` for minimal checks, failure progression, and final failure notification.
- Failure email notification is wired into the maintenance path; richer failure classification and immediate notification are future work.

## Development / Testing

```bash
go test ./...
bash ./build.sh
```

When changing CLI flags, config loading, or README content, also verify:

```bash
./imgen --help
./imgen --json "Generate a cute baby dragon mascot, white background, single image"
```


---

`codex-imgen` is an independent community tool and is not affiliated with OpenAI.
