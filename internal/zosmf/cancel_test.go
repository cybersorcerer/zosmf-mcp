package zosmf

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// cancelDuring runs call and cancels its context once a request has reached
// the server, which answers after delay.
func cancelDuring(t *testing.T, delay time.Duration, header http.Header, call func(context.Context, *Client) error) (time.Duration, error) {
	t.Helper()
	arrived := make(chan struct{}, 1)
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		arrived <- struct{}{}
		select {
		case <-time.After(delay):
		case <-r.Context().Done():
			return
		}
		for k, v := range header {
			w.Header()[k] = v
		}
		_, _ = w.Write([]byte(`{}`))
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { <-arrived; cancel() }()
	start := time.Now()
	err := call(ctx, c)
	return time.Since(start), err
}

func TestCancelEndsARead(t *testing.T) {
	elapsed, err := cancelDuring(t, 3*time.Second, nil, func(ctx context.Context, c *Client) error {
		_, err := c.ReadDataset(ctx, "SYS1.PARMLIB(IEASYS00)", "")
		return err
	})
	if !errors.Is(err, context.Canceled) || elapsed > time.Second {
		t.Errorf("err = %v after %s, want context.Canceled at once", err, elapsed)
	}
}

// Aborting a change halfway leaves it in an unknown state, or loses the job
// ID or the lock reference that only the response carries.
func TestCancelLetsAChangeInFlightFinish(t *testing.T) {
	ref := http.Header{"X-Ibm-Session-Ref": {"REF"}}
	for name, call := range map[string]func(context.Context, *Client) error{
		"write": func(ctx context.Context, c *Client) error {
			return c.WriteDataset(ctx, "A.B", "data", "", "", false)
		},
		"submit": func(ctx context.Context, c *Client) error { _, err := c.SubmitJobJCL(ctx, "//J JOB"); return err },
		"delete": func(ctx context.Context, c *Client) error { return c.DeleteDataset(ctx, "A.B") },
		"obtain ENQ": func(ctx context.Context, c *Client) error {
			_, _, err := c.AcquireDatasetEnq(ctx, "A.B", "exclusive", "")
			return err
		},
		"release ENQ": func(ctx context.Context, c *Client) error { return c.ReleaseDatasetEnq(ctx, "A.B", "REF") },
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := cancelDuring(t, 100*time.Millisecond, ref, call); err != nil {
				t.Errorf("the request was aborted: %v", err)
			}
		})
	}
}

func TestCancelledContextSendsNoChange(t *testing.T) {
	var requests atomic.Int32
	c := testClient(t, func(http.ResponseWriter, *http.Request) { requests.Add(1) })
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := c.DeleteDataset(ctx, "A.B")

	if !errors.Is(err, context.Canceled) || requests.Load() != 0 {
		t.Errorf("err = %v, requests = %d, want context.Canceled and none", err, requests.Load())
	}
}

// A TSO command can run for minutes. Cancelling has to stop waiting and still
// remove the address space.
func TestCancelStopsATSOCommandAndItsAddressSpace(t *testing.T) {
	fastTSOPolling(t, 3*time.Second)
	f := &fakeTSO{
		start: map[string]any{"servletKey": "KEY1", "tsoData": []any{tsoMsg("LOGON")}},
		polls: [][]map[string]any{{tsoMsg("READY"), tsoPrompt()}}, // the command itself never ends
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	start := time.Now()
	_, err := testClient(t, f.handler(t)).RunTSOCommand(ctx, "SLOW", TSOAddressSpace{Account: "ACCT#"})

	if err == nil || time.Since(start) > time.Second {
		t.Errorf("err = %v after %s, want an early error", err, time.Since(start))
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.putBody == "" || !f.deleted {
		t.Errorf("command sent = %v, address space removed = %v, want both", f.putBody != "", f.deleted)
	}
}

func TestCancelStopsCSIPolling(t *testing.T) {
	var c *Client
	c = testClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusAccepted)
		_, _ = fmt.Fprintf(w, `{"statusurl":%q}`, c.baseURL+"/status")
	})
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	start := time.Now()
	_, err := c.QueryCSI(ctx, CSIQueryRequest{CSIDataset: "A.CSI"})

	if err == nil || time.Since(start) > time.Second {
		t.Errorf("err = %v after %s, want an early error", err, time.Since(start))
	}
}

