//go:build !windows

package postgres

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

const (
	fakePostgresEnv             = "ORCACOMMON_TEST_FAKE_POSTGRES"
	fakePostgresIgnoreSIGINTEnv = "ORCACOMMON_TEST_FAKE_POSTGRES_IGNORE_SIGINT"
	fakePostgresMarkerEnv       = "ORCACOMMON_TEST_FAKE_POSTGRES_MARKER"
	fakePostgresReadyLine       = "FAKE_POSTGRES_READY"
	fakePostgresSIGINTExit      = 42
)

// TestFakePostgresProcess is not a test. It is the entry point of the fake
// postgres process started by startFakePostgresProcess. The helper ignores
// SIGTERM (Postgres smart shutdown), so a regression to SIGTERM cannot stop it.
// Unless ignoreSIGINT is set, it records SIGINT (Postgres fast shutdown) in the
// marker file and exits with fakePostgresSIGINTExit.
func TestFakePostgresProcess(t *testing.T) {
	if os.Getenv(fakePostgresEnv) != "1" {
		t.Skip("re-exec'd helper process, not a real test")
	}
	signal.Ignore(syscall.SIGTERM)
	if os.Getenv(fakePostgresIgnoreSIGINTEnv) == "1" {
		signal.Ignore(syscall.SIGINT)
	} else {
		sigint := make(chan os.Signal, 1)
		signal.Notify(sigint, syscall.SIGINT)
		go func() {
			<-sigint
			if marker := os.Getenv(fakePostgresMarkerEnv); marker != "" {
				if err := os.WriteFile(marker, []byte("sigint"), 0o600); err != nil {
					fmt.Fprintln(os.Stderr, "write SIGINT marker:", err)
					os.Exit(1)
				}
			}
			os.Exit(fakePostgresSIGINTExit)
		}()
	}
	fmt.Fprintln(os.Stdout, fakePostgresReadyLine)
	for {
		time.Sleep(time.Hour)
	}
}

// startFakePostgresProcess creates a symlink named "postgres" pointing to the
// test binary, then exec's it as TestFakePostgresProcess. The resulting process
// shows as "postgres" in ps -o comm= output, satisfying the IsPostgresProcess
// guard. It waits until the helper has installed its signal handlers.
// Returns the cmd (not yet waited), the data path containing the PID file, and
// the marker file the helper writes when it receives SIGINT. When ignoreSIGINT
// is true, the helper ignores SIGINT too, so only SIGKILL can stop it.
func startFakePostgresProcess(t *testing.T, ignoreSIGINT bool) (*exec.Cmd, string, string) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatalf("locate test binary: %v", err)
	}
	binDir := t.TempDir()
	fakePG := filepath.Join(binDir, "postgres")
	if err := os.Symlink(self, fakePG); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	marker := filepath.Join(binDir, "sigint-marker")
	cmd := exec.Command(fakePG, "-test.run=^TestFakePostgresProcess$")
	cmd.Env = append(os.Environ(),
		fakePostgresEnv+"=1",
		fakePostgresMarkerEnv+"="+marker,
	)
	if ignoreSIGINT {
		cmd.Env = append(cmd.Env, fakePostgresIgnoreSIGINTEnv+"=1")
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("stdout pipe: %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start fake postgres: %v", err)
	}
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil || strings.TrimSpace(line) != fakePostgresReadyLine {
		cmd.Process.Kill() //nolint:errcheck
		_ = cmd.Wait()
		t.Fatalf("fake postgres did not become ready: line=%q err=%v", line, err)
	}
	dataPath := t.TempDir()
	pidContent := strconv.Itoa(cmd.Process.Pid) + "\n" + dataPath + "\n1234567890\n5432\n/tmp\n"
	if err := os.WriteFile(filepath.Join(dataPath, "postmaster.pid"), []byte(pidContent), 0644); err != nil {
		cmd.Process.Kill() //nolint:errcheck
		_ = cmd.Wait()
		t.Fatalf("write postmaster.pid: %v", err)
	}
	return cmd, dataPath, marker
}

// assertSIGINTRecorded asserts that the fake postgres recorded a SIGINT. The
// helper ignores SIGTERM, so a missing marker means SIGINT was not sent or the
// process was force-killed.
func assertSIGINTRecorded(t *testing.T, marker string) {
	t.Helper()
	data, err := os.ReadFile(marker)
	if err != nil {
		t.Fatalf("fake postgres did not record SIGINT: %v", err)
	}
	if string(data) != "sigint" {
		t.Fatalf("fake postgres marker = %q, want %q", data, "sigint")
	}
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
// sends SIGINT, not SIGTERM, to a process named "postgres" (simulated via
// symlink). The fake postgres ignores SIGTERM, so only SIGINT lets it exit.
func TestSignalPostgresFastShutdown_LiveProcess(t *testing.T) {
	cmd, dataPath, marker := startFakePostgresProcess(t, false)
	defer cmd.Process.Kill() //nolint:errcheck

	// signalPostgresFastShutdown should send SIGINT to our fake postgres process.
	signalPostgresFastShutdown("test-live", dataPath)

	// The subprocess should have received SIGINT and exited with the helper code.
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	var waitErr error
	select {
	case waitErr = <-done:
		// Subprocess exited as expected after receiving SIGINT.
	case <-time.After(5 * time.Second):
		t.Fatal("subprocess did not exit within 5s after SIGINT")
	}
	var exitErr *exec.ExitError
	if !errors.As(waitErr, &exitErr) || exitErr.ExitCode() != fakePostgresSIGINTExit {
		t.Fatalf("fake postgres exit error = %v, want exit code %d", waitErr, fakePostgresSIGINTExit)
	}
	assertSIGINTRecorded(t, marker)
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
	cmd, dataPath, marker := startFakePostgresProcess(t, false)
	defer cmd.Process.Kill() //nolint:errcheck

	// Create a reused instance (pg is nil).
	inst := embeddedInstance{pid: cmd.Process.Pid, dataPath: dataPath}

	// Bound the fallback wait so a SIGTERM regression fails fast instead of
	// stalling for the default 15s stopTimeout.
	origTimeout := stopTimeout
	stopTimeout = 2 * time.Second
	defer func() { stopTimeout = origTimeout }()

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
	}
	assertSIGINTRecorded(t, marker)

	t.Logf("stopWithForceKill (reused) completed in %v", elapsed)
}

// TestStopWithForceKill_ForceKillPath verifies that stopWithForceKill
// handles a process that is still alive after the SIGINT phase.
// The fake postgres ignores SIGINT and SIGTERM, so only the SIGKILL fallback
// can stop it.
func TestStopWithForceKill_ForceKillPath(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping force-kill test in short mode")
	}

	cmd, dataPath, marker := startFakePostgresProcess(t, true)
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
		// Process exited after the SIGKILL fallback.
	case <-time.After(5 * time.Second):
		cmd.Process.Kill() //nolint:errcheck
		<-done
		t.Fatal("fake postgres did not exit within 5s after force-kill")
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Errorf("fake postgres recorded SIGINT, want force-kill path; stat err: %v", err)
	}

	// Verify the PID file was cleaned up.
	pidFile := filepath.Join(dataPath, "postmaster.pid")
	if _, err := os.Stat(pidFile); !os.IsNotExist(err) {
		t.Errorf("postmaster.pid should have been removed, got err: %v", err)
	}

	t.Logf("stopWithForceKill (force-kill path) completed in %v (pid=%d)", elapsed, pid)
}
