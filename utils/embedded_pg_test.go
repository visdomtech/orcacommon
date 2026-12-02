//go:build !windows

package utils

import (
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestIsDataPathInitialized(t *testing.T) {
	t.Run("returns false when directory does not exist", func(t *testing.T) {
		result, err := IsDataPathInitialized("/nonexistent/path/that/does/not/exist")
		if err != nil {
			t.Fatalf("IsDataPathInitialized() unexpected error: %v", err)
		}
		if result {
			t.Error("IsDataPathInitialized() = true for nonexistent path, want false")
		}
	})

	t.Run("returns false when PG_VERSION does not exist", func(t *testing.T) {
		tmpDir := t.TempDir()
		result, err := IsDataPathInitialized(tmpDir)
		if err != nil {
			t.Fatalf("IsDataPathInitialized() unexpected error: %v", err)
		}
		if result {
			t.Error("IsDataPathInitialized() = true when PG_VERSION missing, want false")
		}
	})

	t.Run("returns true when PG_VERSION exists", func(t *testing.T) {
		tmpDir := t.TempDir()
		pgVersionPath := filepath.Join(tmpDir, "PG_VERSION")
		if err := os.WriteFile(pgVersionPath, []byte("15\n"), 0644); err != nil {
			t.Fatalf("Failed to create PG_VERSION: %v", err)
		}

		result, err := IsDataPathInitialized(tmpDir)
		if err != nil {
			t.Fatalf("IsDataPathInitialized() unexpected error: %v", err)
		}
		if !result {
			t.Error("IsDataPathInitialized() = false when PG_VERSION exists, want true")
		}
	})
}

func TestCheckPIDFile(t *testing.T) {
	t.Run("returns false when directory does not exist", func(t *testing.T) {
		exists, alive, pid, err := CheckPIDFile("/nonexistent/path")
		if err != nil {
			t.Fatalf("CheckPIDFile() unexpected error: %v", err)
		}
		if exists {
			t.Error("CheckPIDFile() exists = true for nonexistent path, want false")
		}
		if alive {
			t.Error("CheckPIDFile() alive = true for nonexistent path, want false")
		}
		if pid != 0 {
			t.Errorf("CheckPIDFile() pid = %d for nonexistent path, want 0", pid)
		}
	})

	t.Run("returns false when postmaster.pid does not exist", func(t *testing.T) {
		tmpDir := t.TempDir()
		exists, alive, pid, err := CheckPIDFile(tmpDir)
		if err != nil {
			t.Fatalf("CheckPIDFile() unexpected error: %v", err)
		}
		if exists {
			t.Error("CheckPIDFile() exists = true when no pid file, want false")
		}
		if alive {
			t.Error("CheckPIDFile() alive = true when no pid file, want false")
		}
		if pid != 0 {
			t.Errorf("CheckPIDFile() pid = %d when no pid file, want 0", pid)
		}
	})

	t.Run("returns stale when PID is invalid", func(t *testing.T) {
		tmpDir := t.TempDir()
		pidPath := filepath.Join(tmpDir, "postmaster.pid")
		if err := os.WriteFile(pidPath, []byte("not_a_number\n"), 0644); err != nil {
			t.Fatalf("Failed to create postmaster.pid: %v", err)
		}

		exists, alive, pid, err := CheckPIDFile(tmpDir)
		if err != nil {
			t.Fatalf("CheckPIDFile() unexpected error: %v", err)
		}
		if !exists {
			t.Error("CheckPIDFile() exists = false when pid file exists, want true")
		}
		if alive {
			t.Error("CheckPIDFile() alive = true for invalid PID, want false")
		}
		if pid != 0 {
			t.Errorf("CheckPIDFile() pid = %d for invalid PID, want 0", pid)
		}
	})

	t.Run("returns stale when process is not running", func(t *testing.T) {
		tmpDir := t.TempDir()
		pidPath := filepath.Join(tmpDir, "postmaster.pid")

		// Spawn a child process and immediately kill it to get a guaranteed-dead PID
		cmd := exec.Command("sleep", "60")
		if err := cmd.Start(); err != nil {
			t.Fatalf("Failed to start child process: %v", err)
		}
		deadPID := cmd.Process.Pid
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()

		if err := os.WriteFile(pidPath, []byte(fmt.Sprintf("%d\n", deadPID)), 0644); err != nil {
			t.Fatalf("Failed to create postmaster.pid: %v", err)
		}

		exists, alive, pid, err := CheckPIDFile(tmpDir)
		if err != nil {
			t.Fatalf("CheckPIDFile() unexpected error: %v", err)
		}
		if !exists {
			t.Error("CheckPIDFile() exists = false when pid file exists, want true")
		}
		if alive {
			t.Error("CheckPIDFile() alive = true for non-running process, want false")
		}
		if pid != deadPID {
			t.Errorf("CheckPIDFile() pid = %d, want %d", pid, deadPID)
		}
	})

	t.Run("returns alive when process is running", func(t *testing.T) {
		tmpDir := t.TempDir()
		pidPath := filepath.Join(tmpDir, "postmaster.pid")
		currentPID := os.Getpid()
		if err := os.WriteFile(pidPath, []byte(fmt.Sprintf("%d\n", currentPID)), 0644); err != nil {
			t.Fatalf("Failed to create postmaster.pid: %v", err)
		}

		exists, alive, pid, err := CheckPIDFile(tmpDir)
		if err != nil {
			t.Fatalf("CheckPIDFile() unexpected error: %v", err)
		}
		if !exists {
			t.Error("CheckPIDFile() exists = false when pid file exists, want true")
		}
		if !alive {
			t.Error("CheckPIDFile() alive = false for running process, want true")
		}
		if pid != currentPID {
			t.Errorf("CheckPIDFile() pid = %d, want %d", pid, currentPID)
		}
	})

	t.Run("returns exists but not alive when PID file is empty", func(t *testing.T) {
		tmpDir := t.TempDir()
		pidPath := filepath.Join(tmpDir, "postmaster.pid")
		if err := os.WriteFile(pidPath, []byte(""), 0644); err != nil {
			t.Fatalf("Failed to create empty postmaster.pid: %v", err)
		}

		exists, alive, pid, err := CheckPIDFile(tmpDir)
		if err != nil {
			t.Fatalf("CheckPIDFile() unexpected error: %v", err)
		}
		if !exists {
			t.Error("CheckPIDFile() exists = false for empty pid file, want true")
		}
		if alive {
			t.Error("CheckPIDFile() alive = true for empty pid file, want false")
		}
		if pid != 0 {
			t.Errorf("CheckPIDFile() pid = %d for empty pid file, want 0", pid)
		}
	})
}

func TestIsPortListening(t *testing.T) {
	t.Run("returns false when no listener", func(t *testing.T) {
		port, err := GetFreePort()
		if err != nil {
			t.Fatalf("GetFreePort() error = %v", err)
		}

		result := IsPortListening("127.0.0.1", port, 100*time.Millisecond)
		if result {
			t.Errorf("IsPortListening() = true for unused port %d, want false", port)
		}
	})

	t.Run("returns true when listener exists", func(t *testing.T) {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("Failed to create listener: %v", err)
		}
		defer listener.Close()

		addr := listener.Addr().(*net.TCPAddr)
		result := IsPortListening("127.0.0.1", addr.Port, 1*time.Second)
		if !result {
			t.Errorf("IsPortListening() = false for listening port %d, want true", addr.Port)
		}
	})

	t.Run("returns false for unreachable address", func(t *testing.T) {
		// Use TEST-NET-1 (RFC 5737) - unroutable IP that fails at TCP level, not DNS
		result := IsPortListening("192.0.2.1", 5432, 100*time.Millisecond)
		if result {
			t.Error("IsPortListening() = true for unreachable address, want false")
		}
	})
}

