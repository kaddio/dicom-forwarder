# Details

Run it on a PC in the clinic network and point the modality's DICOM destination
at it. Received instances are written to a spool directory (fsync + rename)
before the modality gets its C-STORE success, then uploaded to
`<url>/imaging/upload` with `Authorization: Bearer <token>`. Files are deleted
only after a 2xx answer. Network errors, 5xx and 429 are retried with backoff,
and the queue survives restarts. HTTP 400/413 (Kaddio refuses the file) moves the
file to `rejected/`; 401/403 pauses uploading for a minute and keeps all files.

## Flags

| Flag | Env | Default |
|---|---|---|
| `--token` | `KADDIO_TOKEN` | required |
| `--url` | `KADDIO_URL` | `https://api.kaddio.com` |
| `--port` | `KADDIO_PORT` | `11112` |
| `--aet` | `KADDIO_AET` | `KADDIO` |
| `--spool` | `KADDIO_SPOOL` | `%ProgramData%\KaddioDicomForwarder` on Windows, user cache dir elsewhere |
| `--max-parallel` | `KADDIO_MAX_PARALLEL` | `2` |
| `--max-backoff` | `KADDIO_MAX_BACKOFF` | `300` (seconds) |
| `--allowed-ips` | `KADDIO_ALLOWED_IPS` | any address |
| `--ui-port` | `KADDIO_UI_PORT` | `8080`, `0` turns the page off |
| `--config` | | none |
| `--log-level` | `KADDIO_LOG_LEVEL` | `info` |
| `--check` | | verify token/URL, print machine settings, exit |
| `--version` | | print version |

## Build

    ./build.sh          # static binaries for 6 targets in dist/
    go test -race ./...

## Behaviour notes

- Any calling AE title and any called AE title is accepted.
- Accepts Verification, all standard Storage SOP classes (1.2.840.10008.5.1.4.1.1.*)
  and vendor private SOP classes. Query/Retrieve, worklist, MPPS, storage
  commitment and print contexts are refused per presentation context.
- Accepts every proposed transfer syntax and stores the data as received
  (explicit LE preferred, then implicit LE, else the first proposed). Nothing is
  decoded or re-encoded.
- No TLS on the DICOM side: keep the forwarder on the clinic LAN.

## Token

The token is the connection key created in Kaddio under Organization settings > Images.
It is a dedicated per-organisation upload token: only a hash is stored in Kaddio,
it is shown once, it can be revoked per device, and it can do nothing except add
files to that organisation's review queue. Use one token per forwarder so a
single device can be revoked without affecting the others. Do not reuse user API
tokens or scanner tokens for the forwarder.

## Server contract

The forwarder expects `POST <url>/imaging/upload` to accept a raw
`application/dicom` body with `Authorization: Bearer <token>` and answer:

| Status | Meaning |
|---|---|
| 200 / 202 | Stored (202: partly). The spool file is deleted. |
| 400 / 413 | Refused for good. The file is moved to `rejected/`. |
| 401 / 403 | Bad token. Uploads pause, files are kept. |
| 429 / 5xx / network error | Retried with backoff. |

`--check` sends an authorised empty body and expects 400 (token accepted) or 401
(token rejected).

## Disclaimer

This program only transports files and does not interpret, alter or display
the files it carries. It is provided as is, under the Apache License 2.0, without warranty, and
is not a medical device. Keep it on a trusted clinic network: the DICOM side has
no TLS or authentication.

## License

Apache License 2.0, see [LICENSE](LICENSE).

## Settings and precedence

Each setting can come from a flag, an environment variable or a config file
(`--config <file>`, one `KADDIO_*=value` per line, `#` comments). Precedence:
flag, then environment, then config file, then default.

| Flag | Env |
|---|---|
| `--token` | `KADDIO_TOKEN` |
| `--url` | `KADDIO_URL` |
| `--port` | `KADDIO_PORT` |
| `--aet` | `KADDIO_AET` |
| `--spool` | `KADDIO_SPOOL` |
| `--max-parallel` | `KADDIO_MAX_PARALLEL` |
| `--log-level` | `KADDIO_LOG_LEVEL` |

## Autostart details

`install-service` takes the same settings as a normal run.

| OS | Mechanism | Settings stored in | Logs |
|---|---|---|---|
| Linux | systemd unit `kaddio-dicom-forwarder` (`DynamicUser`, `Restart=always`) | `/etc/kaddio-dicom-forwarder.env` (0600) | `journalctl -u kaddio-dicom-forwarder` |
| macOS | launchd daemon `com.kaddio.dicom-forwarder` (`KeepAlive`) | the plist in `/Library/LaunchDaemons` (0600) | `/var/log/kaddio-dicom-forwarder.log` |
| Windows | scheduled task "Kaddio DICOM forwarder", at boot, as SYSTEM, restarts on failure | `%ProgramData%\KaddioDicomForwarder\config` (SYSTEM and Administrators only) | none by default |

The spool defaults to `/var/lib/kaddio-dicom-forwarder` (Linux),
`/Library/Application Support/KaddioDicomForwarder` (macOS) and
`%ProgramData%\KaddioDicomForwarder` (Windows). Re-running `install-service`
updates the settings and restarts the service. `uninstall-service` keeps the spool.
On Windows an inbound firewall rule for the port is added on a best-effort basis.

## Web interface details

- Listens on `127.0.0.1` only (`--ui-port`, default 8080) and refuses requests whose
  `Host` header is not `127.0.0.1`, `localhost` or `[::1]` on that port.
- Status never shows the full token. Every change (save settings, test connection,
  retry rejected, remove saved settings, update, read the log) is a POST that needs
  the header `X-Kaddio-Request: 1` and, when the browser sends an `Origin`, one that
  matches the page. A web page on another site cannot set that header without a
  CORS preflight, which is not answered, so it cannot change anything. There is no
  password: any program running as a user on the computer can use the page.
- Settings saved from the page are written to `settings.conf` in the spool folder
  (mode 0600) and win over environment variables and the config file, but not
  over flags given on the command line (those fields are disabled in the page).
  "Remove saved settings" deletes the file. Saving restarts the receiver inside
  the process, so the service manager is not involved.
- Every setting can be edited on the page, including the spool folder and the page's own port. Without a token the receiver does not start and the page shows a setup banner; saving a token starts it.
- `--allowed-ips` (addresses or CIDR networks) limits who may send: other addresses are disconnected. AE titles are not checked, as the sender can claim any.
- `--max-backoff` is the longest delay in seconds between upload retries.
- The Kaddio address must use `https://` (plain `http://` is only accepted for `localhost`). The token is sent to that address, so the page marks any host outside `kaddio.com` in red.
- The page opens in the browser at every start, and its link is printed.
- "Update and restart" downloads the latest release, verifies its checksum, replaces the program file and starts the new version in place. It needs write access to the program's folder.
- The log box shows the last 500 lines in memory; it is cleared when the program restarts.
- The page is in English and Swedish, picked from the browser language.
