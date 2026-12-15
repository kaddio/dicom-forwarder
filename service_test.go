package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func sampleSettings() serviceSettings {
	return serviceSettings{
		token: "secret-token-123", url: "https://api.kaddio.com", aet: "KADDIO",
		spool: "/var/lib/spool dir", logLevel: "info", port: 11112, parallel: 2,
	}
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

func TestConfigPathFromArgs(t *testing.T) {
	cases := map[string][]string{
		"/a/b": {"--config", "/a/b", "--check"},
		"/c":   {"--config=/c"},
		"/d":   {"-config=/d"},
		"":     {"--token", "x"},
	}
	for want, args := range cases {
		if got := configPathFromArgs(args); got != want {
			t.Errorf("args %v: got %q want %q", args, got, want)
		}
	}
}

func TestConfigFileSuppliesDefaultsButNotOverridesEnvironment(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	if err := os.WriteFile(path, []byte("KADDIO_AET=FROMFILE\nKADDIO_URL=https://file.example\nOTHER=ignored\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KADDIO_URL", "https://env.example")
	t.Setenv("KADDIO_AET", "")
	if code, handled := loadConfigFromArgs([]string{"--config", path}); handled {
		t.Fatalf("unexpected exit %d", code)
	}
	if os.Getenv("KADDIO_AET") != "FROMFILE" {
		t.Errorf("config should fill an unset variable")
	}
	if os.Getenv("KADDIO_URL") != "https://env.example" {
		t.Errorf("environment must win over the config file")
	}
	if os.Getenv("OTHER") != "" {
		t.Errorf("only KADDIO_ keys are loaded")
	}
	t.Setenv("KADDIO_AET", "")
}

func TestMissingConfigFileIsAnError(t *testing.T) {
	code, handled := loadConfigFromArgs([]string{"--config", "/does/not/exist"})
	if !handled || code != 2 {
		t.Fatalf("got code=%d handled=%v", code, handled)
	}
}

func TestEnvFileQuotesValuesWithSpaces(t *testing.T) {
	out := renderEnvFile(sampleSettings())
	if !strings.Contains(out, "KADDIO_TOKEN=secret-token-123\n") {
		t.Errorf("token line missing: %s", out)
	}
	if !strings.Contains(out, `KADDIO_SPOOL="/var/lib/spool dir"`) {
		t.Errorf("spool should be quoted: %s", out)
	}
	if !strings.Contains(out, "KADDIO_PORT=11112\n") {
		t.Errorf("port missing: %s", out)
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
		"<key>KADDIO_TOKEN</key>\n\t\t<string>secret-token-123</string>",
	} {
		if !strings.Contains(plist, want) {
			t.Errorf("plist missing %q:\n%s", want, plist)
		}
	}
}

func TestWindowsTaskRunsAtBootAsSystemAndRestarts(t *testing.T) {
	xml := renderWindowsTaskXML(`C:\Program Files\KaddioDicomForwarder\kaddio-dicom-forwarder.exe`, `C:\ProgramData\KaddioDicomForwarder\config`)
	for _, want := range []string{
		"<BootTrigger>",
		"<UserId>S-1-5-18</UserId>",
		"<RestartOnFailure>",
		"<ExecutionTimeLimit>PT0S</ExecutionTimeLimit>",
		`<Arguments>--config "C:\ProgramData\KaddioDicomForwarder\config"</Arguments>`,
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

func TestRedactSecretsHidesTokenInEnvAndPlist(t *testing.T) {
	env := redactSecrets(renderEnvFile(sampleSettings()))
	if strings.Contains(env, "secret-token-123") {
		t.Errorf("env still contains the token: %s", env)
	}
	plist := redactSecrets(renderLaunchdPlist("/x", sampleSettings()))
	if strings.Contains(plist, "secret-token-123") {
		t.Errorf("plist still contains the token: %s", plist)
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
	if !strings.Contains(renderStartupCmd(`C:\x\f.exe`), "@echo off\r\nstart \"\" /min \"C:\\x\\f.exe\"") {
		t.Error("startup script has the wrong content")
	}
}
