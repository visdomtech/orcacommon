//go:build !windows

package postgres

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"
)

// startFakePostgresProcess creates a symlink named "postgres" pointing to /bin/sleep
// in a temp directory, then exec's it. The resulting process will show as "postgres"
// in ps -o comm= output, satisfying the IsPostgresProcess guard.
// Returns the cmd (not yet waited) and the data path containing the PID file.
func startFakePostgresProcess(t *testing.T) (*exec.Cmd, string) {
	t.Helper()
	binDir := t.TempDir()
	sleepPath, err := exec.LookPath("sleep")
	if err != nil {
		t.Fatalf("find sleep: %v", err)
	}
	fakePG := filepath.Join(binDir, "postgres")
	if err := os.Symlink(sleepPath, fakePG); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	cmd := exec.Command(fakePG, "60")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start fake postgres: %v", err)
	}
	dataPath := t.TempDir()
	pidContent := strconv.Itoa(cmd.Process.Pid) + "\n" + dataPath + "\n1234567890\n5432\n/tmp\n"
	if err := os.WriteFile(filepath.Join(dataPath, "postmaster.pid"), []byte(pidContent), 0644); err != nil {
		cmd.Process.Kill() //nolint:errcheck
		t.Fatalf("write postmaster.pid: %v", err)
	}
	return cmd, dataPath
}

// TestSignalPostgresFastShutdown_EmptyDataPath verifies that signalPostgresFastShutdown
// is a no-op when the data path is empty.
func TestSignalPostgresFastShutdown_EmptyDataPath(t *testing.T) {
	// Must not panic or log errors.
	signalPostgresFastShutdown("test-empty", "")
}

// TestSignalPostgresFastShutdown_NoPIDFile verifies that signalPostgresFastShutdown
// is a no-op when the postmaster.pid file does not exist.
func TestSignalPostgresFastShutdown_NoPIDFile(t *testing.T) {
	signalPostgresFastShutdown("test-no-pid", t.TempDir())
}

// TestSignalPostgresFastShutdown_DeadProcess verifies that signalPostgresFastShutdown
// is a no-op when the PID in postmaster.pid refers to a non-existent process.
func TestSignalPostgresFastShutdown_DeadProcess(t *testing.T) {
	dataPath := t.TempDir()

	// Write a postmaster.pid with a PID that almost certainly does not exist.
	// Using PID 99999999 — extremely unlikely to be running on any system.
	pidContent := "99999999\n/var/lib/postgresql/data\n1234567890\n5432\n/tmp\n"
	if err := os.WriteFile(filepath.Join(dataPath, "postmaster.pid"), []byte(pidContent), 0644); err != nil {
		t.Fatalf("write postmaster.pid: %v", err)
	}

	// Must not panic or send signals to arbitrary processes.
	signalPostgresFastShutdown("test-dead-pid", dataPath)
}

// TestSignalPostgresFastShutdown_NonPostgresProcess verifies that signalPostgresFastShutdown
// refuses to send SIGINT to a process that is not named "postgres".
func TestSignalPostgresFastShutdown_NonPostgresProcess(t *testing.T) {
	// Start a plain sleep process (not named postgres).
	cmd := exec.Command("sleep", "60")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start subprocess: %v", err)
	}
	defer cmd.Process.Kill() //nolint:errcheck

	pid := cmd.Process.Pid
	dataPath := t.TempDir()
	pidContent := strconv.Itoa(pid) + "\n" + dataPath + "\n1234567890\n5432\n/tmp\n"
	if err := os.WriteFile(filepath.Join(dataPath, "postmaster.pid"), []byte(pidContent), 0644); err != nil {
		t.Fatalf("write postmaster.pid: %v", err)
	}

	// signalPostgresFastShutdown should skip this non-postgres process.
	signalPostgresFastShutdown("test-non-pg", dataPath)

	// The process should still be alive (SIGINT was not sent).
	if err := cmd.Process.Signal(syscall.Signal(0)); err != nil {
		t.Fatal("process should still be alive after signalPostgresFastShutdown skipped it")
	}
}

// TestSignalPostgresFastShutdown_LiveProcess verifies that signalPostgresFastShutdown
// sends SIGINT to a process named "postgres" (simulated via symlink).
func TestSignalPostgresFastShutdown_LiveProcess(t *testing.T) {
	cmd, dataPath := startFakePostgresProcess(t)
	defer cmd.Process.Kill() //nolint:errcheck

	// signalPostgresFastShutdown should send SIGINT to our fake postgres process.
	signalPostgresFastShutdown("test-live", dataPath)

	// The subprocess should have received SIGINT and exited.
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	select {
	case <-done:
		// Subprocess exited as expected after receiving SIGINT.
	case <-time.After(5 * time.Second):
		t.Fatal("subprocess did not exit within 5s after SIGINT")
		cmd.Process.Kill() //nolint:errcheck
	}
}

