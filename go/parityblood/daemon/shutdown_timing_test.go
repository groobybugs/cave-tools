//go:build parityblood

package daemonparity

import (
	"net"
	"os"
	"testing"
	"time"
)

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
		c2.Write([]byte(`{"id":1,"method":"hello"}` + "\n"))
		readOneLineRaw(c2, 2*time.Second)
		c2.Write([]byte(`{"id":2,"method":"shutdown"}` + "\n"))
		// Do not block on reply (shutdown closes conns); measure process exit and socket unlink.
		_ = c2.Close()
		errW, ok := dp.wait(5 * time.Second)
		elapsed := time.Since(t0)
		if !ok || dp.exitCode() != 0 {
			t.Fatalf("%s daemon exit wrong ok=%v err=%v code=%d", which, ok, errW, dp.exitCode())
		}
		_, statErr := os.Stat(dp.SocketPath)
		t.Logf("SHUTDOWN_INFLIGHT %s: shutdown-to-exit=%v socketGone=%v", which, elapsed, os.IsNotExist(statErr))
	}
}

func readOneLineRaw(c net.Conn, timeout time.Duration) string {
	c.SetReadDeadline(time.Now().Add(timeout))
	defer c.SetReadDeadline(time.Time{})
	buf := make([]byte, 4096)
	n, _ := c.Read(buf)
	return string(buf[:n])
}
