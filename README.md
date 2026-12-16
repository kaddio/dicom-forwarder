# Kaddio DICOM forwarder

Receives DICOM data from imaging and other DICOM devices (C-STORE, C-ECHO) on the clinic
network and forwards them to Kaddio over HTTPS. One static binary for Windows,
macOS and Linux. Received files are spooled to disk first, so nothing is lost if the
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

1. In Kaddio, create a connection under Organization settings > Images and copy its
   connection key. The forwarder calls this key the token.
2. The install command above also starts the program in the background and sets it
   to start when you log in (set `KADDIO_NO_START=1` to only install). To start it
   by hand, run it with no options:

       kaddio-dicom-forwarder

   It prints a web address and opens it in the browser. Paste the key and save,
   and the page shows the address, port and AE title to enter on the machine. Use "Test connection" to check the key.

3. Keep it running (see step 5 to run it as a service).

4. On the sending device, set the DICOM destination to this computer
   (default port `11112`, AE title `KADDIO`). Allow inbound TCP on that port.

5. Start it automatically at boot and restart it if it stops (run with `sudo`, or
   from an Administrator PowerShell):

       kaddio-dicom-forwarder install-service

   Then open the web page and save the connection key. This copies the program to a system folder and registers it as a systemd
   service (Linux), a launchd daemon (macOS) or a startup task running as SYSTEM
   (Windows). The service keeps its own settings, in a folder only the service and
   administrators can read.
   Add `--dry-run` to see what would be done. Remove with
   `kaddio-dicom-forwarder uninstall-service`.

## Web interface

While running, the program serves a status and settings page on this computer
only: <http://127.0.0.1:8080>. The address is printed when the program starts
and when `install-service` finishes (which also offers to open it). The program opens the page in your browser each
time it starts, also at login. Update with `kaddio-dicom-forwarder update` (versions before v0.3.5 do not have it:
run the install command again). It checks the latest release, verifies the
checksum, replaces the program and restarts it. `update --check` only reports.
The page can do the same: "Check for update" and "Update and restart" (v0.3.6 and later).
Remove everything again with `kaddio-dicom-forwarder uninstall`: it turns off the
start at login, stops the program, removes the saved settings and token (it asks
first, `--yes` skips the question, `--keep-data` keeps them) and deletes the
program. A system service is removed separately with `uninstall-service`.

All settings are made on the page; the program takes no settings on the command line: Kaddio address, token, DICOM port,
AE title, which IP addresses may send, upload settings, spool folder, log level,
the page's own port, and whether it starts
when you log in. The page also shows the latest log lines. There is no
password: the page only answers on this computer and refuses requests from other
websites. Anyone who can run programs on the computer can change the settings. On a
computer without a screen, reach the page over SSH with
`ssh -L 8080:127.0.0.1:8080 user@computer`. If port 8080 is taken, the program uses
the next free one and prints the address.

The Kaddio address must start with `https://` (plain `http://` is only accepted for
`localhost`).

More in [docs/details.md](docs/details.md).

## Notes

No TLS or authentication on the DICOM side: keep it on a trusted network. It only
transports files and is not a medical device. Provided as is, under the
[Apache License 2.0](LICENSE).
