package updater

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/agent-chat/agent-chat/internal/installer"
)

const restartCommand = "__update-restart"

// RestartCommand is matched by main to run the detached restart helper.
const RestartCommand = restartCommand

const startTimeout = 45 * time.Second

// keepVersions retains the active build, the previous build, and one earlier build.
const keepVersions = 3

// RunRestart waits for the old Hub to exit, starts the new build, verifies /healthz,
// and rolls back to the previous build if startup fails.
func RunRestart(args []string) error {
	fs := flag.NewFlagSet(restartCommand, flag.ContinueOnError)
	pid := fs.Int("pid", 0, "")
	addr := fs.String("addr", "", "")
	root := fs.String("root", "", "")
	from := fs.String("from", "", "")
	to := fs.String("to", "", "")
	previous := fs.String("previous", "", "")
	result := fs.String("result", "", "")
	console := fs.Bool("console", false, "")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *pid <= 0 || *addr == "" || *root == "" || *result == "" || !hex64(*from) || !hex64(*to) {
		return errors.New("incomplete restart request")
	}
	serve := fs.Args()
	record := func(status string, err error) error {
		r := Result{
			Status:     status,
			From:       *from,
			To:         *to,
			FinishedAt: time.Now().UTC().Format(time.RFC3339Nano),
		}
		if err != nil {
			r.Error = err.Error()
		}
		b, _ := json.Marshal(r)
		tmp := *result + ".tmp"
		if werr := os.WriteFile(tmp, b, 0o600); werr != nil {
			return werr
		}
		return os.Rename(tmp, *result)
	}

	waitExit(*pid, 30*time.Second)
	if err := waitPortFree(*addr, 15*time.Second); err != nil {
		return record("failed", err)
	}
	startErr := launch(*root, *to, *addr, serve, *console)
	if startErr == nil {
		prune(*root, *to, *from)
		return record("updated", nil)
	}
	if err := installer.Restore(*from, *previous); err != nil {
		return record("failed", errors.Join(startErr, fmt.Errorf("select the previous build: %w", err)))
	}
	if err := waitPortFree(*addr, 15*time.Second); err != nil {
		return record("failed", errors.Join(startErr, err))
	}
	if err := launch(*root, *from, *addr, serve, *console); err != nil {
		return record("failed", errors.Join(startErr, fmt.Errorf("restart the previous build: %w", err)))
	}
	return record("rolled_back", startErr)
}

func prune(root string, keep ...string) {
	dir := filepath.Join(root, "versions")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type version struct {
		name string
		mod  time.Time
	}
	var older []version
	for _, e := range entries {
		if rest, ok := strings.CutPrefix(e.Name(), ".remove-"); ok && e.IsDir() && hex64(rest) {
			_ = os.RemoveAll(filepath.Join(dir, e.Name()))
			continue
		}
		if !e.IsDir() || !hex64(e.Name()) || slices.Contains(keep, e.Name()) {
			continue
		}
		if info, err := e.Info(); err == nil {
			older = append(older, version{e.Name(), info.ModTime()})
		}
	}
	slices.SortFunc(older, func(a, b version) int { return b.mod.Compare(a.mod) })
	for i, v := range older {
		if i < keepVersions-len(keep) {
			continue
		}
		program, err := installer.VersionProgram(root, v.name)
		if err != nil {
			continue
		}
		if err := os.Remove(program); err != nil && !os.IsNotExist(err) {
			// Locked running MCP bridges keep their folder until a later update.
			continue
		}
		trash := filepath.Join(dir, ".remove-"+v.name)
		if os.Rename(filepath.Join(dir, v.name), trash) == nil {
			_ = os.RemoveAll(trash)
		}
	}
}

func waitPortFree(addr string, limit time.Duration) error {
	deadline := time.Now().Add(limit)
	for {
		ln, err := net.Listen("tcp", addr)
		if err == nil {
			return ln.Close()
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%s is still in use", addr)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func launch(root, id, addr string, serve []string, console bool) error {
	exe, err := installer.VersionProgram(root, id)
	if err != nil {
		return err
	}
	return startAndCheck(exe, serve, console, func(client *http.Client, pid int) bool {
		return healthy(client, addr, id, pid)
	})
}

func startAndCheck(exe string, serve []string, console bool, check func(*http.Client, int) bool) error {
	cmd := exec.Command(exe, serve...)
	cmd.Dir = filepath.Dir(exe)
	cmd.SysProcAttr = server(console)
	cmd, err := startDetached(cmd)
	if err != nil {
		return err
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	client := &http.Client{Timeout: 2 * time.Second}
	deadline := time.After(startTimeout)
	tick := time.NewTicker(300 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case err := <-exited:
			if err == nil {
				err = errors.New("exit status 0")
			}
			return fmt.Errorf("the new build stopped during startup: %w", err)
		case <-deadline:
			_ = cmd.Process.Kill()
			return fmt.Errorf("the new build did not answer within %s", startTimeout)
		case <-tick.C:
			if check(client, cmd.Process.Pid) {
				return nil
			}
		}
	}
}

func healthy(client *http.Client, addr, id string, pid int) bool {
	res, err := client.Get("http://" + addr + "/healthz")
	if err != nil {
		return false
	}
	defer res.Body.Close()
	var h struct {
		PID     int    `json:"pid"`
		Status  string `json:"status"`
		BuildID string `json:"build_id"`
	}
	return res.StatusCode == http.StatusOK &&
		json.NewDecoder(res.Body).Decode(&h) == nil &&
		h.PID == pid &&
		h.Status == "ok" &&
		h.BuildID == id
}
