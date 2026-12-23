//go:build parityblood

package daemonparity

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"time"

	"github.com/groobybugs/cave-tools/go/internal/daemon"
	"github.com/groobybugs/cave-tools/go/internal/runtime"
)

func runGoBenchOp(args map[string]any) (bool, json.RawMessage, string) {
	op := argStr(args, "op")
	payload := argStr(args, "payload")
	iters := int(argInt64(args, "iters", 10))
	envKey := argStr(args, "env_key")
	if envKey != "" {
		_ = os.Setenv(envKey, payload)
	}
	if iters <= 0 {
		b, _ := json.Marshal(map[string]any{"ns": int64(0), "iters": iters, "sum": uint64(0)})
		return true, b, ""
	}

	var checksum uint64
	measure := func(fn func(int)) time.Duration {
		start := time.Now()
		for i := 0; i < iters; i++ {
			fn(i)
		}
		return time.Since(start)
	}

	nsDur := time.Duration(0)
	switch op {
	case "fixture_tools":
		nsDur = measure(func(int) { ts := fixtureTools(); checksum += uint64(len(ts)) })
	case "cancel_is_cancelled":
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		start := time.Now()
		for i := 0; i < iters; i++ {
			if ctx.Err() != nil {
				checksum++
			}
		}
		nsDur = time.Since(start)
	case "run_command":
		sz := len(payload)
		cmdStr := fmt.Sprintf("head -c %d /dev/zero | tr '\\0' 'x'", sz)
		opts := runtime.RunCommandOptions{MaxBytes: int64(sz) + 65536, MaxLines: 100000}
		_, _ = runtime.RunCommand(context.Background(), cmdStr, opts)
		start := time.Now()
		for i := 0; i < iters; i++ {
			r, err := runtime.RunCommand(context.Background(), cmdStr, opts)
			if err == nil {
				checksum += uint64(len(r.Output))
			}
		}
		nsDur = time.Since(start)
	case "cancel_inflight":
		// No exported Go equivalent; measure no-op baseline on client handle.
		c := daemon.NewDaemonClient()
		defer c.Close()
		nsDur = measure(func(int) { checksum++ })
	case "client_call", "client_call_raw", "client_list":
		c := daemon.NewDaemonClient()
		argsMap := map[string]any{"text": payload}
		rawArg := payload
		if rawArg == "" {
			rawArg = `{"text":"warm"}`
		}
		bg := context.Background()
		cc := &runtime.CallContext{SessionID: "bench", Cwd: "/tmp", Env: map[string]string{}}
		// Warm up outside timing
		if op == "client_call" {
			_, _ = c.Call(bg, "cave__fixture_echo", argsMap, cc)
		} else if op == "client_call_raw" {
			if len(payload) == 0 || payload[0] != '{' {
				rawArg = `{"text":"warm"}`
			}
			_, _ = c.CallRaw(bg, "cave__fixture_echo", argsMap, json.RawMessage(rawArg), cc)
		} else {
			_, _ = c.List(bg)
		}
		start := time.Now()
		for i := 0; i < iters; i++ {
			if op == "client_call" {
				o, _ := c.Call(bg, "cave__fixture_echo", argsMap, cc)
				checksum += uint64(len(o.Result.Content))
			} else if op == "client_call_raw" {
				o, _ := c.CallRaw(bg, "cave__fixture_echo", argsMap, json.RawMessage(rawArg), cc)
				checksum += uint64(len(o.Result.Content))
			} else {
				t, _ := c.List(bg)
				checksum += uint64(len(t))
			}
		}
		nsDur = time.Since(start)
		c.Close()
		b, _ := json.Marshal(map[string]any{"ns": nsDur.Nanoseconds(), "iters": iters, "sum": checksum})
		return true, b, ""
	case "new_daemon_client":
		nsDur = measure(func(int) {
			c := daemon.NewDaemonClient()
			checksum += uint64(len(c.ClientID()))
			c.Close()
		})
	case "get_daemon_client":
		nsDur = measure(func(int) {
			c := daemon.GetDaemonClient()
			checksum += uint64(len(c.ClientID()))
		})
	case "client_id":
		c := daemon.NewDaemonClient()
		defer c.Close()
		nsDur = measure(func(int) { checksum += uint64(len(c.ClientID())) })
	case "client_close":
		c := daemon.NewDaemonClient()
		defer c.Close()
		nsDur = measure(func(int) { c.Close(); checksum++ })
	case "build_id":
		nsDur = measure(func(int) { s, _ := daemon.BuildID(); checksum += uint64(len(s)) })
	case "daemon_key":
		nsDur = measure(func(int) { s, _ := daemon.DaemonKey(); checksum += uint64(len(s)) })
	case "socket_dir":
		nsDur = measure(func(int) { s, _ := daemon.SocketDir(payload); checksum += uint64(len(s)) })
	case "ensure_socket_dir":
		nsDur = measure(func(int) { s, _ := daemon.EnsureSocketDir(payload); checksum += uint64(len(s)) })
	case "socket_path":
		nsDur = measure(func(int) { s, _ := daemon.SocketPath(payload); checksum += uint64(len(s)) })
	case "lock_path":
		nsDur = measure(func(int) { s, _ := daemon.LockPath(payload); checksum += uint64(len(s)) })
	case "daemon_log_path":
		nsDur = measure(func(int) { s := daemon.DaemonLogPath(); checksum += uint64(len(s)) })
	case "cli_entry_path":
		nsDur = measure(func(int) { s, _ := daemon.CLIEntryPath(); checksum += uint64(len(s)) })
	case "daemon_enabled":
		m := map[string]string{"CAVE_TOOLS_DAEMON": payload}
		nsDur = measure(func(int) {
			if daemon.DaemonEnabled(m) {
				checksum++
			}
		})
	case "daemon_status":
		var buf stringsBuilderDiscard
		nsDur = measure(func(int) {
			_, _ = daemon.DaemonStatus(&buf.w)
			checksum += uint64(buf.w.Len())
			buf.w.Reset()
		})
	case "daemon_stop":
		var buf stringsBuilderDiscard
		nsDur = measure(func(int) {
			_, _ = daemon.DaemonStop(&buf.w)
			checksum += uint64(buf.w.Len())
			buf.w.Reset()
		})
	}

	b, _ := json.Marshal(map[string]any{"ns": nsDur.Nanoseconds(), "iters": iters, "sum": checksum})
	return true, b, ""
}

type stringsBuilderDiscard struct {
	w bytes.Buffer
}

var _ = io.Discard

func runGoBenchStartCycle(args map[string]any) (bool, json.RawMessage, string) {
	iters := int(argInt64(args, "iters", 5))
	sp := computeSocketPathLocal()
	oneCycle := func() {
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- daemon.StartDaemon(ctx, fixtureTools(), fixtureCall) }()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			c, err := net.DialTimeout("unix", sp, 20*time.Millisecond)
			if err == nil {
				c.Close()
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		_, _ = daemon.DaemonStop(io.Discard)
		<-done
		cancel()
	}
	oneCycle()
	start := time.Now()
	var sum uint64
	for i := 0; i < iters; i++ {
		oneCycle()
		sum++
	}
	ns := time.Since(start).Nanoseconds()
	b, _ := json.Marshal(map[string]any{"ns": ns, "iters": iters, "sum": sum})
	return true, b, ""
}

func computeSocketPathLocal() string {
	p, _ := daemon.SocketPath()
	return p
}