func TestReadPostmasterPort(t *testing.T) {
	t.Run("reads port from line 4", func(t *testing.T) {
		tmpDir := t.TempDir()
		pidPath := filepath.Join(tmpDir, "postmaster.pid")
		// Realistic postmaster.pid content: PID, datadir, timestamp, port, socket
		content := fmt.Sprintf("%d\n%s\n1691000000\n5432\n/tmp\n", os.Getpid(), tmpDir)
		if err := os.WriteFile(pidPath, []byte(content), 0644); err != nil {
			t.Fatalf("write postmaster.pid: %v", err)
		}

		port, err := ReadPostmasterPort(tmpDir)
		if err != nil {
			t.Fatalf("ReadPostmasterPort() error: %v", err)
		}
		if port != 5432 {
			t.Errorf("ReadPostmasterPort() = %d, want 5432", port)
		}
	})

	t.Run("returns error when file missing", func(t *testing.T) {
		_, err := ReadPostmasterPort("/nonexistent/path")
		if err == nil {
			t.Error("ReadPostmasterPort() expected error for missing file")
		}
	})

	t.Run("returns error when file has fewer than 4 lines", func(t *testing.T) {
		tmpDir := t.TempDir()
		pidPath := filepath.Join(tmpDir, "postmaster.pid")
		if err := os.WriteFile(pidPath, []byte("12345\n/data\n1691000000\n"), 0644); err != nil {
			t.Fatalf("write postmaster.pid: %v", err)
		}

		_, err := ReadPostmasterPort(tmpDir)
		if err == nil {
			t.Error("ReadPostmasterPort() expected error for short file")
		}
	})

	t.Run("returns error when port is not a number", func(t *testing.T) {
		tmpDir := t.TempDir()
		pidPath := filepath.Join(tmpDir, "postmaster.pid")
		content := "12345\n/data\n1691000000\nnot_a_port\n/tmp\n"
		if err := os.WriteFile(pidPath, []byte(content), 0644); err != nil {
			t.Fatalf("write postmaster.pid: %v", err)
		}

		_, err := ReadPostmasterPort(tmpDir)
		if err == nil {
			t.Error("ReadPostmasterPort() expected error for invalid port")
		}
	})
}

