# Host Control

Host Control is a standalone Go web interface for monitoring journald logs, manually inspecting allowlisted memory ranges, and viewing a read-only register catalog. It is not a mission-process supervisor or a peripheral-control interface.

Authentication is intentionally out of scope. (We expect the service to be behind infrastructure that already authenticates and authorizes users.)

## Responsibility Boundary

Mission applications are managed exclusively by systemd. Host Control never starts, stops, restarts, signals, parents, or decides whether a mission application should be running. Restarting or stopping Host Control has no effect on mission applications.

The log architecture is:

```text
Mission application -> stdout/stderr -> systemd -> journald -> read-only JournalReader in host-control -> bounded log broker -> SSE -> browser
```

Host Control may restart its own failed `journalctl` follower after a bounded delay. That is an interface logging failure recovery path, not a mission-process restart.

Host power controls, when explicitly enabled, affect the entire operating system. They do not directly manage mission applications; those applications stop only because the OS is rebooting or powering off.

## Repository Structure

- `cmd/host-control`: entrypoint, flags, graceful shutdown, HTTP server timeouts, journal reader startup.
- `cmd/host-control-power`: minimal privileged Unix-socket helper for host reboot/poweroff.
- `internal/config`: JSON defaults, decoding, and validation.
- `internal/journal`: read-only `journalctl` reader, defensive journald JSON parsing, fake reader for development/tests.
- `internal/logstream`: bounded source-aware ring buffer and non-blocking SSE subscriber queues. Slow subscribers drop their oldest queued entries.
- `internal/memory`: allowlisted memory access, fake backend, Linux `/dev/mem` backend, parsing, validation, and hexdump formatting.
- `internal/power`: Unix-socket power client, helper protocol, and fixed systemctl executor.
- `internal/registers`: read-only register catalog resolver and value reader.
- `internal/web`: HTTP handlers and middleware.
- `web/templates`, `web/static`: embedded UI.

## Build And Run

```sh
make build
make test
go run ./cmd/host-control -config config/config.dev.json -journal-reader fake
```

Use `-journal-reader fake` for local development without systemd/journald. Production defaults to `journalctl`.

Example URLs:

- `http://127.0.0.1:8080/healthz`
- `http://127.0.0.1:8080/readyz`
- `http://127.0.0.1:8080/api/v1/log-sources`
- `http://127.0.0.1:8080/api/v1/logs/recent?source=mission`
- `http://127.0.0.1:8080/api/v1/memory?start=0x80000000&end=0x8000003f&width=32`
- `http://127.0.0.1:8080/api/v1/peripherals`
- `http://127.0.0.1:8080/api/v1/registers/receiver.control.status`
- `http://127.0.0.1:8080/api/v1/regions/receiver.control/registers`

The default listen address is `0.0.0.0:8080`. Override precedence is command-line flag, config file, then documented default:

```sh
host-control -config /etc/host-control/config.json -listen 0.0.0.0:9090 -memory-backend fake
```

## Host Power Controls

Power controls are disabled by default:

```json
{
  "system_power": {
    "enabled": false,
    "helper_socket": "/run/host-control/power.sock",
    "request_timeout": "3s"
  }
}
```

When enabled, the header shows compact `Reboot` and `Shut Down` buttons. Each opens a Bootstrap confirmation modal that states all applications on the host will stop and requires a second confirmation. The browser sends only:

```json
{"confirm": true}
```

The web service remains unprivileged and never runs `systemctl` itself. It sends a bounded JSON request over a restricted Unix socket to `host-control-power`.

```text
Browser
  |
  | HTTPS/HTTP POST
  v
host-control web service
unprivileged
  |
  | restricted Unix socket
  v
host-control-power helper
root, no network listener
  |
  | fixed systemctl command
  v
systemd reboot or poweroff
```

The helper accepts only protocol version `1` and actions `reboot` or `poweroff`. It never accepts executable names, arguments, systemd unit names, physical addresses, register operations, or shell commands. It invokes fixed command forms:

```text
/usr/bin/systemctl reboot
/usr/bin/systemctl poweroff
```

If your distribution places `systemctl` elsewhere, set the helper `-systemctl` flag in `systemd/host-control-power.service`. The path must be absolute.

Destructive HTTP requests are POST-only and protected by practical same-origin checks:

- `Content-Type: application/json` is required.
- `X-Host-Control-Request: power-action` is required.
- `Origin`, when present, must match the request host.
- No wildcard CORS headers are emitted.
- Form-encoded requests are not supported.

Upstream authentication and network controls remain responsible for deciding who can reach the interface.

