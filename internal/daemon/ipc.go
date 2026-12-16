package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/FinleyGe/delta-mux/internal/delta"
	"github.com/FinleyGe/delta-mux/internal/store"
)

// IPCClient talks to the local delta-mux mount daemon over its Unix domain socket.
type IPCClient struct {
	SocketPath string
	HTTP       *http.Client
}

// NewIPCClient creates an IPCClient bound to the given Unix socket path.
func NewIPCClient(socketPath string) *IPCClient {
	dialer := &net.Dialer{Timeout: 2 * time.Second}
	tr := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, "unix", socketPath)
		},
	}
	return &IPCClient{
		SocketPath: socketPath,
		HTTP: &http.Client{
			Transport: tr,
			// Per-request timeouts are controlled via each request's ctx so long multi-repo mounts are not cut off at 60s.
			Timeout: 0,
		},
	}
}

// EnsureDaemon ensures a current-version background daemon is running for dataDir.
// Stale daemons with an outdated api_version are replaced cleanly under flock.
func EnsureDaemon(ctx context.Context, dataDir, binPath string) (*IPCClient, error) {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, fmt.Errorf("create data dir: %w", err)
	}
	sockPath := store.SocketPath(dataDir)
	client := NewIPCClient(sockPath)
	if hr, ok := client.Health(ctx); ok && hr.APIVersion == DaemonAPIVersion {
		return client, nil
	}

	lockFile, err := os.OpenFile(store.LockPath(dataDir), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open daemon lock: %w", err)
	}
	defer lockFile.Close()
	if err := syscall.Flock(int(lockFile.Fd()), syscall.LOCK_EX); err != nil {
		return nil, fmt.Errorf("acquire daemon lock: %w", err)
	}
	defer func() { _ = syscall.Flock(int(lockFile.Fd()), syscall.LOCK_UN) }()

	// Re-check under lock.
	if hr, ok := client.Health(ctx); ok {
		if hr.APIVersion == DaemonAPIVersion {
			return client, nil
		}
		stopStaleDaemon(ctx, hr.PID)
	} else if pid := ReadPIDFile(store.PIDPath(dataDir)); pid > 0 && IsPIDAlive(pid) {
		stopStaleDaemon(ctx, pid)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	if strings.TrimSpace(binPath) == "" {
		exe, err := os.Executable()
		if err != nil {
			return nil, fmt.Errorf("resolve executable: %w", err)
		}
		binPath = exe
	}

	logFile, err := os.OpenFile(store.LogPath(dataDir), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, fmt.Errorf("open daemon log: %w", err)
	}
	defer logFile.Close()

	cmd := exec.Command(binPath, "daemon")
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.Env = append(normalizeDaemonEnv(delta.CleanEnv(os.Environ())), "DELTA_MUX_DATA_DIR="+dataDir)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("spawn daemon %q: %w", binPath, err)
	}
	_ = cmd.Process.Release()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if hr, ok := client.Health(ctx); ok && hr.APIVersion == DaemonAPIVersion {
			return client, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(80 * time.Millisecond):
		}
	}
	return nil, fmt.Errorf("daemon did not become healthy within 5s (see %s)", store.LogPath(dataDir))
}

const staleDaemonStopTimeout = 12 * time.Second

func stopStaleDaemon(ctx context.Context, pid int) {
	if pid <= 0 || pid == os.Getpid() {
		return
	}
	_ = syscall.Kill(pid, syscall.SIGTERM)
	deadline := time.Now().Add(staleDaemonStopTimeout)
	for time.Now().Before(deadline) {
		if !IsPIDAlive(pid) {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(50 * time.Millisecond):
		}
	}
	if IsPIDAlive(pid) {
		_ = syscall.Kill(pid, syscall.SIGKILL)
		killDeadline := time.Now().Add(500 * time.Millisecond)
		for time.Now().Before(killDeadline) && IsPIDAlive(pid) {
			time.Sleep(25 * time.Millisecond)
		}
	}
}

