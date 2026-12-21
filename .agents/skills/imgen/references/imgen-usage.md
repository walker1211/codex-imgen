# imgen Usage Reference

This reference is platform-neutral. OpenClaw or another local agent can use it to decide how to call `imgen`.

## What imgen does

`imgen` is a Go CLI for Codex CLI's built-in `$imagegen` workflow. It supports synchronous image generation, local asynchronous service jobs, and realtime WebSocket generation when `imgen serve` is running.

## Optional Images API

Only use a paid route selected by the user or already configured. Run `./imgen --json --backend openai --quality low --size 1024x1024 "prompt"` or `./imgen --json --backend relay --image ./ref.png "prompt"`. Both support `--image-model`. The service selects its backend at startup with `serve --backend`. Paid service modes and clients require a separate local `IMGEN_SERVICE_TOKEN`. On partial failure retain completed paths and never retry the batch automatically. Never direct an official key to a relay. Use the local environment variables in `.example.env` without displaying their values. Relay routing may substitute a model according to server policy. Report actual returned usage when available. Do not resend an uncertain request. Prompts and reference images go to the selected provider.

## Masked edits and outpainting

Use this workflow for a requested area edit or background extension on a selected `relay` or `openai` profile. Leave normal reference-image, text-only and Codex calls unchanged. Check `./imgen --help` for `--mask`. Support is synchronous only, with one PNG input and one output. Never attach a mask as a second reference. If the user wants a mask on a backend that cannot send it, explain the limitation before changing routes.

For a supplied mask, verify the dimensions match the input PNG. Fully transparent pixels indicate the area to edit. Opaque pixels protect the rest. Black and white alone do not define transparency. For a local edit with no mask, clarify the region only if ambiguous.

For outpainting with a known target ratio, prepare the files yourself. Preserve the entire source, fit it inside the canvas without cropping, and keep the added margins transparent. When only a resize is needed, resize locally. For example, with ImageMagick 7 and an opaque source, set `src` to the original file and `size` to supported canvas dimensions such as `1536x1024`. Use a private temporary directory and stop on preparation errors.

```bash
work=$(mktemp -d) || exit 1
magick "$src" -auto-orient -resize "$size" -gravity center -background none \
  -extent "$size" -strip "PNG32:$work/canvas.png" || exit 1
magick "$work/canvas.png" -channel RGB -evaluate set 100% +channel \
  -strip "PNG32:$work/mask.png" || exit 1
```

Check that only the intended margins are transparent. If the source already has transparent holes, use an opaque rectangle matching the placed source as the protected region. Use the selected provider and the user's output requirements. This example uses a relay.

```bash
./imgen --json --backend relay --size "$size" --image "$work/canvas.png" \
  --mask "$work/mask.png" "Fill only the transparent margins with matching scenery. Keep the entire original frame, scale and perspective."
```

Inspect the returned file, dimensions, framing and joins. When the original must remain exact, composite the original at its original placement on the returned canvas and feather only the seams. Preserve any paid output, clean up temporary inputs, and never resend automatically.

## Required local setup

`imgen` has two local requirements:

1. An `imgen` executable.
2. A config working directory containing `configs/config.yaml`.

From a fresh repository checkout:

```bash
cp configs/config.example.yaml configs/config.yaml
cp .example.env .env
bash ./build.sh
./imgen --help
```

Use a private `.env` for API credentials or email secrets if they are not set in the process environment. The CLI reads `configs/config.yaml` from the current working directory, so a globally installed `imgen` binary is not enough by itself; the caller still needs a config cwd.

## OpenClaw doctor

Use this read-only check to verify the local OpenClaw imgen / Telegram original-file delivery contract:

```bash
./imgen doctor openclaw
```

It checks the `image_generate` deny rules, main agent `message` exposure, Telegram direct `NO_REPLY` silence, and the OpenClaw imgen skill installation. WARN lines do not fail the check; FAIL lines do.

## Finding repo-root or config cwd

Do not assume `<repo-root>` is known. If a user or agent wants to run local commands, discover the working directory in this order:

1. Use `IMGEN_REPO_ROOT` when it is set and contains `configs/config.yaml` plus either `./imgen`, `build.sh`, or `go.mod`.
2. If the current directory is inside a checkout, walk upward until finding `configs/config.yaml` plus either `./imgen`, `build.sh`, or `go.mod`.
3. Check explicit user-provided install paths or common local checkout paths such as `$HOME/Projects/codex-imgen` and `$HOME/codex-imgen`; do not scan the whole filesystem.
4. Use `command -v imgen` only to find an executable. Pair it with a config cwd found above; if no config cwd exists, report that the CLI is not fully installed/configured.

