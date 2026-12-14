package main

import (
	"fmt"
	"html"
	"strconv"
	"strings"
	"unicode/utf16"
)

const (
	serviceName      = "kaddio-dicom-forwarder"
	launchdLabel     = "com.kaddio.dicom-forwarder"
	windowsTaskName  = "Kaddio DICOM forwarder"
	systemdUnitPath  = "/etc/systemd/system/kaddio-dicom-forwarder.service"
	systemdEnvPath   = "/etc/kaddio-dicom-forwarder.env"
	launchdPlistPath = "/Library/LaunchDaemons/com.kaddio.dicom-forwarder.plist"
)

type serviceSettings struct {
	token    string
	url      string
	aet      string
	spool    string
	logLevel string
	port     int
	parallel int
	uiPort   int
	uiCode   string

	allowedIPs  string
	allowedAETs string
	maxBackoff  int
}

func (s serviceSettings) environment() [][2]string {
	pairs := [][2]string{
		{"KADDIO_TOKEN", s.token},
		{"KADDIO_URL", s.url},
		{"KADDIO_AET", s.aet},
		{"KADDIO_SPOOL", s.spool},
		{"KADDIO_LOG_LEVEL", s.logLevel},
		{"KADDIO_PORT", strconv.Itoa(s.port)},
		{"KADDIO_MAX_PARALLEL", strconv.Itoa(s.parallel)},
		{"KADDIO_UI_PORT", strconv.Itoa(s.uiPort)},
		{"KADDIO_UI_CODE", s.uiCode},
		{"KADDIO_ALLOWED_IPS", s.allowedIPs},
		{"KADDIO_ALLOWED_AETS", s.allowedAETs},
		{"KADDIO_MAX_BACKOFF", strconv.Itoa(s.maxBackoff)},
	}
	var set [][2]string
	for _, pair := range pairs {
		if pair[1] != "" {
			set = append(set, pair)
		}
	}
	return set
}

func quoteIfNeeded(value string) string {
	if strings.ContainsAny(value, " \t#\"'") {
		return `"` + strings.ReplaceAll(value, `"`, `\"`) + `"`
	}
	return value
}

func renderEnvFile(s serviceSettings) string {
	var b strings.Builder
	for _, pair := range s.environment() {
		fmt.Fprintf(&b, "%s=%s\n", pair[0], quoteIfNeeded(pair[1]))
	}
	return b.String()
}

func renderSystemdUnit(executable string) string {
	return fmt.Sprintf(`[Unit]
Description=Kaddio DICOM forwarder
After=network-online.target
Wants=network-online.target

[Service]
EnvironmentFile=%s
ExecStart=%s
Restart=always
RestartSec=5
DynamicUser=yes
StateDirectory=%s
NoNewPrivileges=yes

[Install]
WantedBy=multi-user.target
`, systemdEnvPath, executable, serviceName)
}

func renderLaunchdPlist(executable string, s serviceSettings) string {
	var env strings.Builder
	for _, pair := range s.environment() {
		fmt.Fprintf(&env, "\t\t<key>%s</key>\n\t\t<string>%s</string>\n", pair[0], html.EscapeString(pair[1]))
	}
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>%s</string>
	<key>ProgramArguments</key>
	<array>
		<string>%s</string>
	</array>
	<key>EnvironmentVariables</key>
	<dict>
%s	</dict>
	<key>RunAtLoad</key>
	<true/>
	<key>KeepAlive</key>
	<true/>
	<key>StandardErrorPath</key>
	<string>/var/log/kaddio-dicom-forwarder.log</string>
</dict>
</plist>
`, launchdLabel, html.EscapeString(executable), env.String())
}

func renderWindowsTaskXML(executable, configPath string) string {
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <RegistrationInfo>
    <Description>Receives DICOM images and forwards them to Kaddio</Description>
  </RegistrationInfo>
  <Triggers>
    <BootTrigger>
      <Enabled>true</Enabled>
    </BootTrigger>
  </Triggers>
  <Principals>
    <Principal id="Author">
      <UserId>S-1-5-18</UserId>
      <RunLevel>HighestAvailable</RunLevel>
    </Principal>
  </Principals>
  <Settings>
    <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>
    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>
    <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>
    <StartWhenAvailable>true</StartWhenAvailable>
    <ExecutionTimeLimit>PT0S</ExecutionTimeLimit>
    <RestartOnFailure>
      <Interval>PT1M</Interval>
      <Count>999</Count>
    </RestartOnFailure>
  </Settings>
  <Actions Context="Author">
    <Exec>
      <Command>%s</Command>
      <Arguments>--config "%s"</Arguments>
    </Exec>
  </Actions>
</Task>
`, html.EscapeString(executable), html.EscapeString(configPath))
}

func encodeUTF16WithBOM(text string) []byte {
	units := utf16.Encode([]rune(strings.ReplaceAll(text, "\n", "\r\n")))
	out := []byte{0xff, 0xfe}
	for _, unit := range units {
		out = append(out, byte(unit), byte(unit>>8))
	}
	return out
}