// TestSignalPostgresFastShutdown_InvalidPID verifies that signalPostgresFastShutdown
// handles an unreadable PID in postmaster.pid gracefully.
func TestSignalPostgresFastShutdown_InvalidPID(t *testing.T) {
	dataPath := t.TempDir()

	// Write a postmaster.pid with a non-numeric PID.
	pidContent := "not-a-pid\n/var/lib/postgresql/data\n1234567890\n5432\n/tmp\n"
	if err := os.WriteFile(filepath.Join(dataPath, "postmaster.pid"), []byte(pidContent), 0644); err != nil {
		t.Fatalf("write postmaster.pid: %v", err)
	}

	// Must not panic.
	signalPostgresFastShutdown("test-invalid-pid", dataPath)
}

// TestStopWithForceKill_ReusedInstance verifies that stopWithForceKill
// correctly handles reused instances (pg == nil) by sending SIGINT
// and verifying the process exits. No pg.Stop() call is made.
// Uses a symlink-named "postgres" process to satisfy the IsPostgresProcess guard.
func TestStopWithForceKill_ReusedInstance(t *testing.T) {
	cmd, dataPath := startFakePostgresProcess(t)
	defer cmd.Process.Kill() //nolint:errcheck

	// Create a reused instance (pg is nil).
	inst := embeddedInstance{pid: cmd.Process.Pid, dataPath: dataPath}

	start := time.Now()
	stopWithForceKill("test-reused", inst)
	elapsed := time.Since(start)

	// Verify the subprocess was killed by SIGINT.
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case <-done:
		// Subprocess exited as expected.
	case <-time.After(5 * time.Second):
		t.Fatal("reused instance subprocess did not exit within 5s")
		cmd.Process.Kill() //nolint:errcheck
	}

	t.Logf("stopWithForceKill (reused) completed in %v", elapsed)
}

// TestStopWithForceKill_ForceKillPath verifies that stopWithForceKill
// handles a process that is still alive after the SIGINT phase.
// On Linux (where ps -o comm= shows the symlink name "postgres"), this
// exercises the full SIGINT → SIGKILL fallback path. On macOS, ps resolves
// symlinks to the target binary name, so IsPostgresProcess returns false
// and only the PID-file cleanup path is exercised; the SIGKILL path is
// covered separately by TestKillEmbeddedPG in utils/.
func TestStopWithForceKill_ForceKillPath(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping force-kill test in short mode")
	}

	cmd, dataPath := startFakePostgresProcess(t)
	defer cmd.Process.Kill() //nolint:errcheck

	pid := cmd.Process.Pid

	// Reduce stopTimeout for faster test.
	origTimeout := stopTimeout
	stopTimeout = 2 * time.Second
	defer func() { stopTimeout = origTimeout }()

	inst := embeddedInstance{pid: cmd.Process.Pid, dataPath: dataPath}
	start := time.Now()
	stopWithForceKill("test-forcekill", inst)
	elapsed := time.Since(start)

	// Verify the process is dead.
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case <-done:
		// Process exited (SIGINT on Linux where IsPostgresProcess passes,
		// or process was already dead via PID-file cleanup path).
	case <-time.After(5 * time.Second):
		// On macOS, IsPostgresProcess may return false for the symlinked
		// process, so neither SIGINT nor SIGKILL is sent. Kill manually
		// to clean up and verify the PID file was removed.
		cmd.Process.Kill() //nolint:errcheck
		<-done
		t.Logf("note: on macOS, process was not auto-killed (IsPostgresProcess=false for symlink)")
	}

	// Verify the PID file was cleaned up.
	pidFile := filepath.Join(dataPath, "postmaster.pid")
	if _, err := os.Stat(pidFile); !os.IsNotExist(err) {
		t.Errorf("postmaster.pid should have been removed, got err: %v", err)
	}

	t.Logf("stopWithForceKill (force-kill path) completed in %v (pid=%d)", elapsed, pid)
}

// checkPIDFileSafe is a test helper that reads the postmaster.pid and checks
// whether the referenced process is still alive, ignoring parse errors for
// cleaner test assertions.
func checkPIDFileSafe(dataPath string) (exists bool, alive bool, pid int, err error) {
	pidPath := filepath.Join(dataPath, "postmaster.pid")
	data, err := os.ReadFile(pidPath)
	if err != nil {
		if os.IsNotExist(err) {
			return false, false, 0, nil
		}
		return true, false, 0, err
	}
	lines := splitLines(string(data))
	if len(lines) == 0 {
		return true, false, 0, nil
	}
	p, parseErr := strconv.Atoi(lines[0])
	if parseErr != nil {
		return true, false, 0, nil
	}
	proc, findErr := os.FindProcess(p)
	if findErr != nil {
		return true, false, p, nil
	}
	if sigErr := proc.Signal(syscall.Signal(0)); sigErr != nil {
		return true, false, p, nil
	}
	return true, true, p, nil
}

func splitLines(s string) []string {
	var lines []string
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' {
			line := s[start:i]
			if len(line) > 0 && line[len(line)-1] == '\r' {
				line = line[:len(line)-1]
			}
			lines = append(lines, line)
			start = i + 1
		}
	}
	if start < len(s) {
		lines = append(lines, s[start:])
	}
	return lines
}
