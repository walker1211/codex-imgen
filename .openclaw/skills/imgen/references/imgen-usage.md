# imgen Usage Reference

This reference is platform-neutral. OpenClaw or another local agent can use it to decide how to call `imgen`.

## What imgen does

`imgen` is a Go CLI for Codex CLI’s built-in `$imagegen` workflow and two Images API profiles. It supports synchronous image generation, local asynchronous service jobs, and realtime WebSocket generation when `imgen serve` is running.

## Optional Images API

Only use a paid route selected by the user or already configured for an authorized generation. Examples for separate requests include `./imgen --json --backend openai --quality low --size 1024x1024 "prompt"` or `./imgen --json --backend relay --image ./ref.png "prompt"`. Both support `--image-model`. The service selects its backend at startup with `serve --backend`. Paid service modes and clients require a separate local `IMGEN_SERVICE_TOKEN`. On partial failure retain completed paths and never retry the batch automatically. Never direct an official key to a relay. Use the variable names documented in `.example.env` with private values from the environment or `.env`. Never print them. Relay routing may substitute a model according to server policy. Report actual returned usage when available. Do not resend an uncertain request. Prompts and reference images go to the selected provider.

The API requests PNG. Valid static PNG, JPEG and WebP responses keep the original bytes and use `.png`, `.jpg` or `.webp` according to decoded format. Limits are 32 MiB and 24 million pixels per output. Validate the actual format and dimensions. If PNG is required but another valid format arrived, keep the original and convert locally to a separate PNG if appropriate. Never rename an extension or resend for format alone.

## Choose the edit

Choose one workflow per requested output. Keep the selected backend and model. Determine the desired aspect ratio and supported size from the request and provider capabilities. The examples using `--backend relay --quality high` apply only to an already selected relay and a high-quality request. They set no global defaults. Do not chain generation calls.

| User goal | Action |
| --- | --- |
| Already sharp, correct aspect ratio, only dimensions differ | Resize locally, preserving aspect ratio. If dimensions also match, no processing is needed. |
| Sharpen or deblur, including an already extended wallpaper | Use one whole-image `--image` edit of the current frame without `--mask`. Do not extend again or paste the blurry original back. |
| Fit the entire image to a different aspect ratio and improve detail | Center it on a transparent canvas and request both extension and restoration in one whole-image edit. |
| Explicit mask, local change or strict preservation with only new margins filled | Use a separate alpha mask on a supported route. Composite protected pixels locally where exact preservation matters. |

Whole-image edits may redraw faces, lettering and logos. Warn the user about this tradeoff. Inspect those details, framing and joins before delivery. If exact pixels and deblurring are requested for the same area, clarify which takes priority. Preserving the full composition alone does not require a mask.

### Whole-image restoration

For an existing frame, use the original or already extended file directly. The configured route remains in effect.

```bash
./imgen --json --image "$src" "Restore fine details and reduce blur across the full frame. Preserve composition, identity, text and logos. Avoid halos and invented details."
```

### Prepare a canvas when the aspect ratio changes

Set `src` to the input and `size` to the chosen target dimensions in `WIDTHxHEIGHT` form. With ImageMagick 7, fit the entire oriented frame proportionally, without cropping or stretching. Use a private temporary directory. Record the fitted rectangle for any strict compositing. If original pixels must remain exact, choose a canvas large enough to fit the unscaled frame and omit `-resize "$size"`.

```bash
work=$(mktemp -d) || exit 1
magick "$src" -auto-orient -resize "$size" -gravity center -background none \
  -extent "$size" -strip "PNG32:$work/canvas.png" || exit 1
```

For extension and restoration, pass only this canvas. Its transparent margins guide composition. They do not create a separate API mask. The following example uses a selected relay.

```bash
./imgen --json --backend relay --quality high --size "$size" --image "$work/canvas.png" \
  "Fill the transparent margins with matching scenery and restore detail across the whole image. Keep the full composition, identity, text and logos intact."
```

Do not paste the unenhanced center back or run a second restoration pass. Preserve the returned file and verify its actual dimensions even when a size was requested.

### Masked edits and strict margin-only extension

