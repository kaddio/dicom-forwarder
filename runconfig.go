package main

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

const (
	savedSettingsFile = "settings.conf"
	uiPortFile        = "ui.port"
	defaultUIPort     = 8080
	dataDirEnv        = "KADDIO_SPOOL"
)

func dataDir() string {
	return envOr(dataDirEnv, defaultSpoolDir())
}

func runningUIPort(stateDir string) int {
	content, err := os.ReadFile(filepath.Join(stateDir, uiPortFile))
	if err == nil {
		if port, err := strconv.Atoi(strings.TrimSpace(string(content))); err == nil && port > 0 {
			return port
		}
	}
	return applySavedSettings(defaultRunConfig(), readSavedSettings(stateDir)).uiPort
}

type runConfig struct {
	token      string
	url        string
	aet        string
	logLevel   string
	spool      string
	allowedIPs string
	port       int
	parallel   int
	uiPort     int
	maxBackoff int
}

type settingKind int

const (
	kindString settingKind = iota
	kindInt
)

type settingDef struct {
	env    string
	kind   settingKind
	string func(*runConfig) *string
	number func(*runConfig) *int
}

var settingDefs = []settingDef{
	{env: "KADDIO_TOKEN", string: func(c *runConfig) *string { return &c.token }},
	{env: "KADDIO_URL", string: func(c *runConfig) *string { return &c.url }},
	{env: "KADDIO_AET", string: func(c *runConfig) *string { return &c.aet }},
	{env: "KADDIO_LOG_LEVEL", string: func(c *runConfig) *string { return &c.logLevel }},
	{env: "KADDIO_SPOOL", string: func(c *runConfig) *string { return &c.spool }},
	{env: "KADDIO_ALLOWED_IPS", string: func(c *runConfig) *string { return &c.allowedIPs }},
	{env: "KADDIO_PORT", kind: kindInt, number: func(c *runConfig) *int { return &c.port }},
	{env: "KADDIO_MAX_PARALLEL", kind: kindInt, number: func(c *runConfig) *int { return &c.parallel }},
	{env: "KADDIO_UI_PORT", kind: kindInt, number: func(c *runConfig) *int { return &c.uiPort }},
	{env: "KADDIO_MAX_BACKOFF", kind: kindInt, number: func(c *runConfig) *int { return &c.maxBackoff }},
}

func savedSettingsPath(stateDir string) string {
	return filepath.Join(stateDir, savedSettingsFile)
}

func readSavedSettings(stateDir string) map[string]string {
	file, err := os.Open(savedSettingsPath(stateDir))
	if err != nil {
		return map[string]string{}
	}
	defer file.Close()
	return parseConfig(file)
}

func writeSavedSettings(stateDir string, values map[string]string) error {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, key := range keys {
		fmt.Fprintf(&b, "%s=%s\n", key, quoteIfNeeded(values[key]))
	}
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		return err
	}
	path := savedSettingsPath(stateDir)
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		return err
	}
	return os.Chmod(path, 0o600)
}

