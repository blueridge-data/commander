# AGENTS.md

This file is operational context for future AI agents working in this repository.

## Project Summary

`host-control` is a Go 1.22+ Linux host monitoring and hardware-inspection web application. It is intentionally small and standard-library oriented:

- Go standard library `net/http`
- Standard `http.ServeMux`
- `html/template`
- `go:embed` for templates and static assets
- Server-Sent Events for log streaming
- JSON configuration via `encoding/json`
- Bootstrap 5 vendored under `web/static/vendor/bootstrap/`
- No web framework
- No SPA framework
- No database
- No authentication code

Authentication and authorization are handled by infrastructure outside this application.

## Critical Responsibility Boundaries

### Mission Applications

Host Control must never supervise or directly control mission applications.

It must not:

- Start, stop, restart, signal, or parent mission applications
- Launch mission application executables
- Capture mission stdout/stderr using `StdoutPipe` or `StderrPipe`
- Decide whether a mission application should be running
- Couple its lifecycle to mission services
- Expose mission-process lifecycle HTTP routes

Mission applications are managed only by systemd. Host Control reads their logs from journald:

```text
Mission app -> stdout/stderr -> systemd -> journald -> host-control journal reader -> log broker -> SSE -> browser
```

### Registers

The Registers tab is a read-only register catalog, not a hardware-control interface.

It must not:

- Write registers
- Expose register `PUT`, `POST`, `PATCH`, or `DELETE`
- Implement writable masks, read-modify-write, access modes, bit editing, enum write controls, confirmation dialogs, pulses, W1C, or Z1C behavior
- Accept arbitrary physical addresses from the browser

Register addresses are resolved once at startup:

```text
physical_address = region.base_address + register.offset
```

`sub_peripherals` is display hierarchy only. It does not imply address inheritance, runtime ownership, or control relationships.

### Host Power Controls

Host reboot and shutdown are OS-level actions and affect the entire host. They do not separately manage mission applications.

The web service must remain unprivileged. Power actions are implemented through a separate root-only helper:

```text
Browser
  |
  | POST /api/v1/system/reboot or /api/v1/system/poweroff
  v
host-control web service, unprivileged
  |
  | restricted Unix socket
  v
host-control-power helper, root, no network listener
  |
  | fixed systemctl command
  v
systemd reboot or poweroff
```

The helper accepts only fixed actions:

- `reboot`
- `poweroff`

It must never accept arbitrary executable names, args, unit names, shell commands, memory/register operations, or browser-controlled delays.

## Repository Layout

```text
cmd/host-control/              Web application entrypoint
cmd/host-control-power/        Privileged Unix-socket power helper
internal/config/               JSON config loading and validation
internal/journal/              Read-only journalctl reader and supervisor
internal/logstream/            Bounded source-aware log broker and SSE subscriptions
internal/memory/               Fake and /dev/mem memory access backends
internal/power/                Power helper protocol, Unix client, fixed executor
internal/registers/            Read-only register catalog resolver and reader
internal/web/                  HTTP handlers and middleware
web/templates/                 Embedded HTML templates
web/static/                    Embedded CSS/JS/static assets
config/                        Example configs and register catalog schema
systemd/                       Deployment unit examples
scripts/                       Bootstrap vendor script
```

## Main Binaries

### `host-control`

Built from `cmd/host-control`.

Responsibilities:

- Load and validate configuration
- Build memory backend
- Resolve register catalog
- Start journald reader supervisor
- Start HTTP server
- Gracefully shut down on SIGINT/SIGTERM
- Talk to `host-control-power` over a Unix socket when power controls are enabled

It must run as an unprivileged dedicated user.

### `host-control-power`

Built from `cmd/host-control-power`.

Responsibilities:

- Run as root under systemd
- Listen only on `/run/host-control/power.sock`
- Accept bounded JSON protocol version `1`
- Accept only `reboot` and `poweroff`
- Execute only fixed absolute `systemctl` commands
- Permit only one pending power action
- Open no TCP/UDP ports

## Core Packages

### `internal/config`

Loads config with unknown-field rejection and validates:

- HTTP listen address
- journald log sources
- memory backend and allowlists
- read-only register catalog
- system power settings

Power controls are disabled by default:

```json
"system_power": {
  "enabled": false,
  "helper_socket": "/run/host-control/power.sock",
  "request_timeout": "3s"
}
```

### `internal/journal`

Production reader runs:

```text
journalctl --unit=<configured-unit> --lines=<n> --follow --output=json --no-pager
```

Rules:

- Use `exec.CommandContext`
- Argument slice only
- No shell
- No `sudo`
- No `systemctl`
- One reader per enabled configured source
- Restart only failed `journalctl` followers after bounded delay
- Stop retry loop on context cancellation
- Distinguish expected cancellation from real reader failure

### `internal/logstream`

Bounded in-memory broker for normalized log entries.

Important behavior:

- Maintains bounded recent history
- Assigns monotonic event IDs
- Supports source filters
- Per-subscriber bounded queues
- Slow subscribers drop oldest queued entries
- `Close()` is idempotent and wakes subscribers
- Avoid send-on-closed-channel races by using a broker `Done` signal rather than closing subscriber channels during publish fanout

### `internal/memory`

Memory abstraction for:

- Manual memory dump API
- Register catalog reads

Includes:

- `FakeAccessor` for tests/dev
- Linux `/dev/mem` accessor using build tags

The general memory accessor still supports writes because manual/hardware backend code historically has it, but the register catalog depends only on a narrow read-only interface:

```go
type Reader interface {
    ReadValue(ctx context.Context, address uint64, widthBits int) (uint64, error)
}
```

Do not add register writes back through this package.

### `internal/registers`

Read-only register catalog package.

Config shape:

```json
{
  "schema_version": 1,
  "defaults": {
    "width_bits": 32,
    "display": "hex"
  },
  "peripherals": []
}
```

Validates:

- schema version
- default width/display
- sibling peripheral ID uniqueness
- region ID uniqueness within peripheral
- register name/ID uniqueness within region
- address, size, offset parsing
- overflow
- alignment
- register fits in region
- canonical path uniqueness
- bounded nesting depth

Canonical path examples:

- `receiver.control.status`
- `receiver.channel_0.channel_registers.power_level`

API values are returned as fixed-width hexadecimal strings:

- 8-bit: `0x00`
- 16-bit: `0x0000`
- 32-bit: `0x00000000`
- 64-bit: `0x0000000000000000`

### `internal/power`

Defines:

```go
type Controller interface {
    Reboot(ctx context.Context) error
    PowerOff(ctx context.Context) error
}
```

Production web client:

- `UnixController`
- one request per Unix connection
- bounded JSON
- request context cancellation
- short timeout
- no automatic retry

Helper protocol:

```json
{"version":1,"action":"reboot"}
{"version":1,"accepted":true}
```

Helper executor:

- `SystemctlExecutor`
- only fixed command forms
- no shell

### `internal/web`

HTTP layer using standard `http.ServeMux`.

Responsibilities:

- template rendering
- JSON APIs
- SSE endpoint
- request IDs
- request logging with `log/slog`
- panic recovery
- method validation
- JSON error shape

Consistent JSON error shape:

```json
{
  "error": {
    "code": "invalid_address",
    "message": "start address is not aligned to 32 bits"
  }
}
```

## HTTP API

### Health

- `GET /healthz`
- `GET /readyz`

### Logs

- `GET /api/v1/log-sources`
- `GET /api/v1/logs/recent`
- `GET /api/v1/logs/recent?source=<configured-source-id>`
- `GET /api/v1/logs/stream`
- `GET /api/v1/logs/stream?source=<configured-source-id>`

Never launch one `journalctl` process per browser.

### Memory

- `GET /api/v1/memory?start=0x80000000&end=0x800000ff&width=32`

Manual memory dump remains separate from the register catalog.

### Register Catalog

Read-only:

- `GET /api/v1/peripherals`
- `GET /api/v1/registers`
- `GET /api/v1/registers/{canonical-path}`
- `GET /api/v1/regions/{canonical-region-path}/registers`

Register mutation methods must return `405` or not exist:

- no `PUT`
- no `POST`
- no `PATCH`
- no `DELETE`

### Host Power

Disabled by default. When enabled:

- `POST /api/v1/system/reboot`
- `POST /api/v1/system/poweroff`

Required request:

```json
{"confirm": true}
```

Required headers:

```text
Content-Type: application/json
X-Host-Control-Request: power-action
```

Same-origin protections:

- validate `Origin` when present
- no permissive CORS
- no form requests
- reject unknown JSON fields
- reject oversized bodies

## UI Conventions

The UI is one responsive page with tabs:

- Logs
- Memory
- Registers

Header:

- app name
- journal state
- memory backend
- log connection state
- optional upper-right power controls when enabled

Power buttons:

- `Reboot`: Bootstrap outline-warning
- `Shut Down`: Bootstrap danger
- must open Bootstrap confirmation modal
- must require explicit second confirmation
- must disable while submitting
- must show full-page final state on success