## Configuration

Configuration is JSON decoded with unknown-field rejection. Addresses, sizes, offsets, and register values are strings such as `"0x80000000"` so 64-bit values are preserved.

Important fields:

- `http.listen_address`: bind address, default `0.0.0.0:8080`.
- `logging.recent_lines`: retained log history in Host Control.
- `logging.subscriber_buffer`: per-browser bounded queue size.
- `logging.max_entry_bytes`: maximum accepted journald JSON line size.
- `logging.allow_empty_sources`: explicitly documented empty-source mode for development.
- `logging.sources`: configured source IDs, names, systemd unit names, and enabled flags.
- `system_power.enabled`: shows power buttons and enables POST power endpoints when true.
- `system_power.helper_socket`: absolute Unix socket path for the helper.
- `system_power.request_timeout`: bounded helper request timeout.
- `memory.backend`: `fake` or `devmem`.
- `memory.devmem_path`: usually `/dev/mem`.
- `memory.max_dump_bytes`: maximum memory API allocation.
- `memory.allowed_regions`: ID, name, start, length, readable, writable.
- `register_catalog`: versioned read-only peripheral, region, and register catalog.

Browser requests may filter logs by configured source ID only. They cannot supply arbitrary systemd unit names.

## Register Catalog

The Registers tab is read-only. It is a register catalog, not a hardware-control interface. The application does not write registers, does not expose register write endpoints, and does not write current values back into the configuration file.

Peripheral hierarchy exists only for display organization. `sub_peripherals` does not imply address inheritance, base-address inheritance, offset accumulation, runtime ownership, control relationships, or dependency relationships. Every region has an independent base address and size. Every register address is calculated on the server as:

```text
physical_address = region.base_address + register.offset
```

The browser requests configured symbolic paths such as `receiver.control.status`; it cannot submit arbitrary register addresses. The manual memory-dump feature is separate from the register catalog and still accepts allowlisted address ranges.

The register catalog format is deterministic, simple to generate from an external conversion script, stable across releases, free of runtime values, free of UI state, and free of hardware-control semantics. Structural JSON Schema is available at `config/register-catalog.schema.json`; Go startup validation still performs semantic checks such as duplicate IDs, overflow, alignment, bounds, and canonical-path uniqueness.

Complete catalog example:

```json
{
  "schema_version": 1,
  "defaults": {
    "width_bits": 32,
    "display": "hex"
  },
  "peripherals": [
    {
      "id": "receiver",
      "name": "Receiver",
      "description": "Receiver processing subsystem",
      "regions": [
        {
          "id": "control",
          "name": "Control Registers",
          "base_address": "0x80000000",
          "size": "0x00001000",
          "registers": [
            {"name": "STATUS", "offset": "0x0000"},
            {"name": "CONTROL", "offset": "0x0004"},
            {"name": "SAMPLE_COUNT", "offset": "0x0008", "width_bits": 64, "description": "Total number of processed samples"}
          ]
        }
      ],
      "sub_peripherals": [
        {
          "id": "channel_0",
          "name": "Channel 0",
          "regions": [
            {
              "id": "channel_registers",
              "name": "Channel Registers",
              "base_address": "0x82000000",
              "size": "0x00001000",
              "registers": [
                {"name": "STATE", "offset": "0x0000"},
                {"name": "POWER_LEVEL", "offset": "0x0004"}
              ]
            }
          ]
        }
      ]
    }
  ]
}
```

## API Summary

Errors use:

```json
{"error":{"code":"invalid_address","message":"start address is not aligned to 32 bits"}}
```

Endpoints:

- `GET /healthz`
- `GET /readyz`
- `GET /api/v1/log-sources`
- `GET /api/v1/logs/recent`
- `GET /api/v1/logs/recent?source=mission`
- `GET /api/v1/logs/stream`
- `GET /api/v1/logs/stream?source=mission`
- `GET /api/v1/memory?start=0x80000000&end=0x800000ff&width=32`
- `GET /api/v1/peripherals`
- `GET /api/v1/registers`
- `GET /api/v1/registers/{canonical-path}`
- `GET /api/v1/regions/{canonical-region-path}/registers`
- `POST /api/v1/system/reboot`
- `POST /api/v1/system/poweroff`

There are no process lifecycle HTTP routes and no register write routes.

## Journald Behavior

Production log reading executes:

```text
journalctl --unit=<configured-unit> --lines=<configured-recent-line-count> --follow --output=json --no-pager
```

The command is constructed as an argument slice. Host Control does not invoke a shell, use `sudo`, modify the journal, call `systemctl`, or launch one `journalctl` process per browser. It starts one follower per enabled configured source and fans out through Server-Sent Events.

