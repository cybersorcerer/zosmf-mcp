package zosmf

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/cybersorcerer/zosmf-mcp/internal/config"
)

type SSHClientRegistry struct {
	systems map[string]config.SSHSystemConfig
}

func NewSSHClientRegistry(systems []config.SSHSystemConfig) *SSHClientRegistry {
	m := make(map[string]config.SSHSystemConfig, len(systems))
	for _, s := range systems {
		m[strings.ToUpper(s.Name)] = s
	}
	return &SSHClientRegistry{systems: m}
}

func (r *SSHClientRegistry) Get(name string) (config.SSHSystemConfig, error) {
	cfg, ok := r.systems[strings.ToUpper(name)]
	if !ok {
		return config.SSHSystemConfig{}, fmt.Errorf("SSH system not found: %s", name)
	}
	return cfg, nil
}

// SystemNames returns the configured SSH system names in sorted order.
func (r *SSHClientRegistry) SystemNames() []string {
	names := make([]string, 0, len(r.systems))
	for name := range r.systems {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// sshBaseArgs builds the ssh options shared by RunSSH and RunSSHDetailed.
// The target and the remote command are appended by the caller.
func sshBaseArgs(cfg config.SSHSystemConfig) []string {
	args := []string{
		"-p", fmt.Sprintf("%d", cfg.Port),
		"-o", "BatchMode=yes",
		"-o", "StrictHostKeyChecking=accept-new",
	}
	if cfg.KeyFile != "" {
		args = append(args, "-i", cfg.KeyFile)
	}
	if cfg.ProxyJump != nil && cfg.ProxyJump.Active() {
		// -J spawns a child ssh that inherits none of the options above. On a
		// host without a default identity — a container — the jump hop then
		// falls back to password auth. ProxyCommand carries them explicitly.
		jump := []string{"ssh", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=accept-new"}
		if cfg.KeyFile != "" {
			jump = append(jump, "-i", ShellQuote(cfg.KeyFile))
		}
		jump = append(jump, "-W", "%h:%p", ShellQuote(cfg.ProxyJump.Host))
		args = append(args, "-o", "ProxyCommand="+strings.Join(jump, " "))
	}
	return args
}

func RunSSH(ctx context.Context, cfg config.SSHSystemConfig, command string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	args := sshBaseArgs(cfg)

	remoteCmd := command
	if len(cfg.Environment) > 0 {
		var exports []string
		for k, v := range cfg.Environment {
			exports = append(exports, fmt.Sprintf("export %s=%s", k, ShellQuote(v)))
		}
		remoteCmd = strings.Join(exports, " && ") + " && " + command
	}

	args = append(args, fmt.Sprintf("%s@%s", cfg.Username, cfg.Host), remoteCmd)

	cmd := exec.CommandContext(ctx, "ssh", args...)
	// As in RunSSHDetailed: a child of ssh may keep the pipes open.
	cmd.WaitDelay = 2 * time.Second
	out, err := cmd.Output()
	if errors.Is(err, exec.ErrWaitDelay) {
		err = nil // ssh itself succeeded
	}
	if err != nil {
		var stderr string
		if exitErr, ok := err.(*exec.ExitError); ok {
			stderr = strings.TrimSpace(string(exitErr.Stderr))
			if exitErr.ExitCode() == 127 {
				return "", fmt.Errorf("ZOAU command not found — is ZOAU >= 1.3.x installed and in PATH?")
			}
		}
		if stderr != "" {
			return "", fmt.Errorf("SSH command failed: %s", stderr)
		}
		return "", fmt.Errorf("SSH command failed: %w", err)
	}
	return strings.TrimRight(string(out), "\n"), nil
}

// SSHResult holds the full output of an SSH command execution.
type SSHResult struct {
	Stdout   string `json:"stdout"`
	Stderr   string `json:"stderr"`
	ExitCode int    `json:"exit_code"`
}

// SSHExitConnectionFailed is the exit code ssh uses for its own errors, such
// as a refused connection or a failed login.
const SSHExitConnectionFailed = 255

// ErrSSHTimeout is returned together with the output received so far.
var ErrSSHTimeout = errors.New("no result within the timeout")

// reportPID makes the remote side print the process ID of its login shell on
// stderr before the command runs. sshd starts that shell as the leader of a
// process group, so the ID addresses the command and all its children.
// The inner sh keeps the line independent of the user's login shell.
const reportPID = "sh -c 'echo zosmf-mcp-pid:$PPID >&2'; "

var pidLine = regexp.MustCompile(`zosmf-mcp-pid:(\d+)\r?\n`)

// splitPID takes the line printed by reportPID out of stderr.
func splitPID(stderr string) (pid, rest string) {
	m := pidLine.FindStringSubmatchIndex(stderr)
	if m == nil {
		return "", stderr
	}
	return stderr[m[2]:m[3]], stderr[:m[0]] + stderr[m[1]:]
}

// endRemote ends a cancelled command on the remote system; closing the
// connection alone leaves it running. The returned error says what happened.
func endRemote(cfg config.SSHSystemConfig, pid string) error {
	if pid == "" {
		return errors.New("cancelled before the command reported its process ID; it may not have started")
	}
	if _, err := RunSSH(context.Background(), cfg, "kill -s TERM -- -"+pid); err != nil {
		return fmt.Errorf("cancelled, but process group %s may still be running: %w", pid, err)
	}
	return fmt.Errorf("cancelled, process group %s was sent SIGTERM", pid)
}

// RunSSHDetailed executes a remote command and returns stdout, stderr and exit code.
// When ctx is cancelled it also ends the command on the remote system; after
// a timeout the command is left running.
func RunSSHDetailed(ctx context.Context, cfg config.SSHSystemConfig, command string, timeoutSeconds int) (SSHResult, error) {
	if timeoutSeconds <= 0 {
		timeoutSeconds = 30
	}
	request := ctx
	ctx, cancel := context.WithTimeout(ctx, time.Duration(timeoutSeconds)*time.Second)
	defer cancel()

	args := sshBaseArgs(cfg)

	remoteCmd := command
	if len(cfg.Environment) > 0 {
		var exports []string
		for k, v := range cfg.Environment {
			exports = append(exports, fmt.Sprintf("export %s=%s", k, ShellQuote(v)))
		}
		remoteCmd = strings.Join(exports, " && ") + " && " + command
	}

	args = append(args, fmt.Sprintf("%s@%s", cfg.Username, cfg.Host), reportPID+remoteCmd)

	cmd := exec.CommandContext(ctx, "ssh", args...)
	// A child of ssh, such as the ProxyCommand or a ControlPersist master, may
	// keep the pipes open.
	cmd.WaitDelay = 2 * time.Second
	var stdoutBuf, stderrBuf strings.Builder
	cmd.Stdout = &stdoutBuf
	cmd.Stderr = &stderrBuf

	err := cmd.Run()
	if errors.Is(err, exec.ErrWaitDelay) {
		err = nil // ssh itself succeeded
	}
	pid, stderr := splitPID(stderrBuf.String())
	if err != nil && request.Err() != nil {
		return SSHResult{}, endRemote(cfg, pid)
	}
	timedOut := err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded)
	exitCode := 0
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			exitCode = exitErr.ExitCode()
		} else {
			return SSHResult{}, fmt.Errorf("SSH execution failed: %w", err)
		}
	}

	result := SSHResult{
		Stdout:   strings.TrimRight(stdoutBuf.String(), "\n"),
		Stderr:   strings.TrimRight(stderr, "\n"),
		ExitCode: exitCode,
	}
	if timedOut {
		return result, fmt.Errorf("%w of %d second(s)", ErrSSHTimeout, timeoutSeconds)
	}
	return result, nil
}

// ShellQuote wraps s in single quotes, escaping any existing single quotes.
// Use this for user-provided values embedded in SSH commands.
func ShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
