package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestVersionExitsBeforeStartup(t *testing.T) {
	root := t.TempDir()
	data := filepath.Join(root, "data")
	var output bytes.Buffer
	err := start([]string{"--config", filepath.Join(root, "missing.json"), "--data", data, "--version"}, &output)
	if err != nil || output.String() != "lanhibp "+version+"\n" {
		t.Fatalf("version output %q, error %v", output.String(), err)
	}
	if _, err = os.Stat(data); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("version check touched the data directory")
	}
}