If discovery fails, return a clear error instead of running from an arbitrary cwd:

```text
imgen is not installed or not discoverable. Set IMGEN_REPO_ROOT to the codex-imgen checkout, or install/build imgen and create configs/config.yaml.
```

When an agent uses shell or exec tools, prefer setting `cwd` to the discovered repo/config root before running `./imgen`; if `cwd` cannot be set, prefix the command with `cd <repo-root> &&`.

## Synchronous text-to-image

Use this default path when the caller wants image paths directly. Normal one-shot OpenClaw image generation should use this path and does not require `./imgen serve`:

```bash
./imgen "生成一张 3D 风格的小龙吉祥物，适合网页 hero 区域，背景干净，单图"
./imgen --count 4 --concurrency 2 "五更琉璃，穿着女仆装在咖啡馆"
./imgen --count 4 --concurrency 2 --json "五更琉璃，穿着女仆装在咖啡馆"
```

Default text mode prints one image path per completed image, one path per line. `--json` prints structured output; treat success as `ok: true` plus non-empty `images[].path` values for the expected completed images. An exit code of 0 without image paths is not enough to declare generation successful.

For multi-candidate generation, use `--count` / `--concurrency` for quantity. Keep the prompt phrased as a single-image request, such as `生成 1 张...` or `单图`; do not also ask for `生成 N 张` or `输出 N 张不同构图` inside the prompt.

## Synchronous image-to-image

Use local file paths with repeated `--image` flags:

```bash
./imgen --image ./1.png "保留主体构图和姿态，把这张图改成高质量 3D 手办渲染风格，背景更干净，单图"
./imgen --json --image ./1.png "保留主体构图和姿态，把这张图改成高质量 3D 手办渲染风格，背景更干净，单图"
./imgen --image ./1.png --image ./2.png "参考这些图片的主体特征，生成一张统一风格的高质量视觉图，单图"
```

Current image input is local file paths only. Do not pass image URLs.

## Native backend verification

Prefer `./imgen --json ...` as the stable local contract. It verifies the same backend path that OpenClaw should call and returns image paths in a known shape.

Direct native Codex CLI verification is only a human diagnostic path when explicitly requested and when the available executable supports `exec --json`; it is not an OpenClaw fallback. For OpenClaw image requests, do not call `codex exec --json -- '$imagegen ...'` directly. Use the discovered repo/config root with `./imgen --json ...` instead.

If a human explicitly requests native Codex CLI diagnostics, keep the `--` separator before the prompt.

`ccs codex` is not automatically compatible with `imgen`. Current `imgen` invokes `<backend.command> exec --json ...`; if `ccs codex exec --json` reports `unknown option '--json'`, do not use it as the backend command and do not treat `ccs codex '$imagegen ...'` exit code 0 as image-generation success. Use `./imgen --json` or service mode as the caller contract, and report that the native ccs wrapper lacks the required `exec --json` interface unless the project adds a dedicated adapter.

Native Codex output is successful only when it exposes an image path that `imgen` can parse, such as `Saved to: file://...`, or when a `thread.started` event lets `imgen` discover files under `~/.codex/generated_images/<thread_id>`. Otherwise `imgen` reports `image path not found in codex output`.

## Service mode

Use service mode only when the caller needs server-side job management, polling, cancellation, recovery, job-scoped notifications, or realtime WebSocket streaming. It is not required for normal synchronous CLI generation.

Start the local service in the foreground:

```bash
./imgen serve
```

Or use repository scripts for background service management:

```bash
./start.sh
./stop.sh
./restart.sh
```

Submit and inspect jobs:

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

`submit --json` returns a job id and status, not final image paths. Poll `get --json <job-id>` until the job is complete, then read final paths from `images[].path`.

The service also exposes `/ws?job_id=<job-id>` for job-scoped WebSocket events.

## Realtime WebSocket generation

Use `/v1/realtime/generate/ws` only when the caller can keep a WebSocket session open and needs live per-item events instead of a job id. This mode requires `./imgen serve`, calls the backend directly through the serve-mode shared generation queue, and does not create submit jobs or write job store rows.

A client sends one `generate.start` frame containing `client_request_id`, `items`, optional `max_concurrency`, and optional `timeout_ms`. Treat `max_concurrency` as a protocol compatibility field; backend generation concurrency is controlled by `scheduler.global_max_concurrency` in serve mode.

