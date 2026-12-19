package cmd

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	log "github.com/sirupsen/logrus"
)

// runCommand runs the command and returns stdout, stderr and the error.
func runCommand(t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	var out, errOut bytes.Buffer
	command := newRootCmd()
	command.SetArgs(args)
	command.SetOut(&out)
	command.SetErr(&errOut)
	err = command.Execute()
	return out.String(), errOut.String(), err
}

func inverterOnlyConfig(t *testing.T) string {
	t.Helper()
	server := startModbusServer(t, testRegisters())
	return writeConfig(t, fmt.Sprintf("inverters:\n  - name: roof\n    host: %s\n    port: %d\n", server.Host, server.Port))
}

func TestCommandOnce(t *testing.T) {
	config := inverterOnlyConfig(t)
	tests := map[string]struct {
		args   []string
		logged bool
	}{
		"default level":  {[]string{"-C", config, "--once"}, false},
		"positional":     {[]string{config, "--once", "--info"}, true},
		"debug":          {[]string{"--config", config, "--once", "--debug"}, true},
		"log level flag": {[]string{"-C", config, "--once", "--log-level", "info"}, true},
	}
	for name, test := range tests {
		_, stderr, err := runCommand(t, test.args...)
		if err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if strings.Contains(stderr, "Readings inverter roof") != test.logged {
			t.Errorf("%s: unexpected log output %q", name, stderr)
		}
	}
}

func TestCommandErrors(t *testing.T) {
	config := inverterOnlyConfig(t)
	for name, args := range map[string][]string{
		"missing file":  {"-C", filepath.Join(t.TempDir(), "none.yml")},
		"bad level":     {"-C", config, "--log-level", "loud"},
		"two levels":    {"-C", config, "--debug", "--info"},
		"two arguments": {config, config},
		"unknown flag":  {"--nope"},
		"bad interface": {"-C", writeConfig(t, "homemanager:\n  interface: nope0\n")},
	} {
		if _, _, err := runCommand(t, args...); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func TestVersionCommand(t *testing.T) {
	stdout, _, err := runCommand(t, "version")
	if err != nil || !strings.HasPrefix(stdout, "read_sma version ") {
		t.Errorf("version = %q, %v", stdout, err)
	}
}

func TestExecute(t *testing.T) {
	args := os.Args
	t.Cleanup(func() { os.Args = args })
	os.Args = []string{appName, "version"}
	if err := Execute(); err != nil {
		t.Fatal(err)
	}
}

func TestRunStopsOnCancel(t *testing.T) {
	log.SetOutput(io.Discard)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	config := &appConfig{Refresh: 1, Inverters: []inverterConfig{startModbusServer(t, testRegisters())}}
	if err := run(ctx, config, false); err != nil {
		t.Fatal(err)
	}
}

func TestDefaultConfigSearch(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home) // home directory on Windows
	t.Chdir(t.TempDir())

	if _, err := loadConfig(""); err == nil {
		t.Error("expected error without any config file")
	}
	// a file without YAML extension, like the built binary, is not a config
	if err := os.WriteFile(appName, []byte("binary"), 0600); err != nil {
		t.Fatal(err)
	}
	if path, err := findConfig(); err == nil {
		t.Errorf("found %s", path)
	}
	dir := filepath.Join(home, "."+appName)
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "read_sma.yaml"), []byte("refresh: 7\nhomemanager: {}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	config, err := loadConfig("")
	if err != nil || config.Refresh != 7 {
		t.Errorf("config = %+v, %v", config, err)
	}
}