Mission applications must send newline-terminated and promptly flushed logs to stdout or stderr. systemd routes stdout and stderr into journald. Already-running services do not need to be launched by Host Control.

The UI is not persistent log storage. Journald retention is controlled by `systemd-journald` configuration.

## Mission systemd Unit

Place the mission unit at `/etc/systemd/system/mission-process.service`:

```ini
[Service]
ExecStart=/opt/mission/bin/mission-process --config /etc/mission/config.json
StandardOutput=journal
StandardError=journal
SyslogIdentifier=mission-process
```

Typical commands:

```sh
sudo systemctl daemon-reload
sudo systemctl enable --now mission-process.service
journalctl -u mission-process.service -f
```

## Host-Control systemd Unit And Permissions

Use `systemd/host-control.service` as a starting point. It runs independently as a dedicated `host-control` user and starts after journald and the network are available:

```ini
After=systemd-journald.service network.target
```

Do not add `Requires=mission-process.service`, `PartOf=mission-process.service`, or `BindsTo=mission-process.service`.

The `host-control` user needs permission to read the relevant journal entries. A common approach is:

```sh
sudo usermod -aG systemd-journal host-control
```

Group membership and exact journal permissions vary by distribution. Do not run Host Control as root solely to read journald.

Install the power helper only when host reboot/shutdown controls are required:

```sh
sudo groupadd --system host-control || true
sudo useradd --system --gid host-control --home-dir /var/lib/host-control --shell /usr/sbin/nologin host-control || true
sudo install -m 0755 bin/host-control /usr/local/bin/host-control
sudo install -m 0755 bin/host-control-power /usr/local/bin/host-control-power
sudo install -m 0644 systemd/host-control.service /etc/systemd/system/host-control.service
sudo install -m 0644 systemd/host-control-power.service /etc/systemd/system/host-control-power.service
sudo systemctl daemon-reload
sudo systemctl enable --now host-control-power.service
sudo systemctl enable --now host-control.service
```

`host-control-power.service` runs as root, opens no TCP or UDP ports, creates `/run/host-control/power.sock`, and restricts access with filesystem permissions. The socket should be accessible to `root:host-control` with mode `0660`; exact ownership may be controlled by local packaging or tmpfiles policy. The normal web service must run as the unprivileged `host-control` user and be in the `host-control` group.

Troubleshooting:

- `power_helper_unavailable`: check that `host-control-power.service` is running and `/run/host-control/power.sock` exists.
- Permission denied on the socket: verify the web service user is in the `host-control` group and the socket mode/group are correct.
- `systemctl` not found: update the helper unit `-systemctl` path.
- Power buttons missing: `system_power.enabled` is false or the page is using an older embedded binary.

The helper unit intentionally has no `Requires=`, `PartOf=`, or `BindsTo=` relationship with mission units. It requests host-level reboot or poweroff only.

## Bootstrap Assets

Templates reference local Bootstrap assets under `web/static/vendor/bootstrap/`. This repository includes `web/static/fallback.css` so the interface remains usable before Bootstrap is vendored. Run `make vendor` to download pinned Bootstrap 5.3.3 assets. The Go build and tests do not require network access.

## Memory Backends

`fake` is the default and needs no root access or hardware. It uses configured regions, supports reads and writes, and initializes deterministic sample bytes.

`devmem` is Linux-specific and maps `/dev/mem` directly using page-aligned `mmap`. It never executes an external utility. The service account must have operating-system permission to open the configured device path. Arbitrary physical-memory access can affect hardware, crash the host, or corrupt device state. Prefer UIO, VFIO, sysfs, or a purpose-built kernel driver for production hardware integrations when possible.

## Network Access

Bind to `0.0.0.0:8080` or another non-loopback address, then allow the port through the host firewall with your distribution firewall tooling. Expose the service only on trusted networks or behind an authenticated reverse proxy.

## Testing

```sh
gofmt -w .
go test ./...
go vet ./...
go build ./...
```

Tests use fake memory, fake journal readers, and `httptest`; they do not require root, `/dev/mem`, a real systemd journal, network access, `systemctl`, or a real mission process.

## Current Limitations And Extension Points

Current limitations: no authentication by design, no audit log, no UIO/device-driver backend, no WebSocket transport, and no persistent log store inside the UI.

Extension points are isolated: add UIO or a device driver by implementing `memory.Accessor`, add journald status reporting in `internal/journal`, add WebSockets beside SSE, and add audit logging in HTTP middleware or the register service.
