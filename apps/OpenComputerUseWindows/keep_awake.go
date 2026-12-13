package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"
)

// Mirror ocu config path resolution even when the native server runs without Node.
func ocuConfigPath() string {
	if file := os.Getenv("OPEN_COMPUTER_USE_CONFIG_FILE"); file != "" {
		return file
	}
	base := os.Getenv("XDG_CONFIG_HOME")
	if base == "" {
		home := os.Getenv("HOME")
		if home == "" {
			home, _ = os.UserHomeDir()
		}
		base = filepath.Join(home, ".config")
	}
	return filepath.Join(base, "ocu", "config.json")
}

type sleepOptions struct {
	idle bool
	lid  bool
}

func mcpSleepOptions() sleepOptions {
	var config map[string]any
	if file := ocuConfigPath(); filepath.IsAbs(file) {
		if data, err := os.ReadFile(file); err == nil {
			if json.Unmarshal(data, &config) != nil {
				config = nil
			}
		}
	}
	power, _ := config["power"].(map[string]any)
	enabled := func(name, env string) bool {
		switch os.Getenv(env) {
		case "1", "true":
			return true
		case "0", "false":
			return false
		}
		value, _ := power[name].(bool)
		return value
	}
	return sleepOptions{
		idle: enabled("keepAwake", "OPEN_COMPUTER_USE_KEEP_AWAKE"),
		lid:  enabled("preventLidSleep", "OPEN_COMPUTER_USE_PREVENT_LID_SLEEP"),
	}
}

type sleepRequest func(sleepOptions) (release func(), err error)

func runWithSleepPrevention(options sleepOptions, acquire sleepRequest, run func() error) error {
	release, err := acquire(options)
	if err != nil {
		return fmt.Errorf("cannot prevent requested sleep: %w", err)
	}
	defer release()
	return run()
}

func runKeepAwake(args []string, out io.Writer, acquire sleepRequest) error {
	var seconds uint64
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		fmt.Fprint(out, helpText("keep-awake"))
		return nil
	}
	options := sleepOptions{idle: true}
	for len(args) > 0 {
		switch {
		case args[0] == "--prevent-lid-sleep" && !options.lid:
			options.lid = true
			args = args[1:]
		case args[0] == "--seconds" && len(args) > 1 && seconds == 0:
			var err error
			seconds, err = strconv.ParseUint(args[1], 10, 32)
			if err != nil || seconds == 0 {
				return fmt.Errorf("expected --seconds with a positive 32-bit integer\n%s", helpText("keep-awake"))
			}
			args = args[2:]
		default:
			return fmt.Errorf("invalid or repeated keep-awake option: %s\n%s", args[0], helpText("keep-awake"))
		}
	}
	return runWithSleepPrevention(options, acquire, func() error {
		stop := make(chan os.Signal, 1)
		signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
		defer signal.Stop(stop)
		var timeout <-chan time.Time
		limit := ""
		if seconds > 0 {
			timeout = time.After(time.Duration(seconds) * time.Second)
			limit = fmt.Sprintf(" for %d s", seconds)
		}
		if options.lid {
			limit += " (lid protection requested on AC and battery)"
		}
		if _, err := fmt.Fprintf(out, "Preventing idle system sleep%s. Press Ctrl+C to stop.\n", limit); err != nil {
			return err
		}
		select {
		case <-stop:
		case <-timeout:
		}
		return nil
	})
}
