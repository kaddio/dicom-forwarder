# Kaddio DICOM forwarder

Receives DICOM images from ultrasound machines (C-STORE, C-ECHO) on the clinic
network and forwards them to Kaddio over HTTPS. One static binary for Windows,
macOS and Linux. Images are spooled to disk first, so nothing is lost if the
internet is down.

## Install

Linux and macOS:

    curl -fsSL https://raw.githubusercontent.com/kaddio/dicom-forwarder/main/install.sh | sh

Windows (PowerShell):

    irm https://raw.githubusercontent.com/kaddio/dicom-forwarder/main/install.ps1 | iex

Or download a binary and `SHA256SUMS` from the
[releases page](https://github.com/kaddio/dicom-forwarder/releases). The binaries
are not code-signed.

## Use

1. In Kaddio, create a connection token under Settings > Journal > Images.
2. Check it, and see which address, port and AE title to enter on the machine:

       kaddio-dicom-forwarder --token <token> --check

3. Run it:

       kaddio-dicom-forwarder --token <token>

4. On the ultrasound machine, set the DICOM destination to this computer
   (default port `11112`, AE title `KADDIO`). Allow inbound TCP on that port.

5. Start it automatically at boot and restart it if it stops (run with `sudo`, or
   from an Administrator PowerShell):

       kaddio-dicom-forwarder install-service --token <token>

   This copies the program to a system folder and registers it as a systemd
   service (Linux), a launchd daemon (macOS) or a startup task running as SYSTEM
   (Windows). The token is stored in a file only root/Administrators can read.
   Add `--dry-run` to see what would be done. Remove with
   `kaddio-dicom-forwarder uninstall-service`.

## Web interface

While running, the program serves a status and settings page on this computer
only: <http://127.0.0.1:8080>. It shows the queue, uploads and errors, the
address/port/AE title to enter in the machine, and lets you change the Kaddio
address, token, port, AE title and more, test the connection, and retry rejected
files. Changing settings needs an access code: set `--ui-code` (or `KADDIO_UI_CODE`),
otherwise a random code is printed in the console at start. `install-service`
generates one and prints it. Use `--ui-port 0` to turn the page off.

Run `kaddio-dicom-forwarder --help` for all options (`--url`, `--port`, `--aet`,
`--spool`, ...). More in [docs/details.md](docs/details.md).

## Notes

No TLS or authentication on the DICOM side: keep it on a trusted network. It only
transports files and is not a medical device. Provided as is, under the
[Apache License 2.0](LICENSE).