// Health queries GET /health on the daemon Unix socket.
func (c *IPCClient) Health(ctx context.Context) (HealthResponse, bool) {
	hc := &http.Client{
		Transport: c.HTTP.Transport,
		Timeout:   600 * time.Millisecond,
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://unix/health", nil)
	if err != nil {
		return HealthResponse{}, false
	}
	resp, err := hc.Do(req)
	if err != nil {
		return HealthResponse{}, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return HealthResponse{}, false
	}
	var hr HealthResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(&hr); err != nil {
		return HealthResponse{}, false
	}
	return hr, hr.OK
}

// GetJSON performs GET on path and decodes JSON into out.
func (c *IPCClient) GetJSON(ctx context.Context, path string, out any) error {
	return c.doJSON(ctx, http.MethodGet, path, nil, out)
}

// PostJSON performs POST on path with reqBody and decodes JSON into out.
func (c *IPCClient) PostJSON(ctx context.Context, path string, reqBody any, out any) error {
	return c.doJSON(ctx, http.MethodPost, path, reqBody, out)
}

// DeleteJSON performs DELETE on path with reqBody and decodes JSON into out.
func (c *IPCClient) DeleteJSON(ctx context.Context, path string, reqBody any, out any) error {
	return c.doJSON(ctx, http.MethodDelete, path, reqBody, out)
}

func (c *IPCClient) doJSON(ctx context.Context, method, path string, reqBody any, out any) error {
	var bodyReader io.Reader
	if reqBody != nil {
		b, err := json.Marshal(reqBody)
		if err != nil {
			return err
		}
		bodyReader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://unix"+path, bodyReader)
	if err != nil {
		return err
	}
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 16*1024*1024))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var errPayload struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(raw, &errPayload) == nil && errPayload.Error != "" {
			return errors.New(errPayload.Error)
		}
		return fmt.Errorf("daemon %s %s returned HTTP %d: %s", method, path, resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	if out != nil && len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("decode %s response: %w", path, err)
		}
	}
	return nil
}

// IsPIDAlive checks whether pid exists on this host.
func IsPIDAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// ReadPIDFile reads an integer PID from path, returning 0 on any error.
func ReadPIDFile(path string) int {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		return 0
	}
	return pid
}

func writePIDFile(path string, pid int) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(strconv.Itoa(pid)+"\n"), 0o644)
}

// normalizeDaemonEnv ensures a persistent background daemon does not inherit a short-lived
// per-command TMPDIR (e.g. from sandboxed/agent terminals), which on macOS breaks Zellij's
// socket lookup under $TMPDIR/zellij-<uid>/.
func normalizeDaemonEnv(environ []string) []string {
	if runtime.GOOS != "darwin" {
		return environ
	}
	out, err := exec.Command("getconf", "DARWIN_USER_TEMP_DIR").Output()
	if err != nil {
		return environ
	}
	sysTmp := strings.TrimSpace(string(out))
	if sysTmp == "" {
		return environ
	}
	sysClean := filepath.Clean(sysTmp)

	var curTmp string
	for _, kv := range environ {
		if strings.HasPrefix(kv, "TMPDIR=") {
			curTmp = strings.TrimPrefix(kv, "TMPDIR=")
			break
		}
	}
	needFix := curTmp == ""
	if !needFix {
		curClean := filepath.Clean(curTmp)
		if _, err := os.Stat(curClean); err != nil {
			needFix = true
		} else if curClean != sysClean && strings.HasPrefix(curClean, sysClean+string(filepath.Separator)) {
			needFix = true
		}
	}
	if !needFix {
		return environ
	}
	res := make([]string, 0, len(environ)+3)
	for _, kv := range environ {
		if strings.HasPrefix(kv, "TMPDIR=") || strings.HasPrefix(kv, "TMP=") || strings.HasPrefix(kv, "TEMP=") {
			continue
		}
		res = append(res, kv)
	}
	return append(res, "TMPDIR="+sysTmp, "TMP="+sysTmp, "TEMP="+sysTmp)
}