Use this alternative only for a requested mask, a defined local edit or strict protection. Check `./imgen --help` for `--mask`. It requires synchronous `relay` or `openai`, one input PNG, one same-size mask PNG and one output. Never attach the mask as another reference. If unsupported, explain the limitation and keep the existing route.

Use a fully transparent area for edits and opaque pixels for protection. Check the mask dimensions and alpha channel. A grayscale image without transparency is insufficient. For local edits, match the mask to the selected area and clarify an ambiguous boundary. For margin-only extension, prepare the canvas above and skip the whole-image generation example. With an opaque original, a matching mask can be derived from the canvas alpha.

```bash
magick "$work/canvas.png" -channel RGB -evaluate set 100% +channel \
  -strip "PNG32:$work/mask.png" || exit 1
```

If the source contains transparent holes, protect the entire placed rectangle in the mask instead. Confirm that only the intended margins are transparent before submitting. The following example uses a selected relay.

```bash
./imgen --json --backend relay --quality high --size "$size" --image "$work/canvas.png" \
  --mask "$work/mask.png" "Fill only the transparent margins with matching scenery. Preserve the original frame, scale and perspective."
```

A mask cannot guarantee pixel fidelity. For strict preservation, align the generated background to the prepared canvas, composite the protected source locally at its recorded placement and verify those pixels and the joins. Keep any feathering outside the protected region. Keep the paid output and clean up only temporary inputs after verification.

## Required local setup

`imgen` has two local requirements:

1. An `imgen` executable.
2. A config working directory containing `configs/config.yaml`.

From a fresh repository checkout:

