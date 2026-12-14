# Kaddio DICOM forwarder

Small command line program that receives DICOM images from ultrasound machines
(Storage SCP, C-STORE and C-ECHO) and forwards them to Kaddio over HTTPS.
Static binary, no dependencies, Windows / macOS / Linux.

## Install / Installera

Linux and macOS:

    curl -fsSL https://raw.githubusercontent.com/kaddio/dicom-forwarder/main/install.sh | sh

Windows (PowerShell):

    irm https://raw.githubusercontent.com/kaddio/dicom-forwarder/main/install.ps1 | iex

The scripts download the latest release for your platform, verify its SHA-256
checksum and install it (`~/.local/bin`, or `/usr/local/bin` as root, on Linux and
macOS; `%LOCALAPPDATA%\KaddioDicomForwarder` on Windows, added to your user PATH).
Set `KADDIO_INSTALL_DIR` to choose another folder. The binaries are not code-signed,
so Windows SmartScreen or macOS Gatekeeper may warn if you download them in a
browser instead. You can also download a binary and `SHA256SUMS` manually from the
[releases page](https://github.com/kaddio/dicom-forwarder/releases).

Piping a script into a shell runs whatever it contains: read
[install.sh](install.sh) or [install.ps1](install.ps1) first if you prefer.

## Svenska

Programmet körs på en dator i klinikens nätverk. Ultraljudsmaskinen (till
exempel GE Voluson) ställs in att skicka DICOM till den datorn. Bilderna sparas
först på datorn och skickas sedan vidare till Kaddio, så maskinen blockeras
aldrig om internet ligger nere. Bilder som inte hunnit skickas ligger kvar i
mappen och skickas när anslutningen är tillbaka, även efter omstart.

1. I Kaddio: Inställningar > Journal > Bilder > Anslutningar > Skapa anslutning.
   Kopiera nyckeln (den visas bara en gång).
2. Kontrollera anslutningen:

       kaddio-dicom-forwarder --token <nyckel> --check

   Det skrivs ut vilken IP-adress, port och AE-titel som ska fyllas i på maskinen.
3. Starta programmet:

       kaddio-dicom-forwarder --token <nyckel>

   Nyckeln kan också anges med miljövariabeln `KADDIO_TOKEN`.
4. Ställ in maskinens DICOM-destination: IP-adress, port (standard 11112) och
   AE-titel (standard KADDIO). Maskinens egen AE-titel spelar ingen roll.
5. Bilderna dyker upp i Kaddio under Inställningar > Journal > Bilder där de
   kopplas till rätt klient.

Brandvägg: tillåt inkommande TCP på porten (11112) från maskinen och utgående
HTTPS (443) till Kaddio.

## English

Run it on a PC in the clinic network and point the modality's DICOM destination
at it. Received instances are written to a spool directory (fsync + rename)
before the modality gets its C-STORE success, then uploaded to
`<url>/imaging/upload` with `Authorization: Bearer <token>`. Files are deleted
only after a 2xx answer. Network errors, 5xx and 429 are retried with backoff,
and the queue survives restarts. HTTP 400/413 (Kaddio refuses the file) moves the
file to `rejected/`; 401/403 pauses uploading for a minute and keeps all files.

### Flags

| Flag | Env | Default |
|---|---|---|
| `--token` | `KADDIO_TOKEN` | required |
| `--url` | `KADDIO_URL` | `https://app.kaddio.com` |
| `--port` | | `11112` |
| `--aet` | `KADDIO_AET` | `KADDIO` |
| `--spool` | `KADDIO_SPOOL` | `%ProgramData%\KaddioDicomForwarder` on Windows, user cache dir elsewhere |
| `--max-parallel` | | `2` |
| `--log-level` | `KADDIO_LOG_LEVEL` | `info` |
| `--check` | | verify token/URL, print machine settings, exit |
| `--version` | | print version |

### Build

    ./build.sh          # static binaries for 6 targets in dist/
    go test -race ./...

### Behaviour notes

- Any calling AE title and any called AE title is accepted.
- Accepts Verification, all standard Storage SOP classes (1.2.840.10008.5.1.4.1.1.*)
  and vendor private SOP classes. Query/Retrieve, worklist, MPPS, storage
  commitment and print contexts are refused per presentation context.
- Accepts every proposed transfer syntax and stores the data as received
  (explicit LE preferred, then implicit LE, else the first proposed). Nothing is
  decoded or re-encoded.
- No TLS on the DICOM side: keep the forwarder on the clinic LAN.

## Token

The token is created in Kaddio under Settings > Journal > Images > Connections.
It is a dedicated per-organisation upload token: only a hash is stored in Kaddio,
it is shown once, it can be revoked per device, and it can do nothing except add
images to that organisation's review queue. Use one token per forwarder so a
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
images. It is provided as is, under the Apache License 2.0, without warranty, and
is not a medical device. Keep it on a trusted clinic network: the DICOM side has
no TLS or authentication.

## License

Apache License 2.0, see [LICENSE](LICENSE).
