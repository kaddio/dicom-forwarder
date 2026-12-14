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

Run `kaddio-dicom-forwarder --help` for all options (`--url`, `--port`, `--aet`,
`--spool`, ...). More in [docs/details.md](docs/details.md).

## Notes

No TLS or authentication on the DICOM side: keep it on a trusted network. It only
transports files and is not a medical device. Provided as is, under the
[Apache License 2.0](LICENSE).
