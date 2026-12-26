# imgen troubleshooting

## Start with existing evidence

Do not make live probes, generate test images, resubmit a job, replay a WebSocket frame, restart a service or switch providers by default. A timeout, lost response or missing file does not prove the request failed before billing. Check existing outputs, attempt records and any available provider receipts. Preserve successes. Report uncertain outcomes and obtain explicit authorization before any new chargeable action.

Determine the original command, requested count and mode. Resolve the effective backend from that run's `--backend` or `backend.type`. For managed jobs and realtime use the server startup settings. If unknown, describe the alternatives without guessing. See [model selection](imgen-usage.md#determine-the-model).

Keep evidence local. Never paste raw config, logs, process output, prompts, credentials, connection details or provider responses. Share only the subsystem, stage, safe error code, timeout or HTTP status and request ID for diagnostics.

## Choose the invocation mode

- **Synchronous CLI**. Inspect the saved exit status and JSON or text output, including stdout on failure. There is no service job or SQLite attempt record. Check the generating process's `IMGEN_DELIVERY_DIR` override, then `backend.delivery_dir`. Apply the [result checks](imgen-usage.md#validate-results). Count verified files against the original request even when `ok` is true. For `partial_success`, preserve valid files and distinguish failed, cancelled and unknown indexes.
- **Managed service job**. Start with saved `status` or `get --json` output. For an authorized lookup against the known local service, use `./imgen get --json <job-id>` or `./imgen status <job-id>`. Use `./imgen list` only to locate a job when needed. A successful lookup can describe a failed job. Check requested and effective counts, per-image states and files. Inspect attempts, applicable phases and then existing service logs (`logs/out.log` for repository scripts). Never use `submit` for diagnosis.
- **Realtime WebSocket**. Inspect saved session and item events, requested counts, completed paths and any disconnect. No submit job or SQLite rows exist. Do not open another generation session to recover events.

## Managed job records only

Use the service process's working directory and home. Read `configs/config.yaml` as YAML. Use nonempty `storage.sqlite_path` directly. Otherwise use `imgen.db` under `storage.data_dir`, defaulting to `~/.local/share/codex-imgen`. Expand a leading `~/` and resolve relative paths against the service working directory. Do not assume a database under the checkout, create a missing file, migrate a schema or edit any row.

For a known job, this local example uses Python 3 with PyYAML and an existing config. Set `job_id` to the supplied identifier. If the config is unavailable, confirm the server's actual settings before using any default. Use an existing YAML reader if PyYAML is unavailable.

```bash
python3 - "$job_id" <<'PY'
import sqlite3, sys
from contextlib import closing
from pathlib import Path
import yaml

def local_path(value):
    return Path.home() / value[2:].lstrip("/") if value.startswith("~/") else Path(value)

try:
    config = yaml.safe_load(Path("configs/config.yaml").read_text()) or {}
    storage = config.get("storage") or {}
    db = storage.get("sqlite_path")
    data = storage.get("data_dir") or "~/.local/share/codex-imgen"
    path = (local_path(db) if db else local_path(data) / "imgen.db").resolve(strict=True)
    if not path.is_file() or not sys.argv[1]:
        raise SystemExit("Existing database and job ID required")
    queries = [
        "SELECT status,requested_count,effective_count,effective_concurrency FROM jobs WHERE job_id=?",
        "SELECT image_index,status FROM job_images WHERE job_id=? ORDER BY image_index",
        "SELECT image_index,attempt,status,duration_ms FROM job_image_attempts WHERE job_id=? ORDER BY image_index,attempt",
        "SELECT image_index,attempt,phase,elapsed_ms FROM job_image_attempt_phases WHERE job_id=? ORDER BY image_index,attempt,occurred_at_ms,id",
    ]
    with closing(sqlite3.connect(path.as_uri() + "?mode=ro", uri=True)) as connection:
        for query in queries:
            for row in connection.execute(query, (sys.argv[1],)):
                print(row)
except (OSError, ValueError, AttributeError, RuntimeError, sqlite3.Error, yaml.YAMLError):
    raise SystemExit("Read-only inspection failed. Verify service settings, file and schema locally.")
PY
```