Do not use JavaScript `confirm()` for power actions.

Register UI:

- left peripheral tree
- right selected peripheral regions
- read-only register tables
- refresh selected/region/register
- no editable inputs
- no apply/save/write buttons
- no toggles or enum selectors for hardware mutation

DOM safety:

- Put external/process/journal/register text into the DOM with `textContent`
- Avoid `innerHTML` except for static, non-user-controlled markup; current code builds dynamic tables with DOM APIs

## Graceful Shutdown

Shutdown was fixed after a bug where Ctrl-C caused:

```text
http shutdown: context deadline exceeded
```

Root cause:

- active SSE handlers were not tied to app root cancellation
- broker had no explicit close/wakeup
- `http.Server.Shutdown` waited for long-lived SSE streams

Current shutdown sequence:

1. Receive SIGINT/SIGTERM
2. Cancel app root context
3. Close log broker
4. SSE handlers exit via app context or broker done signal
5. journal supervisor exits and does not restart readers
6. `http.Server.Shutdown` runs with a fresh timeout context
7. fallback `server.Close()` if graceful shutdown times out
8. wait for background goroutines
9. exit status 0 for normal signal shutdown

`http.Server.BaseContext` derives request contexts from the app context.

## Systemd

### Web Service

`systemd/host-control.service`

- Runs as `host-control`
- Unprivileged
- No unrestricted sudo
- No root for power operations
- Independent of mission services
- May `Wants=host-control-power.service` but must not require mission units

Do not add:

- `Requires=mission-process.service`
- `PartOf=mission-process.service`
- `BindsTo=mission-process.service`

### Power Helper

`systemd/host-control-power.service`

- Runs as root
- No network listener
- Restricts address family to Unix sockets
- Creates/uses `/run/host-control`
- Socket intended as `root:host-control` with mode `0660`
- Executes fixed `systemctl` operations

Some hardening options that block systemd communication are intentionally omitted.

## Build And Test

Use:

```sh
gofmt -w .
go test ./...
go test -race ./...
go vet ./...
go build ./...
make build
```

`make build` builds:

- `bin/host-control`
- `bin/host-control-power`

Tests must not:

- require root
- require `/dev/mem`
- require real journald
- invoke real reboot or shutdown
- invoke real mission applications
- call real `systemctl reboot` or `systemctl poweroff`

Power tests use fake executors/controllers and validate fixed command construction.

## Common Local Run Commands

Run web app in fake journal mode:

```sh
./bin/host-control -config config/config.dev.json -journal-reader fake -listen 127.0.0.1:18080
```

Power controls are disabled in example configs, so the helper is not required.

Vendor Bootstrap:

```sh
make vendor
```

## Coding Conventions

- Prefer standard library.
- Keep external Go dependencies at zero unless clearly justified.
- Use explicit interfaces at package boundaries.
- Keep handlers thin; put domain rules in focused packages.
- Use context-aware operations.
- Use `log/slog`.
- Use bounded buffers and bounded request bodies.
- Reject unknown JSON fields for config and destructive APIs.
- Use structured JSON error responses.
- Avoid global mutable state without synchronization.
- Never use shell command construction.
- Never use `sh -c`.
- Never add mission-process lifecycle control.
- Never add register writes.
- Never run the web app as root to gain privileges.

## Recent Architectural Changes

Recent major changes made in this thread:

1. Removed process-management ownership from the web app.
2. Replaced process stdout/stderr capture with read-only journald ingestion.
3. Added source-aware log broker and SSE filtering.
4. Fixed graceful shutdown for active SSE clients and journal readers.
5. Replaced register control with read-only register catalog.
6. Added versioned `register_catalog` JSON and schema.
7. Added disabled-by-default host reboot/shutdown controls.
8. Added separate root-only `host-control-power` helper over Unix socket.
9. Added same-origin protections for destructive power POSTs.
10. Updated systemd deployment to preserve mission-service independence.

## Important Gotchas

- `go test` may need access to the Go build cache outside the workspace in some sandboxes.
- Unix socket paths on macOS tests must be short; tests use `/tmp` to avoid path length issues.
- Bootstrap JS is needed for modals and is referenced locally from `web/static/vendor/bootstrap/js/bootstrap.bundle.min.js`.
- If Bootstrap is not vendored, the fallback CSS keeps the page usable, but modals need the Bootstrap JS bundle for full behavior.
- The power helper socket directory must be traversable by the `host-control` group.
- `system_power.enabled=false` must hide UI buttons and not require the helper.