func TestIsEmbeddedPGRunning(t *testing.T) {
	t.Run("returns false when data path not initialized", func(t *testing.T) {
		tmpDir := t.TempDir()
		result := IsEmbeddedPGRunning(tmpDir)
		if result {
			t.Error("IsEmbeddedPGRunning() = true for uninitialized data path, want false")
		}
	})

	t.Run("returns false when initialized but no running process", func(t *testing.T) {
		tmpDir := t.TempDir()
		pgVersionPath := filepath.Join(tmpDir, "PG_VERSION")
		if err := os.WriteFile(pgVersionPath, []byte("15\n"), 0644); err != nil {
			t.Fatalf("Failed to create PG_VERSION: %v", err)
		}

		result := IsEmbeddedPGRunning(tmpDir)
		if result {
			t.Error("IsEmbeddedPGRunning() = true when no PID file, want false")
		}
	})
}

func TestKillEmbeddedPG(t *testing.T) {
	t.Run("refuses to kill non-postgres process", func(t *testing.T) {
		cmd := exec.Command("sleep", "60")
		if err := cmd.Start(); err != nil {
			t.Fatalf("start child: %v", err)
		}
		defer func() {
			_ = cmd.Process.Kill()
			_, _ = cmd.Process.Wait()
		}()
		pid := cmd.Process.Pid
		if !IsProcessAlive(pid) {
			t.Fatal("child process should be alive before kill attempt")
		}
		// KillEmbeddedPG should detect that "sleep" is not a postgres
		// process and refuse to send SIGKILL, returning ErrNotPostgresProcess.
		err := KillEmbeddedPG(pid)
		if !errors.Is(err, ErrNotPostgresProcess) {
			t.Fatalf("KillEmbeddedPG should return ErrNotPostgresProcess for non-postgres process, got: %v", err)
		}
		// The process should still be alive since the kill was refused.
		if !IsProcessAlive(pid) {
			t.Error("non-postgres process should still be alive after KillEmbeddedPG refusal")
		}
	})

	t.Run("returns ErrNotPostgresProcess for already dead process", func(t *testing.T) {
		cmd := exec.Command("sleep", "60")
		if err := cmd.Start(); err != nil {
			t.Fatalf("start child: %v", err)
		}
		deadPID := cmd.Process.Pid
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()

		// A dead process cannot be identified as postgres, so KillEmbeddedPG
		// returns ErrNotPostgresProcess (safe no-op).
		err := KillEmbeddedPG(deadPID)
		if !errors.Is(err, ErrNotPostgresProcess) {
			t.Fatalf("KillEmbeddedPG on dead process: expected ErrNotPostgresProcess, got: %v", err)
		}
	})

	t.Run("returns error for invalid pid", func(t *testing.T) {
		if err := KillEmbeddedPG(0); err == nil {
			t.Error("expected error for pid 0")
		}
		if err := KillEmbeddedPG(-1); err == nil {
			t.Error("expected error for pid -1")
		}
	})
}

func TestIsProcessAlive(t *testing.T) {
	t.Run("returns true for current process", func(t *testing.T) {
		if !IsProcessAlive(os.Getpid()) {
			t.Error("IsProcessAlive should return true for current process")
		}
	})

	t.Run("returns false for dead process", func(t *testing.T) {
		cmd := exec.Command("sleep", "60")
		if err := cmd.Start(); err != nil {
			t.Fatalf("start child: %v", err)
		}
		deadPID := cmd.Process.Pid
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()

		if IsProcessAlive(deadPID) {
			t.Error("IsProcessAlive should return false for dead process")
		}
	})

	t.Run("returns false for zero and negative pid", func(t *testing.T) {
		if IsProcessAlive(0) {
			t.Error("IsProcessAlive(0) should return false")
		}
		if IsProcessAlive(-1) {
			t.Error("IsProcessAlive(-1) should return false")
		}
	})
}