Check per-job concurrency against `scheduler.default_job_concurrency`, `scheduler.max_job_concurrency` and the shared `scheduler.global_max_concurrency`. After a restart, maintenance can close abandoned work as failed while preserving completed images. Check `maintenance_interval` and `task_lease_timeout`. Do not assume an expired or queued item is safe to send again. Cancel only an active job at the user's request. Recovery verifies unique files, closes unfinished work and never sends another generation request. A final status write can be retried independently of generation.

Older services ignore the database lock. If startup refuses unfinished legacy jobs, do not bypass the check during diagnosis. Only after an authorized upgrade and confirmation that the old service has stopped may `serve --adopt-legacy-jobs` be used once with the same backend and configuration. Normal restarts need no adoption flag.

## Choose the backend

### Built-in Codex

- Check local executable help for `<backend.command> exec --json` support, login and permission evidence, tool availability, working directory and timeout. Do not invoke the image tool to test it. Only a confirmed failure to launch Codex permits another startup attempt, up to `scheduler.max_attempts` including the first. A started process can incur charges even if it exits with no output. Review existing attempts before considering further action.
- For managed jobs, compare phase timestamps within each attempt. Delays before `process.started` or `stdout.thread_started` concern startup. `stdout.turn_started` to `image.file_detected` covers generation and writing. Later `stdout.turn_completed`, `process.exited` and `parser.completed` help separate final response, shutdown and local discovery. Missing phases alone do not prove a cause.
- Use only the exact new thread from this invocation under `~/.codex/generated_images/<thread-id>/`. On normal exit the only file must be a valid, unchanged PNG, JPEG or static WebP. Early completion and timeout recovery require a single PNG from the new thread identified by `thread.started`. A three-second quiet period permits early completion, with a separate check once the process stops at timeout. A `Saved to` message alone, pre-existing directory, multiple files, symlink, empty or damaged file is insufficient. Do not scan other threads, choose the newest file or delete anything to force recovery.
- Verify the delivered copy before considering cleanup. With `cleanup_source_thread_dir`, only a verified unchanged source and empty directory can be removed after safe delivery. The Codex file limit protects active batches and can be exceeded until a later delivery. Preserve ambiguous originals.

### Images API

- **Relay**. Check presence of `IMGEN_RELAY_BASE_URL` and `IMGEN_RELAY_API_KEY` as a pair from the same source. If either process variable is set, both must come from the process. Never substitute official credentials. Confirm the selected `backend.relay` request options from local evidence.
- **Direct OpenAI**. Check presence of `IMGEN_OPENAI_API_KEY` and the selected `backend.openai` request options. Do not use relay settings or Codex login as a substitute.
- **Both**. Paid service clients and servers also need a matching independent `IMGEN_SERVICE_TOKEN` and loopback binding. Synchronous calls do not. Distinguish local validation, authentication, HTTP status, timeout, decoding and delivery errors. No Codex thread or CLI phase timings apply. Inspect the delivery directory or the data directory's `images/` folder. Check actual format and dimensions as described in [API usage](imgen-usage.md#optional-images-api).
- Each output has one API attempt. A missing local file can still correspond to a billed request. Check existing receipts by request ID when available. Never replay a batch or change providers to diagnose a missing result.

## Unexpected blur or changes after editing

Review the saved arguments and local inputs against the [editing workflow](imgen-usage.md#choose-the-edit). A separate `--mask` can protect a blurry center from restoration. Pasting it back can undo a successful enhancement. A transparent padded `--image` alone allows a single whole-image request to fill margins and restore detail. Already extended images need only restoration, and sharp frames at the target ratio can be resized locally. Never initiate another generation as a diagnostic.

Inspect faces, text and logos for unintended redraws. When exact protected pixels were requested, compare the placed source and seams after local compositing. Keep the original generation and distinguish a local delivery or compositing issue from an uncertain provider result.