// remoteSSH puts a fake ssh on PATH that behaves like sshd without a tty: the
// command gets its own process group and outlives the client.
func remoteSSH(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	script := `#!/bin/sh
for a; do :; done
perl -e 'setpgrp(0,0); exec "/bin/sh", "-c", $ARGV[0]' "$a" &
wait $!
`
	if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// startScript runs a script with a child process and returns the child's PID.
func startScript(t *testing.T, ctx context.Context, timeout int) (childPID int, done <-chan error) {
	t.Helper()
	remoteSSH(t)
	pidFile := filepath.Join(t.TempDir(), "pid")
	ch := make(chan error, 1)
	go func() {
		_, err := RunSSHDetailed(ctx, testSSHSystem(), "sh -c 'sleep 30 & echo $! > "+pidFile+"; wait'", timeout)
		ch <- err
	}()
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if b, _ := os.ReadFile(pidFile); strings.HasSuffix(string(b), "\n") {
			_, _ = fmt.Sscan(string(b), &childPID)
			t.Cleanup(func() { _ = signalPID(childPID, os.Kill) })
			return childPID, ch
		}
	}
	t.Fatal("the script did not start")
	return 0, nil
}

func signalPID(pid int, sig os.Signal) error {
	p, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	return p.Signal(sig)
}

func alive(pid int) bool { return signalPID(pid, syscall.Signal(0)) == nil }

func aliveAfter(pid int, d time.Duration) bool {
	for deadline := time.Now().Add(d); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if !alive(pid) {
			return false
		}
	}
	return alive(pid)
}

func TestCancelEndsTheRemoteCommandAndItsChildren(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	child, done := startScript(t, ctx, 20)

	cancel()

	err := <-done
	if err == nil || !strings.Contains(err.Error(), "cancelled") {
		t.Errorf("err = %v, want it to say cancelled", err)
	}
	if aliveAfter(child, 2*time.Second) {
		t.Error("the script's child is still running")
	}
}

// A timeout may hit a script in the middle of a change, so it keeps running.
func TestTimeoutLeavesTheRemoteCommandRunning(t *testing.T) {
	child, done := startScript(t, context.Background(), 1)

	if err := <-done; !errors.Is(err, ErrSSHTimeout) {
		t.Errorf("err = %v, want ErrSSHTimeout", err)
	}
	if !aliveAfter(child, 200*time.Millisecond) {
		t.Error("the timeout ended the script")
	}
}

func TestProcessIDReportStaysOutOfStderr(t *testing.T) {
	remoteSSH(t)

	res, err := RunSSHDetailed(context.Background(), testSSHSystem(), "echo out; echo err >&2; exit 3", 5)

	if err != nil || res != (SSHResult{Stdout: "out", Stderr: "err", ExitCode: 3}) {
		t.Errorf("result = %+v, err = %v", res, err)
	}
}

// With ControlPersist, ssh leaves a master process behind that keeps the
// pipes open. The command itself has succeeded by then.
func TestLingeringSSHChildDoesNotFailTheCommand(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte("#!/bin/sh\nsleep 6 &\necho ok\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	start := time.Now()
	res, err := RunSSHDetailed(context.Background(), testSSHSystem(), "echo", 20)

	if err != nil || res.Stdout != "ok" || time.Since(start) > 5*time.Second {
		t.Errorf("result = %+v, err = %v after %s", res, err, time.Since(start))
	}
}

// z/OSMF holds the PUT that carries a TSO command until there is output. The
// address space is removed after a cancellation, so waiting has no purpose.
func TestCancelEndsATSOCommandThatZOSMFHolds(t *testing.T) {
	var deleted atomic.Bool
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost:
			_, _ = w.Write([]byte(`{"servletKey":"KEY1","tsoData":[{"TSO MESSAGE":{"DATA":"READY"}},{"TSO PROMPT":{}}]}`))
		case http.MethodPut:
			_, _ = io.Copy(io.Discard, r.Body) // the server notices a disconnect only after reading the body
			cancel()
			select {
			case <-r.Context().Done():
			case <-time.After(3 * time.Second):
			}
		case http.MethodDelete:
			deleted.Store(true)
		}
	})

	start := time.Now()
	_, err := c.RunTSOCommand(ctx, "SLOW", TSOAddressSpace{Account: "ACCT#"})

	if !errors.Is(err, context.Canceled) || time.Since(start) > time.Second {
		t.Errorf("err = %v after %s, want context.Canceled at once", err, time.Since(start))
	}
	if !deleted.Load() {
		t.Error("the address space was not removed")
	}
}