```bash
test -e configs/config.yaml || cp configs/config.example.yaml configs/config.yaml
test -e .env || cp .example.env .env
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

### Validate results

In text mode expect one path per completed image and a successful exit. For JSON, require `ok: true`, completed status, matching requested count and completed count, no failures and one successful `images[].path` per requested index. Each returned path must be distinct, belong to this request and point to a readable, nonempty regular file that fully decodes locally. Inspect format, dimensions and any user constraints. A filename or readable header alone cannot establish integrity.

Inspect stdout even on nonzero exit. In particular a paid batch can return `partial_success`, `ok: false` and valid `done` entries along with failed or cancelled items. Preserve and report verified results by index, missing items and unknown outcomes separately. Do not resend any part of the request automatically.

For multi-candidate generation, use `--count` / `--concurrency` for quantity. Keep the prompt phrased as a single-image request, such as `生成 1 张...` or `单图`; do not also ask for `生成 N 张` or `输出 N 张不同构图` inside the prompt.

## Synchronous image-to-image

Use local file paths with repeated `--image` flags:

```bash
./imgen --image ./1.png "保留主体构图和姿态，把这张图改成高质量 3D 手办渲染风格，背景更干净，单图"
./imgen --json --image ./1.png "保留主体构图和姿态，把这张图改成高质量 3D 手办渲染风格，背景更干净，单图"
./imgen --image ./1.png --image ./2.png "参考这些图片的主体特征，生成一张统一风格的高质量视觉图，单图"
```

Current image input is local file paths only. Do not pass image URLs.

## Codex compatibility

The configured `backend.command` must be one executable supporting `exec --json`. A wrapper such as `ccs codex` lacking that interface is incompatible. Inspect local help only. An exit code of zero, an agent message or a `Saved to` URI alone cannot prove delivery. Use the validated `imgen` result for consumers. See `troubleshooting.md` for thread discovery and recovery. No native or paid image probes are part of diagnosis.

## Service mode

Use service mode for managed jobs, job notifications or realtime streaming. Starting or restarting the service and submitting or cancelling jobs are separate actions. Use only those the user requested.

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

`submit --json` creates a job and returns a job id and status. To inspect it, poll `get --json <job-id>` with backoff and a bounded wait. Stop at `completed`, `partial_success`, `failed` or `cancelled`. A successful lookup (`ok: true`) can still describe a failed job. Compare the server's effective count with the original request and validate each returned image as above. Report any cap or shortfall. Keep the job id if the wait expires. Never submit again to resume polling.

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

Validate each `image.completed` path locally. Match item IDs, image indexes and requested counts against terminal events. A disconnect leaves unconfirmed items unknown. Never replay the start frame automatically.

## Configuration boundaries

Configuration files include

- `configs/config.example.yaml` — committed structured config template.
- `configs/config.yaml` — local structured config, not committed.
- `.example.env` — committed secret template.
- `.env` — local secret values, not committed.

Relevant settings include

- `server.listen` controls service binding. Keep paid services on loopback.
- `storage.data_dir` and `storage.sqlite_path` control service data and SQLite paths.
- `scheduler.global_max_concurrency` controls the service queue shared by submit jobs and realtime sessions. A submit job also uses the requested concurrency or `scheduler.default_job_concurrency`, capped by `scheduler.max_job_concurrency` and the effective image count. `scheduler.max_count_per_job` caps that count. Synchronous CLI runs independently.
- `backend.command` defaults to `codex` and must be a single executable that accepts `exec --json`.
- `backend.model` selects the Codex agent that invokes `$imagegen`; it is passed with `--model` when set and otherwise inherits the backend default. Do not describe it as the image-generation model.
- `backend.reasoning_effort` is passed per invocation as `--config model_reasoning_effort=...`; when empty, imgen inherits the Codex CLI configuration. Supported levels depend on `backend.model`, and the skill does not set this value.
- `backend.cwd` is passed to Codex CLI as `--cd` when set.
- `IMGEN_DELIVERY_DIR` overrides `backend.delivery_dir` in the generating process. Codex can copy to this directory. API profiles write directly there or to the data directory’s `images/` folder.
- `backend.prompt.prefix` normally remains `$imagegen` and is prepended to the prompt text.
- `email.enabled` enables maintenance failure email notification.
- `.env` key `EMAIL_SMTP_AUTH_CODE` supplies SMTP auth when email is enabled.

### Determine the model

Check the exact synchronous command or the running service's startup options and configuration. The client does not choose the service backend. A nonempty `--backend` overrides `backend.type` in `configs/config.yaml` (default `built_in_codex`). Read only the relevant keys with a YAML parser. Inspect the selected profile rather than matching every key named `model`.

- For `built_in_codex`, agent and reasoning settings above apply only to the Codex agent. The image model and tool quality cannot be inferred from those settings, token counts or output size.
- For `relay` and `openai`, `--image-model`, `--quality` and `--size` override corresponding values in `backend.relay` or `backend.openai` for that run or service instance. These are request parameters. Routing can change the model. `images[].usage` contains optional token counters only.
- Report the actual model only if existing authoritative provider records for the same request identify it. Otherwise mark it unknown. Without the active config or startup options, label documented defaults as defaults and leave the active selection unconfirmed.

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
  "status": "completed",
  "count": 1,
  "completed": 1,
  "failed": 0,
  "images": [
    {"index": 1, "status": "done", "path": "/local/path.png", "uri": "file:///local/path.png"}
  ]
}
```

Apply the full result checks above before delivery. Per-image `status: "done"` is valid.

### Telegram delivery

- When authorized, send each verified returned `path` to the current/original chat with OpenClaw’s `message` tool.
- Set `forceDocument: true` or `asDocument: true` for PNG wallpapers or other original-quality files.
- After complete direct delivery, reply only `NO_REPLY`. For partial results, report missing items in the authorized flow. If `message` is unavailable, return one `MEDIA:/absolute/path` line per verified image.
- For distinct themes, run independent `--count 1 --concurrency 1` commands concurrently when supported, poll every background session, and deliver each successful path immediately. Do not retry failed items automatically.
- Keep delivery in the same user-visible flow; do not rely on heartbeat or async process-completion messages.

Do not call `image_generate`, fall back to direct `codex exec`, or reuse old paths unless the user explicitly requested existing files.

### Service and realtime routes

- Use `submit --json` only to create a new managed job. Inspect existing jobs with `get --json <job-id>` or `/ws?job_id=<job-id>`.
- Use `/v1/realtime/generate/ws` only when `imgen serve` is running and live per-item events are required. Read paths from `image.completed`; realtime creates neither submit jobs nor store rows.

Do not assume public network binding, broad filesystem scans, ccs compatibility, secrets in prompts, or a known repository root.
