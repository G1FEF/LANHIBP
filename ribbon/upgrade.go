package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"debug/elf"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const githubRepo = "https://api.github.com/repos/G1FEF/LANHIBP"
const installedPath = "/usr/local/bin/lanhibp"

var upstreamClient = &http.Client{
	Timeout:       90 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func fetchGitHub(path string, limit int64) ([]byte, error) {
	req, err := http.NewRequest(http.MethodGet, githubRepo+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "LANHIBP/"+version)
	if strings.HasPrefix(path, "/contents/") {
		req.Header.Set("Accept", "application/vnd.github.raw+json")
	}
	resp, err := upstreamClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GitHub %s: %s", path, resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if len(b) == 0 || int64(len(b)) > limit {
		return nil, fmt.Errorf("invalid response size for %s", path)
	}
	return b, nil
}

type releaseSource func(string, int64) ([]byte, error)
type release struct{ commit, number string }

func (r release) path(name string) string { return "/contents/dist/" + name + "?ref=" + r.commit }

func (src releaseSource) latest() (release, error) {
	var r release
	b, err := src("/commits/main", 2<<20)
	if err != nil {
		return r, err
	}
	var head struct {
		SHA string `json:"sha"`
	}
	if json.Unmarshal(b, &head) != nil || !regexp.MustCompile("^[a-f0-9]{40}$").MatchString(head.SHA) {
		return r, errors.New("invalid GitHub commit response")
	}
	r.commit = head.SHA
	history, err := src(r.path("VERSION_HISTORY.md"), 1<<20)
	if err != nil {
		return r, err
	}
	parts := regexp.MustCompile(`(?m)^## ([^ ]+) `).FindSubmatch(history)
	if parts == nil {
		return r, errors.New("missing release version")
	}
	r.number = string(parts[1])
	return r, nil
}

func numbers(v string) ([]int, error) {
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return nil, errors.New("expected major.minor.bugfixes")
	}
	var result []int
	for _, s := range parts {
		n, err := strconv.ParseUint(s, 10, 31)
		if err != nil || strconv.FormatUint(n, 10) != s {
			return nil, errors.New("invalid release number")
		}
		result = append(result, int(n))
	}
	return result, nil
}

func (src releaseSource) binary(r release, arch string) ([]byte, error) {
	machine, ok := map[string]elf.Machine{"amd64": elf.EM_X86_64, "arm64": elf.EM_AARCH64}[arch]
	if !ok {
		return nil, fmt.Errorf("unsupported architecture %s", arch)
	}
	name := "lanhibp-linux-" + arch
	sums, err := src(r.path("SHA256SUMS"), 128<<10)
	if err != nil {
		return nil, err
	}
	var want string
	for _, line := range strings.Split(string(sums), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && fields[1] == name {
			if want != "" {
				return nil, errors.New("duplicate binary checksum")
			}
			want = fields[0]
		}
	}
	if len(want) != 64 {
		return nil, errors.New("missing binary checksum")
	}
	b, err := src(r.path(name), 64<<20)
	if err != nil {
		return nil, err
	}
	if fmt.Sprintf("%x", sha256.Sum256(b)) != want {
		return nil, errors.New("downloaded executable failed SHA-256 verification")
	}
	f, err := elf.NewFile(bytes.NewReader(b))
	if err != nil || f.Machine != machine || f.Class != elf.ELFCLASS64 || f.Type != elf.ET_EXEC {
		return nil, errors.New("unexpected executable format or architecture")
	}
	return b, nil
}

func (src releaseSource) newer(out io.Writer) (release, bool, error) {
	latest, err := src.latest()
	if err != nil {
		return release{}, false, err
	}
	next, err := numbers(latest.number)
	if err != nil {
		return release{}, false, err
	}
	current, err := numbers(version)
	if err != nil {
		return release{}, false, err
	}
	if slices.Compare(next, current) <= 0 {
		_, err = fmt.Fprintf(out, "lanhibp %s installed. No newer version on GitHub (%s).\n", version, latest.number)
		return latest, false, err
	}
	return latest, true, nil
}

func (src releaseSource) checkUpgrade(out io.Writer) error {
	latest, available, err := src.newer(out)
	if err != nil || !available {
		return err
	}
	_, err = fmt.Fprintf(out, "Upgrade available: lanhibp %s installed, %s on GitHub.\n", version, latest.number)
	return err
}

func upgradeService(dir string, out io.Writer) error {
	src := releaseSource(fetchGitHub)
	latest, available, err := src.newer(out)
	if err != nil || !available {
		return err
	}
	fmt.Fprintf(out, "Upgrading lanhibp %s to %s from G1FEF/LANHIBP at %s\n", version, latest.number, latest.commit)
	if runtime.GOOS != "linux" || os.Geteuid() != 0 {
		return errors.New("run sudo /usr/local/bin/lanhibp --upgrade on the Debian VM")
	}
	lock, err := os.Open("/usr/local/bin")
	if err != nil {
		return err
	}
	defer lock.Close()
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return fmt.Errorf("cannot lock installation directory: %w", err)
	}
	installed, err := os.Lstat(installedPath)
	if err != nil {
		return err
	}
	self, err := os.Stat("/proc/self/exe")
	if err != nil || !installed.Mode().IsRegular() || !os.SameFile(installed, self) {
		return errors.New("run the installed /usr/local/bin/lanhibp executable")
	}
	b, err := src.binary(latest, runtime.GOARCH)
	if err != nil {
		return err
	}
	fmt.Fprintln(out, "Verified download. Installing and restarting lanhibp.service...")
	if err = replaceBinary(installedPath, b, func() error { return restartService(dir, latest.number) }, func() error { return restartService(dir, version) }); err != nil {
		return err
	}
	fmt.Fprintf(out, "lanhibp %s is running. Backup: %s.previous\n", latest.number, installedPath)
	return nil
}

func replaceBinary(path string, data []byte, restart, rollback func() error) error {
	// Both renames stay on the installation filesystem. Keep the last known
	// executable until the replacement has passed its startup check.
	stage, err := os.MkdirTemp(filepath.Dir(path), ".lanhibp-upgrade-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	candidate := filepath.Join(stage, "new")
	previous := filepath.Join(stage, "old")
	backup := path + ".previous"
	if err = save(candidate, data); err != nil {
		return err
	}
	if err = os.Chmod(candidate, 0755); err != nil {
		return err
	}
	if err = os.Link(path, previous); err != nil {
		return err
	}
	if err = os.Rename(previous, backup); err != nil {
		return err
	}
	if err = os.Rename(candidate, path); err != nil {
		return err
	}
	if err = restart(); err == nil {
		return nil
	}
	if restore := os.Rename(backup, path); restore != nil {
		return fmt.Errorf("upgrade failed (%v), restore %s manually: %w", err, backup, restore)
	}
	if restore := rollback(); restore != nil {
		return fmt.Errorf("upgrade failed (%v), previous binary restored but restart failed: %w", err, restore)
	}
	return fmt.Errorf("upgrade failed (%w); previous version restored and restarted", err)
}

func restartService(dir, want string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/systemctl", "restart", "lanhibp.service")
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C"}
	if b, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("systemctl restart: %w %s", err, b)
	}
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(500 * time.Millisecond) {
		s, err := liveStatus(dir)
		if err == nil && s.Version == want {
			return nil
		}
	}
	return fmt.Errorf("no live status from version %s within 30 seconds", want)
}
