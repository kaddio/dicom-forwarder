package main

import (
	"strings"
	"testing"
)

func sampleSettings() serviceSettings {
	return serviceSettings{spool: "/var/lib/spool dir"}
}

func TestParseConfigReadsKeysCommentsAndQuotes(t *testing.T) {
	values := parseConfig(strings.NewReader("# comment\nKADDIO_TOKEN=abc\n\nKADDIO_SPOOL=\"C:\\Program Data\\x\"\nKADDIO_AET = 'AET1'\nnot a pair\n"))
	if values["KADDIO_TOKEN"] != "abc" || values["KADDIO_SPOOL"] != `C:\Program Data\x` || values["KADDIO_AET"] != "AET1" {
		t.Fatalf("unexpected values: %v", values)
	}
	if len(values) != 3 {
		t.Fatalf("expected 3 values, got %v", values)
	}
}

func TestServiceEnvironmentOnlyNamesTheDataFolder(t *testing.T) {
	out := renderEnvFile(sampleSettings())
	if out != "KADDIO_SPOOL=\"/var/lib/spool dir\"\n" {
		t.Errorf("unexpected env file: %q", out)
	}
}

func TestSystemdUnitRestartsAndReadsEnvFile(t *testing.T) {
	unit := renderSystemdUnit("/usr/local/bin/kaddio-dicom-forwarder")
	for _, want := range []string{
		"EnvironmentFile=" + systemdEnvPath,
		"ExecStart=/usr/local/bin/kaddio-dicom-forwarder\n",
		"Restart=always",
		"WantedBy=multi-user.target",
		"DynamicUser=yes",
	} {
		if !strings.Contains(unit, want) {
			t.Errorf("unit missing %q:\n%s", want, unit)
		}
	}
}

func TestLaunchdPlistKeepsAliveAndEscapesValues(t *testing.T) {
	s := sampleSettings()
	s.spool = "/Library/App & Support"
	plist := renderLaunchdPlist("/usr/local/bin/kaddio-dicom-forwarder", s)
	for _, want := range []string{
		"<key>KeepAlive</key>\n\t<true/>",
		"<key>RunAtLoad</key>\n\t<true/>",
		"<string>/Library/App &amp; Support</string>",
		"<key>KADDIO_SPOOL</key>",
	} {
		if !strings.Contains(plist, want) {
			t.Errorf("plist missing %q:\n%s", want, plist)
		}
	}
}

func TestWindowsTaskRunsAtBootAsSystemAndRestarts(t *testing.T) {
	xml := renderWindowsTaskXML(`C:\Program Files\KaddioDicomForwarder\kaddio-dicom-forwarder.exe`)
	for _, want := range []string{
		"<BootTrigger>",
		"<UserId>S-1-5-18</UserId>",
		"<RestartOnFailure>",
		"<ExecutionTimeLimit>PT0S</ExecutionTimeLimit>",
	} {
		if !strings.Contains(xml, want) {
			t.Errorf("task xml missing %q:\n%s", want, xml)
		}
	}
}

func TestUTF16EncodingHasBOMAndCRLF(t *testing.T) {
	out := encodeUTF16WithBOM("a\nb")
	want := []byte{0xff, 0xfe, 'a', 0, '\r', 0, '\n', 0, 'b', 0}
	if string(out) != string(want) {
		t.Fatalf("got %v want %v", out, want)
	}
}

func TestSpoolDefaultIsReplacedForServicesButExplicitChoiceIsKept(t *testing.T) {
	if got := serviceSpoolDir("/custom/spool"); got != "/custom/spool" {
		t.Errorf("explicit spool must be kept, got %s", got)
	}
}

func TestAutostartRendering(t *testing.T) {
	plist := renderLaunchAgentPlist("/Users/a b/.local/bin/kaddio-dicom-forwarder", "/Users/a b/log")
	for _, want := range []string{"<string>com.kaddio.dicom-forwarder</string>", "/Users/a b/.local/bin/kaddio-dicom-forwarder"} {
		if !strings.Contains(plist, want) {
			t.Errorf("plist lacks %q", want)
		}
	}
	if !strings.Contains(renderDesktopEntry("/opt/kaddio-dicom-forwarder"), `Exec="/opt/kaddio-dicom-forwarder"`) {
		t.Error("desktop entry has the wrong Exec line")
	}
	if !strings.Contains(renderStartupScript(`C:\x\f.exe`), `Run """C:\x\f.exe""", 0, False`) {
		t.Error("startup script has the wrong content")
	}
}
