package main

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

const savedSettingsFile = "settings.conf"

type runConfig struct {
	token    string
	url      string
	aet      string
	logLevel string
	port     int
	parallel int
}

var editableFlags = map[string]string{
	"token":        "KADDIO_TOKEN",
	"url":          "KADDIO_URL",
	"aet":          "KADDIO_AET",
	"log-level":    "KADDIO_LOG_LEVEL",
	"port":         "KADDIO_PORT",
	"max-parallel": "KADDIO_MAX_PARALLEL",
}

func savedSettingsPath(spoolDir string) string {
	return filepath.Join(spoolDir, savedSettingsFile)
}

func readSavedSettings(spoolDir string) map[string]string {
	file, err := os.Open(savedSettingsPath(spoolDir))
	if err != nil {
		return map[string]string{}
	}
	defer file.Close()
	return parseConfig(file)
}

func writeSavedSettings(spoolDir string, values map[string]string) error {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, key := range keys {
		fmt.Fprintf(&b, "%s=%s\n", key, quoteIfNeeded(values[key]))
	}
	if err := os.MkdirAll(spoolDir, 0o755); err != nil {
		return err
	}
	path := savedSettingsPath(spoolDir)
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		return err
	}
	return os.Chmod(path, 0o600)
}

func clearSavedSettings(spoolDir string) error {
	err := os.Remove(savedSettingsPath(spoolDir))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// applySavedSettings lets settings saved from the web interface override
// flag defaults and the environment, but never a flag given on the command line.
func applySavedSettings(base runConfig, explicitFlags map[string]bool, saved map[string]string) runConfig {
	cfg := base
	pick := func(flagName string) (string, bool) {
		if explicitFlags[flagName] {
			return "", false
		}
		value, ok := saved[editableFlags[flagName]]
		return value, ok && value != ""
	}
	if v, ok := pick("token"); ok {
		cfg.token = v
	}
	if v, ok := pick("url"); ok {
		cfg.url = v
	}
	if v, ok := pick("aet"); ok {
		cfg.aet = v
	}
	if v, ok := pick("log-level"); ok {
		cfg.logLevel = v
	}
	if v, ok := pick("port"); ok {
		if n, err := strconv.Atoi(v); err == nil {
			cfg.port = n
		}
	}
	if v, ok := pick("max-parallel"); ok {
		if n, err := strconv.Atoi(v); err == nil {
			cfg.parallel = n
		}
	}
	return cfg
}

var validLogLevels = map[string]bool{"debug": true, "info": true, "warn": true, "error": true}

func validateRunConfig(cfg runConfig, uiPort int) error {
	if strings.TrimSpace(cfg.token) == "" {
		return fmt.Errorf("token is required")
	}
	parsed, err := url.Parse(cfg.url)
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Host == "" {
		return fmt.Errorf("URL must start with https:// or http://")
	}
	if cfg.port < 1 || cfg.port > 65535 {
		return fmt.Errorf("port must be between 1 and 65535")
	}
	if cfg.port == uiPort {
		return fmt.Errorf("port %d is used by the web interface", uiPort)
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
	return nil
}

func (cfg runConfig) saved() map[string]string {
	return map[string]string{
		"KADDIO_TOKEN":        cfg.token,
		"KADDIO_URL":          cfg.url,
		"KADDIO_AET":          cfg.aet,
		"KADDIO_LOG_LEVEL":    cfg.logLevel,
		"KADDIO_PORT":         strconv.Itoa(cfg.port),
		"KADDIO_MAX_PARALLEL": strconv.Itoa(cfg.parallel),
	}
}
