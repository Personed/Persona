# Execution Evidence Engine — Rust + Go + Kiri

## PRD

Persona must prove what happened during a Bot execution without trusting the model's own report. Evidence is produced by the runtime, linked to the real Bot, task, execution and work computer, and remains available after a Kiri container stops or is rebuilt.

The first production slice records:

- one execution manifest per Bot task attempt;
- ordered engine events with monotonic sequence numbers and timestamps;
- process diagnostics on stderr;
- independently captured adaptive browser/desktop frames and screenshots returned by browser/desktop tools as binary artifacts;
- a thumbnail, visual-change measurement and keyframe comparison for each decoded screenshot;
- an animated PNG session recording assembled from changed visual keyframes, with unchanged periods compressed into frame delays;
- a trace artifact for each product/computer tool result, shell command lifecycle events, separated command output when Pi exposes it, and common test reports discovered inside the actual work computer;
- content hashes, sizes, artifact references, runtime metadata and explicit verification limitations.

Remaining target slices add workspace state snapshots, hardware-encoded video, stronger command/stream attribution where the engine does not expose separated streams, measured performance gates and broader Kiri capability probes. A missing capability must be written to the manifest or ordered events as a limitation, never silently treated as verified.

## SDD

### Ownership

- `crates/persona-evidence` (Rust): evidence recorder process, binary framing protocol, stream and artifact writes, content addressing, deduplication, visual comparison, thumbnail generation, inactivity-compressed animated session rendering, atomic manifest creation, interrupted-recovery and retention garbage collection.
- `internal/evidence` (Go): recorder discovery and lifecycle, versioned IPC client, per-task active registry, product/native tool result capture, and the handoff from engine diagnostics into the recorder.
- `internal/agent` (Go): execution identity, task lifecycle, engine events, cancellation status and final validation status.
- `internal/computers` / `internal/controller` (Go): work-computer identity, runtime capabilities and Kiri/Docker-compatible container metadata.
- Cua and agent-browser remain the screen and browser capture boundaries. The evidence engine stores their image outputs; it does not add a second desktop-control path.

### Execution lifecycle

1. `Runtime.executeEngine` resolves the workspace and work-computer metadata.
2. Go starts `persona-evidence record --dir <execution-dir>` for that task only. No capture process exists while the Bot is idle.
3. Go sends a versioned `start` frame containing Bot ID, task ID, execution ID and limitations. `runtime` describes the process running Pi; `runtime.workComputer` separately describes the Bot's bound Kiri/Docker-compatible work computer, so a tool container is never represented as the engine process environment.
4. Engine events and tool calls stream to the recorder. An adaptive capture loop independently observes the desktop (falling back to browser observation) while the task runs: visual changes restore roughly one frame per second, unchanged screens back off to five seconds, exact duplicate bytes are not rewritten, and capture stops at the task end or a 600-frame execution bound. Image content is written as binary artifact payloads, not base64 video transport.
5. On success, failure or cancellation Go sends `finish`; Rust writes the final manifest and exits. If the process dies first, `recover` marks the execution interrupted from the files already durably written.

Evidence lives outside the Kiri container in `<data>/evidence/bots/<bot>/tasks/<task>/<execution>/`, so deleting a container does not delete published evidence.

## IPC contract `persona-evidence-ipc/v1`

Each control frame is one JSON object followed by exactly `bytes` binary payload bytes. Frames use `v: 1`.

- `start`: execution metadata; must be first.
- `event`: JSON evidence event, no binary payload. Events too large for the control-frame bound are first stored as trace artifacts; the ordered event then carries the artifact hash and byte count.
- `stream`: `stdout` or `stderr` bytes.
- `artifact`: binary screenshot/video/trace/test-report/file payload with kind, display name, MIME type, call ID and source metadata.
- `finish`: final status (`complete`, `failed`, `cancelled`, `interrupted`) plus optional exit code/error.

The pipe is the bounded queue: writers block when the recorder is busy, providing backpressure without another service or database. Large binary data is streamed in 64 KiB chunks. Payloads above 256 MiB and control frames above 1 MiB are rejected.

## Evidence storage

One execution directory contains:

- `manifest.running.json` while recording;
- `manifest.json` once finalized;
- `events.jsonl` ordered by monotonically increasing `seq` and elapsed `monoNs`;
- `streams/stdout.log` and `streams/stderr.log`;
- `blobs/<sha256-prefix>/<sha256>` content-addressed artifact bytes;
- `artifacts/<sha256>.json` metadata for each unique artifact.