func clearSavedSettings(stateDir string) error {
	err := os.Remove(savedSettingsPath(stateDir))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func defaultRunConfig() runConfig {
	return runConfig{
		url: defaultURL, aet: "KADDIO", logLevel: "info", spool: defaultSpoolDir(),
		port: 11112, parallel: 2, uiPort: defaultUIPort, maxBackoff: 300,
	}
}

func applySavedSettings(base runConfig, saved map[string]string) runConfig {
	cfg := base
	for _, def := range settingDefs {
		value, present := saved[def.env]
		if !present {
			continue
		}
		if def.kind == kindString {
			*def.string(&cfg) = value
			continue
		}
		if n, err := strconv.Atoi(value); err == nil && n > 0 {
			*def.number(&cfg) = n
		}
	}
	return cfg
}

func (cfg runConfig) saved() map[string]string {
	values := map[string]string{}
	c := cfg
	for _, def := range settingDefs {
		if def.kind == kindString {
			values[def.env] = *def.string(&c)
		} else {
			values[def.env] = strconv.Itoa(*def.number(&c))
		}
	}
	return values
}

func splitList(value string) []string {
	var out []string
	for _, item := range strings.FieldsFunc(value, func(r rune) bool { return r == ',' || r == ';' || r == ' ' || r == '\n' || r == '\t' }) {
		if item = strings.TrimSpace(item); item != "" {
			out = append(out, item)
		}
	}
	return out
}

func parseAllowedNets(value string) ([]*net.IPNet, error) {
	var nets []*net.IPNet
	for _, item := range splitList(value) {
		if !strings.Contains(item, "/") {
			ip := net.ParseIP(item)
			if ip == nil {
				return nil, fmt.Errorf("%q is not an IP address or network", item)
			}
			bits := 128
			if ip.To4() != nil {
				bits = 32
				ip = ip.To4()
			}
			nets = append(nets, &net.IPNet{IP: ip, Mask: net.CIDRMask(bits, bits)})
			continue
		}
		_, network, err := net.ParseCIDR(item)
		if err != nil {
			return nil, fmt.Errorf("%q is not an IP address or network", item)
		}
		nets = append(nets, network)
	}
	return nets, nil
}

func checkWritableDir(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	probe, err := os.CreateTemp(dir, ".write-test-*")
	if err != nil {
		return err
	}
	name := probe.Name()
	_ = probe.Close()
	return os.Remove(name)
}

var validLogLevels = map[string]bool{"debug": true, "info": true, "warn": true, "error": true}

func validateRunConfig(cfg runConfig) error {
	if strings.TrimSpace(cfg.token) == "" {
		return fmt.Errorf("token is required")
	}
	if err := validateUploadURL(cfg.url); err != nil {
		return err
	}
	if cfg.port < 1 || cfg.port > 65535 {
		return fmt.Errorf("port must be between 1 and 65535")
	}
	if cfg.uiPort < 1 || cfg.uiPort > 65535 {
		return fmt.Errorf("web interface port must be between 1 and 65535")
	}
	if cfg.port == cfg.uiPort {
		return fmt.Errorf("the DICOM port and the web interface port must differ")
	}
	if len(cfg.aet) < 1 || len(cfg.aet) > 16 || strings.ContainsAny(cfg.aet, "\\\n\r\t") {
		return fmt.Errorf("AE title must be 1 to 16 characters")
	}
	if cfg.parallel < 1 || cfg.parallel > 16 {
		return fmt.Errorf("simultaneous uploads must be between 1 and 16")
	}
	if !validLogLevels[cfg.logLevel] {
		return fmt.Errorf("log level must be debug, info, warn or error")
	}
	if cfg.maxBackoff < 5 || cfg.maxBackoff > 86400 {
		return fmt.Errorf("longest retry delay must be between 5 and 86400 seconds")
	}
	if _, err := parseAllowedNets(cfg.allowedIPs); err != nil {
		return err
	}
	if strings.TrimSpace(cfg.spool) == "" {
		return fmt.Errorf("spool folder is required")
	}
	return nil
}

func isLoopbackHost(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func urlWarning(address string) string {
	parsed, err := url.Parse(address)
	if err != nil {
		return ""
	}
	host := strings.ToLower(parsed.Hostname())
	if host == "kaddio.com" || strings.HasSuffix(host, ".kaddio.com") || isLoopbackHost(host) {
		return ""
	}
	return host
}

func validateUploadURL(address string) error {
	parsed, err := url.Parse(address)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "https" && parsed.Scheme != "http") {
		return fmt.Errorf("URL must start with https://")
	}
	if parsed.Scheme == "http" && !isLoopbackHost(parsed.Hostname()) {
		return fmt.Errorf("URL must use https:// (http:// is only allowed for localhost)")
	}
	return nil
}