func TestReuseEmbeddedPG(t *testing.T) {
	t.Run("returns false for empty dataPath", func(t *testing.T) {
		running, port := ReuseEmbeddedPG("")
		if running || port != 0 {
			t.Errorf("ReuseEmbeddedPG(\"\") = (%v, %d), want (false, 0)", running, port)
		}
	})

	t.Run("returns false when no PID file", func(t *testing.T) {
		tmpDir := t.TempDir()
		running, port := ReuseEmbeddedPG(tmpDir)
		if running || port != 0 {
			t.Errorf("ReuseEmbeddedPG() = (%v, %d), want (false, 0)", running, port)
		}
	})

	t.Run("returns true when PID alive and port listening", func(t *testing.T) {
		tmpDir := t.TempDir()
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("net.Listen: %v", err)
		}
		defer listener.Close()
		listenPort := listener.Addr().(*net.TCPAddr).Port

		content := fmt.Sprintf("%d\n%s\n1691000000\n%d\n/tmp\n", os.Getpid(), tmpDir, listenPort)
		if err := os.WriteFile(filepath.Join(tmpDir, "postmaster.pid"), []byte(content), 0644); err != nil {
			t.Fatalf("write postmaster.pid: %v", err)
		}

		running, port := ReuseEmbeddedPG(tmpDir)
		if !running {
			t.Error("ReuseEmbeddedPG() = false, want true")
		}
		if port != listenPort {
			t.Errorf("port = %d, want %d", port, listenPort)
		}
	})

	t.Run("returns false when PID line is not a number", func(t *testing.T) {
		tmpDir := t.TempDir()
		content := "not_a_pid\n/data\n1691000000\n5432\n/tmp\n"
		if err := os.WriteFile(filepath.Join(tmpDir, "postmaster.pid"), []byte(content), 0644); err != nil {
			t.Fatalf("write postmaster.pid: %v", err)
		}
		running, port := ReuseEmbeddedPG(tmpDir)
		if running || port != 0 {
			t.Errorf("ReuseEmbeddedPG() = (%v, %d), want (false, 0)", running, port)
		}
	})

	t.Run("returns false when port line is not a number", func(t *testing.T) {
		tmpDir := t.TempDir()
		content := fmt.Sprintf("%d\n%s\n1691000000\nnot_a_port\n/tmp\n", os.Getpid(), tmpDir)
		if err := os.WriteFile(filepath.Join(tmpDir, "postmaster.pid"), []byte(content), 0644); err != nil {
			t.Fatalf("write postmaster.pid: %v", err)
		}
		running, port := ReuseEmbeddedPG(tmpDir)
		if running || port != 0 {
			t.Errorf("ReuseEmbeddedPG() = (%v, %d), want (false, 0)", running, port)
		}
	})

	t.Run("returns false when file has fewer than 4 lines", func(t *testing.T) {
		tmpDir := t.TempDir()
		content := fmt.Sprintf("%d\n%s\n1691000000\n", os.Getpid(), tmpDir)
		if err := os.WriteFile(filepath.Join(tmpDir, "postmaster.pid"), []byte(content), 0644); err != nil {
			t.Fatalf("write postmaster.pid: %v", err)
		}
		running, port := ReuseEmbeddedPG(tmpDir)
		if running || port != 0 {
			t.Errorf("ReuseEmbeddedPG() = (%v, %d), want (false, 0)", running, port)
		}
	})
}

func TestReapIfExited(t *testing.T) {
	t.Run("reaps an exited child", func(t *testing.T) {
		cmd := exec.Command("true")
		if err := cmd.Start(); err != nil {
			t.Fatalf("start child: %v", err)
		}
		pid := cmd.Process.Pid
		// The child exits almost at once but stays a zombie until reaped.
		deadline := time.Now().Add(5 * time.Second)
		for !ReapIfExited(pid) {
			if time.Now().After(deadline) {
				t.Fatalf("pid %d was not reaped within 5s", pid)
			}
			time.Sleep(10 * time.Millisecond)
		}
		if ReapIfExited(pid) {
			t.Error("reaping the same pid twice reported true")
		}
	})

	t.Run("does not block on a running child", func(t *testing.T) {
		cmd := exec.Command("sleep", "5")
		if err := cmd.Start(); err != nil {
			t.Fatalf("start child: %v", err)
		}
		t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
		start := time.Now()
		if ReapIfExited(cmd.Process.Pid) {
			t.Error("running child reported as reaped")
		}
		if d := time.Since(start); d > time.Second {
			t.Errorf("ReapIfExited blocked for %v", d)
		}
	})

	t.Run("false for a process that is not our child", func(t *testing.T) {
		if ReapIfExited(1) {
			t.Error("pid 1 reported as reaped")
		}
	})
}
