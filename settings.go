package main

import (
	"bufio"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
)

type settings struct {
	token       *string
	url         *string
	aet         *string
	spool       *string
	logLevel    *string
	uiCode      *string
	allowedIPs  *string
	allowedAETs *string
	port        *int
	parallel    *int
	uiPort      *int
	maxBackoff  *int
}

func envInt(key string, fallback int) int {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return fallback
}

func defineSettings(fs *flag.FlagSet) settings {
	fs.String("config", "", "file with KADDIO_* settings, one KEY=VALUE per line")
	return settings{
		token:       fs.String("token", envOr("KADDIO_TOKEN", ""), "Kaddio imaging token (env KADDIO_TOKEN)"),
		url:         fs.String("url", envOr("KADDIO_URL", defaultURL), "Kaddio base URL (env KADDIO_URL)"),
		port:        fs.Int("port", envInt("KADDIO_PORT", 11112), "DICOM port to listen on (env KADDIO_PORT)"),
		aet:         fs.String("aet", envOr("KADDIO_AET", "KADDIO"), "AE title of this receiver (env KADDIO_AET)"),
		spool:       fs.String("spool", envOr("KADDIO_SPOOL", defaultSpoolDir()), "spool directory (env KADDIO_SPOOL)"),
		parallel:    fs.Int("max-parallel", envInt("KADDIO_MAX_PARALLEL", 2), "number of simultaneous uploads (env KADDIO_MAX_PARALLEL)"),
		uiPort:      fs.Int("ui-port", envInt("KADDIO_UI_PORT", 8080), "port of the local web interface on 127.0.0.1, 0 turns it off (env KADDIO_UI_PORT)"),
		uiCode:      fs.String("ui-code", envOr("KADDIO_UI_CODE", ""), "access code needed to change settings in the web interface (env KADDIO_UI_CODE)"),
		allowedIPs:  fs.String("allowed-ips", envOr("KADDIO_ALLOWED_IPS", ""), "only accept connections from these IP addresses or networks, comma separated (env KADDIO_ALLOWED_IPS)"),
		allowedAETs: fs.String("allowed-aets", envOr("KADDIO_ALLOWED_AETS", ""), "only accept these calling AE titles, comma separated (env KADDIO_ALLOWED_AETS)"),
		maxBackoff:  fs.Int("max-backoff", envInt("KADDIO_MAX_BACKOFF", 300), "longest delay in seconds between upload retries (env KADDIO_MAX_BACKOFF)"),
		logLevel:    fs.String("log-level", envOr("KADDIO_LOG_LEVEL", "info"), "debug, info, warn or error (env KADDIO_LOG_LEVEL)"),
	}
}

func parseConfig(r io.Reader) map[string]string {
	values := map[string]string{}
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, found := strings.Cut(line, "=")
		if !found {
			continue
		}
		value = strings.TrimSpace(value)
		if len(value) >= 2 && value[0] == value[len(value)-1] && (value[0] == '"' || value[0] == '\'') {
			value = value[1 : len(value)-1]
		}
		values[strings.TrimSpace(key)] = value
	}
	return values
}

func configPathFromArgs(args []string) string {
	for i, arg := range args {
		for _, prefix := range []string{"--config=", "-config="} {
			if strings.HasPrefix(arg, prefix) {
				return strings.TrimPrefix(arg, prefix)
			}
		}
		if (arg == "--config" || arg == "-config") && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}

// loadConfigFromArgs makes a --config file act as environment defaults, so the
// precedence is flag, then real environment, then config file, then default.
func loadConfigFromArgs(args []string) (exitCode int, handled bool) {
	path := configPathFromArgs(args)
	if path == "" {
		return 0, false
	}
	file, err := os.Open(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Cannot read config file: %v\n", err)
		return 2, true
	}
	defer file.Close()
	for key, value := range parseConfig(file) {
		if strings.HasPrefix(key, "KADDIO_") && os.Getenv(key) == "" {
			_ = os.Setenv(key, value)
		}
	}
	return 0, false
}
