package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestUpgradeVersions(t *testing.T) {
	a, _ := numbers("1.10.0")
	b, _ := numbers("1.9.9")
	if slices.Compare(a, b) <= 0 {
		t.Fatal("numeric comparison")
	}
	for _, v := range []string{"1.2", "1.2.3-beta", "-1.2.3", "1.02.3", "1.2.3.4"} {
		if _, err := numbers(v); err == nil {
			t.Fatal(v)
		}
	}
}
func TestUpgradeSource(t *testing.T) {
	sha := strings.Repeat("a", 40)
	blob := []byte("unexpected data")
	sum := fmt.Sprintf("%x", sha256.Sum256([]byte("expected data")))
	src := releaseSource(func(path string, _ int64) ([]byte, error) {
		if path == "/commits/main" {
			return []byte(`{"sha":"` + sha + `"}`), nil
		}
		if !strings.HasSuffix(path, "?ref="+sha) {
			t.Fatal("not pinned", path)
		}
		switch strings.Split(path, "?")[0] {
		case "/contents/dist/VERSION_HISTORY.md":
			return []byte("# History\n## 1.10.0 — 2026-12-26\n## 1.5.0 — earlier"), nil
		case "/contents/dist/SHA256SUMS":
			return []byte(sum + "  lanhibp-linux-amd64"), nil
		case "/contents/dist/lanhibp-linux-amd64":
			return blob, nil
		}
		return nil, errors.New("unexpected file")
	})
	r, err := src.latest()
	if err != nil || r.number != "1.10.0" {
		t.Fatal(r, err)
	}
	if _, err = src.binary(r, "amd64"); err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatal(err)
	}
	sum = fmt.Sprintf("%x", sha256.Sum256(blob))
	if _, err = src.binary(r, "amd64"); err == nil || !strings.Contains(err.Error(), "format") {
		t.Fatal(err)
	}
}
func TestUpgradeSwap(t *testing.T) {
	for _, fail := range []bool{false, true} {
		dir := t.TempDir()
		path := filepath.Join(dir, "lanhibp")
		if err := os.WriteFile(path, []byte("old"), 0755); err != nil {
			t.Fatal(err)
		}
		check := func(p, want string) {
			b, e := os.ReadFile(p)
			if e != nil || string(b) != want {
				t.Fatalf("%s: %q %v", p, b, e)
			}
		}
		rolledBack := false
		err := replaceBinary(path, []byte("new"), func() error {
			check(path, "new")
			check(path+".previous", "old")
			if fail {
				return errors.New("unhealthy")
			}
			return nil
		}, func() error { rolledBack = true; check(path, "old"); return nil })
		if (err != nil) != fail || rolledBack != fail {
			t.Fatal(err, rolledBack)
		}
	}
}
func TestGitHubDownload(t *testing.T) {
	if os.Getenv("LANHIBP_GITHUB_TEST") != "1" {
		t.Skip()
	}
	src := releaseSource(fetchGitHub)
	r, err := src.latest()
	if err != nil {
		t.Fatal(err)
	}
	t.Log(r)
	for _, arch := range []string{"amd64", "arm64"} {
		b, e := src.binary(r, arch)
		if e != nil {
			t.Fatal(e)
		}
		t.Log(arch, len(b))
	}
}

func TestCheckUpgradeMetadataOnly(t *testing.T) {
	sha := strings.Repeat("a", 40)
	for _, tc := range []struct{ remote, message string }{
		{"999.0.0", "Upgrade available:"}, {version, "No newer version"}, {"1.0.0", "No newer version"}, {"invalid", ""},
	} {
		t.Run(tc.remote, func(t *testing.T) {
			var out strings.Builder
			src := releaseSource(func(path string, limit int64) ([]byte, error) {
				switch path {
				case "/commits/main":
					return []byte(`{"sha":"` + sha + `"}`), nil
				case "/contents/dist/VERSION_HISTORY.md?ref=" + sha:
					return []byte("## " + tc.remote + " — example"), nil
				default:
					t.Fatalf("unexpected download %s", path)
					return nil, nil
				}
			})
			err := src.checkUpgrade(&out)
			if tc.message == "" {
				if err == nil || out.Len() != 0 {
					t.Fatal("bad release accepted")
				}
				return
			}
			if err != nil || !strings.Contains(out.String(), tc.message) || !strings.Contains(out.String(), version) || !strings.Contains(out.String(), tc.remote) {
				t.Fatal(err, out.String())
			}
		})
	}
}

func TestCheckUpgradeRejectsOtherCommands(t *testing.T) {
	for _, other := range []string{"--upgrade", "--update", "--status", "--version"} {
		var out strings.Builder
		if err := start([]string{other, "--check-upgrade"}, &out); err == nil || !strings.Contains(err.Error(), "use --check-upgrade alone") {
			t.Fatal(other, err)
		}
	}
}
