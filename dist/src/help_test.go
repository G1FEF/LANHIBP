package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHelpBeforeStartup(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "absent")
	for _, opt := range []string{"--help", "-h", "-help"} {
		var out bytes.Buffer
		if err := start([]string{"--config", filepath.Join(dir, "missing.json"), "--data", dir, "--upgrade", opt}, &out); err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{version, "--help", "--check-upgrade", "--upgrade", "--status", "--update", "--version", "--data", "--config", "/var/lib/lanhibp", "/etc/lanhibp/config.json"} {
			if !strings.Contains(out.String(), want) {
				t.Errorf("%s missing %s", opt, want)
			}
		}
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatal("unexpected startup files")
		}
	}
}
