package main

import (
	"fmt"
	"html"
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
	spool string
}

func (s serviceSettings) environment() [][2]string {
	return [][2]string{{dataDirEnv, s.spool}}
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

func renderWindowsTaskXML(executable string) string {
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <RegistrationInfo>
    <Description>Receives DICOM data and forwards it to Kaddio</Description>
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
    </Exec>
  </Actions>
</Task>
`, html.EscapeString(executable))
}

func encodeUTF16WithBOM(text string) []byte {
	units := utf16.Encode([]rune(strings.ReplaceAll(text, "\n", "\r\n")))
	out := []byte{0xff, 0xfe}
	for _, unit := range units {
		out = append(out, byte(unit), byte(unit>>8))
	}
	return out
}