Manifest files are written complete under a temporary name and then renamed into a name that does not already exist. A crash leaves `manifest.running.json`; `persona-evidence recover --root` recursively creates an interrupted final manifest without altering the original bytes. `persona-evidence gc --root --max-bytes --max-age-secs` removes oldest completed executions first, never deletes an unfinished recording, and reports freed bytes.

## ADR: Rust recorder beside the Go runtime

Decision: use a short-lived Rust binary with a small binary IPC contract instead of embedding capture in Go or adding a permanent service.

Reasons:

- Rust owns multimedia processing, hashing, deduplication, filesystem integrity and future frame/video pipelines without CGO.
- Go keeps orchestration, Bot/task lifecycle, APIs, authorization and Kiri coordination.
- A child process per execution satisfies the zero-idle-capture requirement and isolates multimedia failures from the service.
- Binary framed IPC avoids continuous base64 video transport and avoids copying frames through JSON.
- The existing store keeps metadata references; no additional database or microservice is introduced.

Alternatives rejected: CGO (complicates static and cross-platform builds), permanent recorder daemon (violates idle-resource goal), Docker-only APIs (Kiri is intentionally Docker-compatible but not a complete Docker clone), and model-written proof (the model must not unilaterally alter validation status).

## Security model

- Evidence is runtime-written. Model tools receive no evidence mutation API.
- Artifact names are display labels, never filesystem paths; path traversal and control characters are rejected.
- Evidence roots are created with user-private permissions. Per-Bot directories prevent accidental cross-Bot access.
- Screenshots and traces may contain secrets visible to the authorized task. They are evidence, not model context, and must be served only through the existing authenticated Bot/file boundaries.
- Kiri is an isolation runtime, not proof that arbitrary code is safe. Container restrictions remain fail-closed; evidence records the runtime actually used and any missing identity/digest capability as a limitation.
- Content hashes prove artifact integrity, not functional success. Command exit codes, test results and requirement verification remain separate fields/events.

## Performance budget

Targets for the first slice:

- no recorder process when idle;
- at most one recorder per active task;
- 64 KiB streaming copies and bounded pipe backpressure;
- no continuous frame transmission to the LLM;
- artifact deduplication by SHA-256;
- evidence write overhead under 5% CPU for text/event-only tasks and under 10% for screenshot-heavy browser tasks on the reference CI machine;
- storage growth measured per execution; retention configured before enabling continuous video by default.

`BenchmarkRecordingArtifacts` measures the Rust multimedia path end-to-end through the production IPC. On this Windows development VM it processed 20 valid 320x180 PNG frames per execution in about 1.34 s (about 67 ms/frame), below the one-frame-per-second active capture interval on one core. CI must repeat this benchmark on Linux and measure whole-task CPU/RAM/I/O/storage with evidence on and off as hardware video or larger canvases are added.

## Implementation plan

1. Land the Rust recorder, content-addressed storage, recovery, retention, Go orchestration, engine diagnostics, tool screenshots and trace artifacts.
2. Expose exact Kiri container ID and image digest through the controller capability layer; when image inspection is unsupported, keep the container ID and record an explicit digest limitation.
3. Copy the finalized manifest, compact session animation, bounded screenshots and test reports into durable chat files and deliver one task evidence message. The implementation now uses this path; validate it end-to-end in Kiri.
4. Continuous adaptive capture now reuses the work computer's Cua/browser observation path. Add hardware video encoding with software fallback and richer visual timelines.
5. Shell command starts/ends are recorded, with separated stdout/stderr artifacts when Pi exposes them and explicit `outputSeparation` metadata. Common small test reports are scanned inside local or remote workspaces after the task. Add performance benchmarks and complete workspace-state snapshots.

## Test plan

- Rust unit tests: stream/artifact/event persistence, deduplication, manifest schema, thumbnail/visual-change/APNG rendering, path traversal rejection, interruption recovery and GC.
- Go integration tests: launch the real Rust binary, write stream/event/artifact frames, finalize and validate manifest hashes and active-recorder cleanup.
- Existing Go tests for agent, Pi engine and service composition must remain green.
- Container image tests inspect that `persona` and `persona-evidence` are present in the Kiri work image and service image.
- Kiri acceptance on a Linux-capable machine: execute a real browser task, verify screenshot artifacts, raw events, manifest hashes and evidence survival after container rebuild.
- Performance acceptance: compare baseline and evidence-enabled executions and record CPU/RAM/I/O/storage overhead.

Current slice limitation: hardware-encoded video and complete workspace-state snapshots are not implemented. Command output separation depends on Pi's result schema; when only combined text exists it is stored as a trace artifact and `outputSeparation` is false. Animated session evidence is downscaled to a bounded canvas for chat delivery. Kiri digest support is probed explicitly and missing support is a manifest limitation.
