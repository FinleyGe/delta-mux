package delta

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"
)

// MountProcess supervises a foreground `delta --json thread mount --owner <owner>` process.
type MountProcess struct {
	cmd      *exec.Cmd
	done     chan error
	ready    MountedThread
	raw      string
	mu       sync.Mutex
	closed   bool
	stopOnce sync.Once
}

// ReadyInfo returns the parsed MountedThread payload emitted on startup.
func (m *MountProcess) ReadyInfo() MountedThread {
	return m.ready
}

// PrimaryWorktreeDir returns the primary mounted checkout path.
func (m *MountProcess) PrimaryWorktreeDir() string {
	return m.ready.PrimaryWorktreeDir()
}

// Done returns a channel that receives the process exit error and closes when exited.
func (m *MountProcess) Done() <-chan error {
	return m.done
}

// PID returns the OS process ID, or 0 if unavailable.
func (m *MountProcess) PID() int {
	if m == nil || m.cmd == nil || m.cmd.Process == nil {
		return 0
	}
	return m.cmd.Process.Pid
}

// StartThreadMount starts `delta --json thread mount <thread> --owner <owner> [--join]`
// and blocks until the initial `"operation":"mounted"` JSON line is received.
func (c *Client) StartThreadMount(ctx context.Context, threadID, owner string, join bool) (*MountProcess, error) {
	args := []string{"--json", "thread", "mount", threadID, "--owner", owner}
	if join {
		args = append(args, "--join")
	}
	cmd := exec.Command(c.BinPath, args...)
	cmd.Env = c.effectiveEnv()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("mount stdout pipe: %w", err)
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr

	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start delta thread mount: %w", err)
	}

	mp := &MountProcess{
		cmd:  cmd,
		done: make(chan error, 1),
	}

	readyCh := make(chan error, 1)
	go func() {
		reader := bufio.NewReaderSize(stdout, 64*1024)
		line, readErr := reader.ReadString('\n')
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			if ce := extractEnvelopeError([]byte(trimmed)); ce != nil {
				readyCh <- ce
			} else {
				var mounted MountedThread
				if uErr := json.Unmarshal([]byte(trimmed), &mounted); uErr != nil {
					readyCh <- fmt.Errorf("decode thread mount ready line %q: %w", trimmed, uErr)
				} else if mounted.Operation != "mounted" || mounted.ThreadID == "" || mounted.Owner != owner || mounted.Directory == "" {
					readyCh <- fmt.Errorf("unexpected thread mount payload: %s", trimmed)
				} else {
					mp.ready = mounted
					mp.raw = trimmed
					readyCh <- nil
				}
			}
		} else if readErr != nil {
			msg := strings.TrimSpace(stderr.String())
			if msg == "" {
				msg = readErr.Error()
			}
			readyCh <- &CommandError{
				Code:    "process_failed",
				Message: fmt.Sprintf("delta thread mount exited before ready: %s", msg),
			}
		} else {
			readyCh <- fmt.Errorf("delta thread mount closed stdout without ready line")
		}

		// Drain remaining stdout until the mount process exits.
		for {
			if _, err := reader.ReadString('\n'); err != nil {
				break
			}
		}
		waitErr := cmd.Wait()
		mp.mu.Lock()
		mp.closed = true
		mp.mu.Unlock()
		mp.done <- waitErr
		close(mp.done)
	}()

	select {
	case err := <-readyCh:
		if err != nil {
			_ = mp.Stop(2 * time.Second)
			return nil, err
		}
		return mp, nil
	case <-ctx.Done():
		_ = mp.Stop(2 * time.Second)
		return nil, fmt.Errorf("timed out waiting for delta thread mount ready: %w", ctx.Err())
	}
}

// Stop sends SIGTERM so Delta can upload pending local edits before unmounting checkouts.
func (m *MountProcess) Stop(gracePeriod time.Duration) error {
	if m == nil {
		return nil
	}
	var stopErr error
	m.stopOnce.Do(func() {
		if m.cmd == nil || m.cmd.Process == nil {
			return
		}
		m.mu.Lock()
		closed := m.closed
		m.mu.Unlock()
		if closed {
			return
		}
		_ = m.cmd.Process.Signal(syscall.SIGTERM)
		if gracePeriod <= 0 {
			gracePeriod = 10 * time.Second
		}
		select {
		case err, ok := <-m.done:
			if ok {
				stopErr = err
			}
		case <-time.After(gracePeriod):
			_ = m.cmd.Process.Kill()
			if err, ok := <-m.done; ok {
				stopErr = err
			}
		}
	})
	return stopErr
}
