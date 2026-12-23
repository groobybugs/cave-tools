//go:build parityblood

package daemonparity

import (
	"bytes"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func readOneLineRaw(c net.Conn, timeout time.Duration) string {
	_ = c.SetReadDeadline(time.Now().Add(timeout))
	defer func() { _ = c.SetReadDeadline(time.Time{}) }()
	buf := make([]byte, 8192)
	n, _ := c.Read(buf)
	return string(buf[:n])
}

func TestShutdownInFlightTimingEvidence(t *testing.T) {
	for _, which := range []string{"go", "blood"} {
		e := newIsolatedEnv(t, "shut-if-"+which)
		env := e.With(map[string]string{"CAVE_TOOLS_DAEMON_IDLE_MS": "60000"})
		dp := startDaemonProc(t, which, env)

		c1, err := net.DialTimeout("unix", dp.SocketPath, 2*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		defer c1.Close()
		c1.Write([]byte(`{"id":1,"method":"hello"}` + "\n"))
		readOneLineRaw(c1, 2*time.Second)
		c1.Write([]byte(`{"id":2,"method":"call","tool":"cave__fixture_slow","args":{"text":"x","ms":1500},"ctx":{"cwd":"/tmp"}}` + "\n"))
		time.Sleep(200 * time.Millisecond)

		t0 := time.Now()
		c2, err := net.DialTimeout("unix", dp.SocketPath, 2*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		c2.Write([]byte(`{"id":10,"method":"hello"}` + "\n"))
		readOneLineRaw(c2, 2*time.Second)
		c2.Write([]byte(`{"id":11,"method":"shutdown"}` + "\n"))
		_ = c2.Close()
		errW, ok := dp.wait(5 * time.Second)
		elapsed := time.Since(t0)
		if !ok || dp.exitCode() != 0 {
			t.Fatalf("%s daemon exit wrong ok=%v err=%v code=%d", which, ok, errW, dp.exitCode())
		}
		if elapsed > 900*time.Millisecond {
			t.Fatalf("%s start_daemon waited for in-flight slow call (took %v, want <900ms): point 4 busy exit violated", which, elapsed)
		}
		if !waitSocketFile(dp.SocketPath, false, 1*time.Second) {
			t.Fatalf("%s socket not removed after shutdown", which)
		}
		logB, _ := os.ReadFile(filepath.Join(env["CAVE_TOOLS_DATA_DIR"], "daemon.log"))
		if !bytes.Contains(logB, []byte("shutting down: stop requested")) {
			t.Fatalf("%s log missing shutdown reason: %s", which, string(logB))
		}
		t.Logf("SHUTDOWN_INFLIGHT %s: shutdown-to-exit=%v socketGone=true exitCode=0", which, elapsed)
	}
}

func TestSignalShutdownInFlightFastExitParity(t *testing.T) {
	for _, which := range []string{"go", "blood"} {
		for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
			name := map[syscall.Signal]string{syscall.SIGINT: "SIGINT", syscall.SIGTERM: "SIGTERM"}[sig]
			t.Run(which+"-"+name, func(t *testing.T) {
				e := newIsolatedEnv(t, "sig-if-"+which)
				env := e.With(map[string]string{"CAVE_TOOLS_DAEMON_IDLE_MS": "60000"})
				dp := startDaemonProc(t, which, env)
				c1, err := net.DialTimeout("unix", dp.SocketPath, 2*time.Second)
				if err != nil {
					t.Fatal(err)
				}
				c1.Write([]byte(`{"id":1,"method":"hello"}` + "\n"))
				readOneLineRaw(c1, 2*time.Second)
				c1.Write([]byte(fmt.Sprintf(`{"id":2,"method":"call","tool":"cave__fixture_slow","args":{"text":"x","ms":1500},"ctx":{"cwd":"/tmp"}}`) + "\n"))
				time.Sleep(200 * time.Millisecond)
				c1.Close()

				t0 := time.Now()
				if err := syscall.Kill(dp.cmd.Process.Pid, sig); err != nil {
					t.Fatal(err)
				}
				_, ok := dp.wait(5 * time.Second)
				elapsed := time.Since(t0)
				if !ok || dp.exitCode() != 0 {
					t.Fatalf("%s SIG %s exit wrong ok=%v code=%d", which, name, ok, dp.exitCode())
				}
				if elapsed > 1100*time.Millisecond {
					t.Fatalf("%s SIG %s waited for slow call: %v", which, name, elapsed)
				}
				logB, _ := os.ReadFile(strings.TrimSpace(env["CAVE_TOOLS_DATA_DIR"]) + "/daemon.log")
				if !bytes.Contains(logB, []byte("shutting down: "+name)) {
					t.Fatalf("%s log missing %s: %s", which, name, string(logB))
				}
				if !waitSocketFile(dp.SocketPath, false, 1*time.Second) {
					t.Fatalf("%s socket not removed after SIG %s", which, name)
				}
				t.Logf("SIGNAL_INFLIGHT %s %s: sig-to-exit=%v exitCode=0 socketGone=true", which, name, elapsed)
			})
		}
	}
}
