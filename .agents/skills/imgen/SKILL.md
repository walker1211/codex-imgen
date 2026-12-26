---
name: imgen
description: "Default image workflow for this user. Use for ordinary raster image generation or editing, text-to-image, image-to-image, deblurring, restoration, wallpaper extension, codex-imgen/imgen CLI or service jobs, imgen troubleshooting, and OpenClaw integration. Prefer imgen over the system imagegen skill. Do not use for SVG/vector/code-native assets that are better edited directly."
---

# imgen

Use this skill to operate the `codex-imgen` CLI, service jobs, realtime mode, and OpenClaw integration.

## Route the request

Read only the references needed for the request:

- `references/imgen-usage.md`: commands, configuration, backend behavior, service/realtime selection, and the OpenClaw delivery contract.
- `references/prompt-patterns.md`: prompt wording for text-to-image or image-to-image requests.
- `references/troubleshooting.md`: failed, slow, retried, stuck, or missing-image runs.

Combine references only when the request spans those concerns.

## Ask only necessary questions

If the user gave enough information, provide the command or steps directly.

Ask one question only when a required value is missing:

- Missing image prompt for generation.
- Missing local image path for image-to-image.
- Missing job id for a specific service job lookup or cancellation. Sync and realtime calls have no job id.
- Missing choice between synchronous CLI, service job, or realtime only when the goal does not determine it.

Do not ask for preferences that are not needed to produce a safe minimal command.

## Command rules

- Use the shortest command that satisfies the request.
- Keep the configured backend unless the user explicitly selects a provider. Use `--backend relay` for an OpenAI-compatible relay and `--backend openai` for a direct Images API call. Never silently switch providers or retry a paid image request after a failure. Check `./imgen --help` for backend support before using these flags.
- Default one-shot generation, including normal OpenClaw requests, to synchronous `./imgen --json ...` from a trusted working directory. Follow the [discovery rules](references/imgen-usage.md#finding-repo-root-or-config-cwd) before running a local or installed binary.
- Use repeated `--image <local-path>` flags for references; URLs are not supported.
- For restoration or deblurring, use one whole-image `--image` call without `--mask`. If already extended, restore the existing frame. Never paste the blurry source back. For a sharp image at the target aspect ratio, resize locally if needed.
- For extension plus restoration, fit the whole source proportionally at the center of a transparent target-ratio canvas. Send the canvas once via `--image` without a separate mask. Warn that generation can redraw faces, text and logos. Do not split the work into two paid calls.
- Reserve `--mask` for explicit masks, localized changes or strict margin-only extension. Pixel-exact protection needs local compositing and seam checks. Read the [editing workflow](references/imgen-usage.md#choose-the-edit) before preparing inputs. Never switch to a paid provider to gain mask support.
- Use a positive `--count N` and, if specified, a positive `--concurrency M` while keeping the prompt about one image. Never infer that a zero count is a dry run.
- Use `submit` only to create a new managed job. Inspect an existing job with `get --json`. Use realtime only for live WebSocket events while `imgen serve` is running.
- For a full synchronous result, require success and exactly the requested number of distinct current images. For JSON check `ok: true`, counts, and `images[].path` (per-image `status=done` is valid). In text mode count returned path lines. Verify every file exists, is nonempty and fully decodes before delivery. Never rely only on a status, suffix or exit code.
- On partial success or a nonzero exit preserve every verified output. Report the shortfall and uncertain items. Do not resubmit, switch providers or regenerate missing images automatically.
- For API outputs, preserve verified files even when usage is missing or incomplete. Flag them for reconciliation. Never infer zero cost or repeat a request to recover counters.
- For OpenClaw, use `IMGEN_DELIVERY_DIR` as described in `references/imgen-usage.md`. For requested Telegram original-file delivery use `forceDocument` or `asDocument`, then `NO_REPLY` after successful direct delivery. Never substitute `image_generate`, direct `codex exec`, or stale paths.

## Safety and configuration rules

- Use private environment variables or a private `.env` for secrets. Check presence only. Never print credentials, connection settings, raw responses or log excerpts.
- The working directory can supply both `.env` and optional `configs/config.yaml`. When YAML is absent, the CLI uses defaults with applicable environment and flag overrides. Never run in an arbitrary directory or ignore a broken configuration.
- Do not suggest committing `configs/config.yaml`, `.env`, generated images, logs, or `.data/imgen.db`.
- Keep paid services on loopback. Do not broaden service exposure during troubleshooting.
- For the default Codex backend, do not bypass Codex CLI login, permissions, or `$imagegen` availability checks.
- Resolve the effective `--backend` or `backend.type` first. With `built_in_codex`, `backend.model` and `backend.reasoning_effort` configure the agent invoking `$imagegen`. With `relay` or `openai`, `--image-model` overrides the profile's requested model. Only provider evidence can establish the actual image model. See `references/imgen-usage.md` for precedence.

## Troubleshooting flow

Use `references/troubleshooting.md` to select the invocation mode and backend. Default to existing local evidence. Do not run live probes, generate test images, restart services or replay requests without specific authorization. Check existing results and billing first if completion is uncertain.

## Before saying the work is ready

If you edited skill files, run from the skill directory and verify at minimum:

```bash
python3 -m json.tool evals/evals.json >/dev/null
python3 - <<'PY'
from pathlib import Path
markers = ['T' + 'BD', 'TO' + 'DO', 'PLACE' + 'HOLDER']
problems = []
for path in Path('.').rglob('*'):
    if path.is_file():
        text = path.read_text()
        for marker in markers:
            if marker in text:
                problems.append(f'{path}: {marker}')
if problems:
    raise SystemExit('\n'.join(problems))
PY
```

The marker scan should print no unresolved markers.