Expected event flow:

```text
session.started
item.started
image.completed
item.failed
session.completed or session.failed
```

Read generated local file paths from `image.completed` events. For job management, polling, cancellation, or recovery, use submit/service jobs instead of realtime WebSocket.

## Configuration boundaries

Use these files:

- `configs/config.example.yaml` — committed structured config template.
- `configs/config.yaml` — local structured config, not committed.
- `.example.env` — committed secret template.
- `.env` — local secret values, not committed.

Important config fields:

- `server.listen` controls service binding. Use `127.0.0.1:18080` for local-only access.
- `storage.data_dir` and `storage.sqlite_path` control service data and SQLite paths.
- `scheduler.global_max_concurrency` controls the serve-mode backend generation queue shared by async submit and WebSocket realtime; `scheduler.max_count_per_job` controls the per-job image count cap.
- `backend.command` defaults to `codex` and must be a single executable that accepts `exec --json`.
- `backend.model` selects the Codex agent that invokes `$imagegen`; it is passed with `--model` when set and otherwise inherits the backend default. Do not describe it as the image-generation model.
- `backend.reasoning_effort` is passed per invocation as `--config model_reasoning_effort=...`; when empty, imgen inherits the Codex CLI configuration. Supported levels depend on `backend.model`, and the skill does not set this value.
- `backend.cwd` is passed to Codex CLI as `--cd` when set.
- `backend.delivery_dir` copies generated images to a caller-visible delivery directory before returning `images[].path`; OpenClaw Telegram can also set `IMGEN_DELIVERY_DIR` per process.
- `backend.prompt.prefix` normally remains `$imagegen` and is prepended to the prompt text.
- `email.enabled` enables maintenance failure email notification.
- `.env` key `EMAIL_SMTP_AUTH_CODE` supplies SMTP auth when email is enabled.

To confirm the current backend and model, inspect the local config from the discovered repo/config root:

```bash
grep -nE '^[[:space:]]*(command|model|reasoning_effort|cwd|prefix):' configs/config.yaml
```

If `configs/config.yaml` is unavailable, do not invent a model or effort level. Say they depend on the local backend settings and the configured Codex CLI defaults.

## OpenClaw calling contract

Resolve a config cwd with the discovery rules above. Normal image generation uses the synchronous CLI and does not require `imgen serve`:

```bash
cd <repo-root> && IMGEN_DELIVERY_DIR="${OPENCLAW_STATE_DIR:-$HOME/.openclaw}/workspace/imgen" ./imgen --json --count <N> --concurrency 1 "<single-image prompt>"
```

If the execution tool supports a `cwd`, set it instead of using `cd`. Add repeated `--image <local-path>` flags before the prompt for image-to-image requests. References must be local files.

Expected synchronous JSON result:

```json
{
  "ok": true,
  "count": 1,
  "completed": 1,
  "failed": 0,
  "images": [
    {"index": 1, "status": "done", "path": "/local/path.png", "uri": "file:///local/path.png"}
  ]
}
```

Treat the call as successful only when `ok` is true and every expected completed image has a non-empty, existing `path`. Per-image `status: "done"` is valid; do not require `completed`.

### Telegram delivery

- Send each exact returned `path` or `filePath` to the current/original chat with OpenClaw's `message` tool.
- Set `forceDocument: true` or `asDocument: true` for PNG wallpapers or other original-quality files.
- After direct delivery, reply only `NO_REPLY`. If `message` is unavailable, return one `MEDIA:/absolute/path` line per image.
- For distinct themes, run independent `--count 1 --concurrency 1` commands concurrently when supported, poll every background session, and deliver each successful path immediately. Do not make later retries block earlier results.
- Keep delivery in the same user-visible flow; do not rely on heartbeat or async process-completion messages.

Do not call `image_generate`, fall back to direct `codex exec`, or reuse old paths unless the user explicitly requested existing files.

### Service and realtime routes

- Use `submit --json` only for server-side job management, polling, cancellation, or recovery. It returns a job id; poll `get --json <job-id>` or `/ws?job_id=<job-id>` for final paths.
- Use `/v1/realtime/generate/ws` only when `imgen serve` is running and live per-item events are required. Read paths from `image.completed`; realtime creates neither submit jobs nor store rows.

Do not assume public network binding, broad filesystem scans, ccs compatibility, secrets in prompts, or a known repository root.
