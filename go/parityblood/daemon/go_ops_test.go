//go:build parityblood

package daemonparity

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/groobybugs/cave-tools/go/internal/daemon"
	"github.com/groobybugs/cave-tools/go/internal/runtime"
	"github.com/groobybugs/cave-tools/go/internal/types"
)

func argStr(a map[string]any, key string) string {
	s, _ := a[key].(string)
	return s
}

func argBool(a map[string]any, key string, def bool) bool {
	if v, ok := a[key].(bool); ok {
		return v
	}
	return def
}

func argInt64(a map[string]any, key string, def int64) int64 {
	switch v := a[key].(type) {
	case float64:
		return int64(v)
	case int64:
		return v
	case json.Number:
		i, err := v.Int64()
		if err == nil {
			return i
		}
		f, err := v.Float64()
		if err == nil {
			return int64(f)
		}
	case string:
		i, err := strconv.ParseInt(v, 10, 64)
		if err == nil {
			return i
		}
	}
	return def
}

func argUint64(a map[string]any, key string, def uint64) uint64 {
	switch v := a[key].(type) {
	case float64:
		return uint64(v)
	case string:
		u, err := strconv.ParseUint(v, 10, 64)
		if err == nil {
			return u
		}
	case json.Number:
		u, err := strconv.ParseUint(v.String(), 10, 64)
		if err == nil {
			return u
		}
	}
	return def
}

func argMapSS(a map[string]any, key string) map[string]string {
	out := map[string]string{}
	if m, ok := a[key].(map[string]any); ok {
		for k, v := range m {
			s, _ := v.(string)
			out[k] = s
		}
	}
	return out
}

func quoteNoHTML(s string) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	return strings.TrimSuffix(b.String(), "\n")
}

func canonFloat(f float64) string {
	if math.IsNaN(f) {
		return `"<NaN>"`
	}
	if math.IsInf(f, 1) {
		return `"<+Inf>"`
	}
	if math.IsInf(f, -1) {
		return `"<-Inf>"`
	}
	return strconv.FormatFloat(f, 'g', -1, 64)
}

func canonValue(v any) string {
	switch t := v.(type) {
	case nil:
		return "null"
	case bool:
		if t {
			return "true"
		}
		return "false"
	case string:
		return quoteNoHTML(t)
	case float64:
		return canonFloat(t)
	case json.Number:
		f, err := t.Float64()
		if err != nil {
			return "0"
		}
		return canonFloat(f)
	case []any:
		if t == nil {
			return "null"
		}
		parts := make([]string, len(t))
		for i, e := range t {
			parts[i] = canonValue(e)
		}
		return "[" + strings.Join(parts, ",") + "]"
	case map[string]any:
		if t == nil {
			return "null"
		}
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		// sort keys by bytes
		for i := 1; i < len(keys); i++ {
			for j := i; j > 0 && keys[j] < keys[j-1]; j-- {
				keys[j], keys[j-1] = keys[j-1], keys[j]
			}
		}
		parts := make([]string, 0, len(keys))
		for _, k := range keys {
			parts = append(parts, quoteNoHTML(k)+":"+canonValue(t[k]))
		}
		return "{" + strings.Join(parts, ",") + "}"
	}
	return "null"
}

func canonicalJSON(raw []byte) string {
	if len(raw) == 0 {
		return "null"
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return "INVALID:" + string(raw)
	}
	return canonValue(v)
}

func goOpsLoop() {
	in := bufio.NewReaderSize(os.Stdin, 1024*1024)
	out := bufio.NewWriterSize(os.Stdout, 256*1024)
	for {
		line, err := in.ReadBytes('\n')
		if len(line) == 0 && err != nil {
			return
		}
		line = bytes.TrimRight(line, "\r\n")
		if len(line) > 0 {
			dec := json.NewDecoder(bytes.NewReader(line))
			dec.UseNumber()
			var req map[string]any
			var resp []byte
			if dec.Decode(&req) != nil {
				resp = []byte(`{"ok":false,"error":"invalid probe json"}`)
			} else {
				fn, _ := req["fn"].(string)
				args, _ := req["args"].(map[string]any)
				if args == nil {
					args = map[string]any{}
				}
				ok, resultRaw, errStr := goOpsDispatch(fn, args)
				if ok {
					respBytes, _ := json.Marshal(struct {
						OK     bool            `json:"ok"`
						Result json.RawMessage `json:"result"`
					}{true, resultRaw})
					resp = respBytes
				} else {
					respBytes, _ := json.Marshal(struct {
						OK    bool   `json:"ok"`
						Error string `json:"error"`
					}{false, errStr})
					resp = respBytes
				}
			}
			out.Write(resp)
			out.WriteByte('\n')
			_ = out.Flush()
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return
			}
			return
		}
	}
}

func goOpsDispatch(fn string, args map[string]any) (bool, json.RawMessage, string) {
	rawOf := func(v any) json.RawMessage {
		b, _ := json.Marshal(v)
		return b
	}
	rawStr := func(s string) json.RawMessage { return rawOf(s) }
	rawBool := func(b bool) json.RawMessage { return rawOf(b) }
	rawInt := func(n int64) json.RawMessage { return rawOf(n) }

	switch fn {
	case "daemon_enabled":
		if argBool(args, "no_arg", false) {
			return true, rawBool(daemon.DaemonEnabled()), ""
		}
		return true, rawBool(daemon.DaemonEnabled(argMapSS(args, "env"))), ""
	case "js_len":
		return true, rawInt(int64(refJsLen(argStr(args, "s")))), ""
	case "posix_clean":
		return true, rawStr(filepath.Clean(argStr(args, "p"))), ""
	case "posix_dir":
		return true, rawStr(filepath.Dir(argStr(args, "p"))), ""
	case "posix_join":
		arr, _ := args["parts"].([]any)
		parts := make([]string, 0, len(arr))
		for _, p := range arr {
			s, _ := p.(string)
			parts = append(parts, s)
		}
		return true, rawStr(filepath.Join(parts...)), ""
	case "format_fixed_f64":
		bits := argUint64(args, "bits", 0)
		return true, rawStr(strconv.FormatFloat(math.Float64frombits(bits), 'f', -1, 64)), ""
	case "format_go_g_f64":
		bits := argUint64(args, "bits", 0)
		return true, rawStr(strconv.FormatFloat(math.Float64frombits(bits), 'g', -1, 64)), ""
	case "format_mtime_ms":
		sec := argInt64(args, "sec", 0)
		nsec := argInt64(args, "nsec", 0)
		return true, rawStr(refFormatMtimeMs(time.Unix(sec, nsec))), ""
	case "parse_go_float":
		s := argStr(args, "s")
		f, err := strconv.ParseFloat(s, 64)
		res := map[string]any{"ok": err == nil, "val": json.RawMessage(canonFloat(f))}
		return true, rawOf(res), ""
	case "request_value_string":
		return true, rawStr(refRequestValueString(json.RawMessage(argStr(args, "raw")))), ""
	case "request_session_id":
		return true, rawStr(refRequestSessionID(json.RawMessage(argStr(args, "raw")))), ""
	case "request_method":
		return true, rawStr(refRequestMethod(json.RawMessage(argStr(args, "raw")))), ""
	case "request_string_ok":
		s, ok := refRequestStringOK(json.RawMessage(argStr(args, "raw")))
		res := map[string]any{"valid": ok, "value": nil}
		if ok {
			res["value"] = s
		}
		return true, rawOf(res), ""
	case "request_integer":
		n, ok := refRequestInteger(json.RawMessage(argStr(args, "raw")))
		res := map[string]any{"valid": ok, "value": nil}
		if ok {
			res["value"] = n
		}
		return true, rawOf(res), ""
	case "decode_env":
		m := refDecodeEnv(json.RawMessage(argStr(args, "raw")))
		return true, rawOf(m), ""
	case "decode_args":
		m := refDecodeArgs(json.RawMessage(argStr(args, "raw")))
		return true, json.RawMessage(canonValue(m)), ""
	case "set_env":
		arr, _ := args["env"].([]any)
		env := make([]string, 0, len(arr))
		for _, e := range arr {
			s, _ := e.(string)
			env = append(env, s)
		}
		out := refSetEnv(env, argStr(args, "key"), argStr(args, "value"))
		return true, rawOf(out), ""
	case "idle_ns":
		if argBool(args, "has_val", false) {
			_ = os.Setenv("CAVE_TOOLS_DAEMON_IDLE_MS", argStr(args, "val"))
		}
		return true, rawInt(int64(refIdleMs())), ""
	case "decode_tool_result":
		r, err := refDecodeToolResult(json.RawMessage(argStr(args, "raw")))
		wrap := map[string]any{"err": err != nil, "value": nil}
		if err == nil {
			if r.Content == nil {
				r.Content = []types.Content{}
			}
			wrap["value"] = r
		}
		return true, rawOf(wrap), ""
	case "build_id":
		s, err := daemon.BuildID()
		if err != nil {
			return false, nil, err.Error()
		}
		return true, rawStr(s), ""
	case "daemon_key":
		s, err := daemon.DaemonKey()
		if err != nil {
			return false, nil, err.Error()
		}
		return true, rawStr(s), ""
	case "ts_dist_dir":
		s, err := refTsDistDir()
		if err != nil {
			return false, nil, err.Error()
		}
		return true, rawStr(s), ""
	case "claude_config_dir":
		return true, rawStr(refClaudeConfigDir()), ""
	case "socket_dir":
		var s string
		var err error
		if argBool(args, "has_key", false) {
			s, err = daemon.SocketDir(argStr(args, "key"))
		} else {
			s, err = daemon.SocketDir()
		}
		if err != nil {
			return false, nil, err.Error()
		}
		return true, rawStr(s), ""
	case "ensure_socket_dir":
		var s string
		var err error
		if argBool(args, "has_key", false) {
			s, err = daemon.EnsureSocketDir(argStr(args, "key"))
		} else {
			s, err = daemon.EnsureSocketDir()
		}
		if err != nil {
			return false, nil, err.Error()
		}
		return true, rawStr(s), ""
	case "socket_path":
		var s string
		var err error
		if argBool(args, "has_key", false) {
			s, err = daemon.SocketPath(argStr(args, "key"))
		} else {
			s, err = daemon.SocketPath()
		}
		if err != nil {
			return false, nil, err.Error()
		}
		return true, rawStr(s), ""
	case "lock_path":
		var s string
		var err error
		if argBool(args, "has_key", false) {
			s, err = daemon.LockPath(argStr(args, "key"))
		} else {
			s, err = daemon.LockPath()
		}
		if err != nil {
			return false, nil, err.Error()
		}
		return true, rawStr(s), ""
	case "daemon_log_path":
		return true, rawStr(daemon.DaemonLogPath()), ""
	case "cli_entry_path":
		s, err := daemon.CLIEntryPath()
		if err != nil {
			return false, nil, err.Error()
		}
		return true, rawStr(s), ""
	case "daemon_status":
		var b bytes.Buffer
		code, err := daemon.DaemonStatus(&b)
		if err != nil {
			return false, nil, err.Error()
		}
		return true, rawOf(map[string]any{"code": code, "out": b.String()}), ""
	case "daemon_stop":
		var b bytes.Buffer
		code, err := daemon.DaemonStop(&b)
		if err != nil {
			return false, nil, err.Error()
		}
		return true, rawOf(map[string]any{"code": code, "out": b.String()}), ""
	case "rpc":
		method := argStr(args, "method")
		reply, err := refRPC(method)
		if err != nil {
			return false, nil, err.Error()
		}
		res := map[string]any{
			"found":         reply != nil,
			"id":            0,
			"resultPresent": false,
			"pid":           nil,
			"buildId":       nil,
			"errorPresent":  false,
			"errText":       nil,
		}
		if reply != nil {
			res["id"] = reply.ID
			res["resultPresent"] = reply.Result != nil
			res["errorPresent"] = reply.Error != nil
			if reply.Error != nil {
				res["errText"] = *reply.Error
			}
			if reply.Result != nil {
				if reply.Result.PID != nil {
					res["pid"] = *reply.Result.PID
				}
				if reply.Result.BuildID != nil {
					res["buildId"] = *reply.Result.BuildID
				}
			}
		}
		return true, rawOf(res), ""
	case "acquire_lock":
		return true, rawBool(refAcquireLock(argStr(args, "key"))), ""
	case "release_lock":
		refReleaseLock(argStr(args, "key"))
		return true, rawBool(true), ""
	case "client_scenario":
		res, err := goRunClientScenario(args)
		if err != nil {
			return false, nil, err.Error()
		}
		return true, rawOf(res), ""
	case "retry_backoff_case":
		res, errStr, ok := goRetryBackoffCase(args)
		if !ok {
			return false, nil, errStr
		}
		return true, res, ""
	case "bench":
		return runGoBenchOp(args)
	case "bench_start_cycle":
		return runGoBenchStartCycle(args)
	case "start_daemon_inproc":
		ctx, cancel := goCtxFromSpec(argMapAny(args, "ctx"))
		defer cancel()
		err := daemon.StartDaemon(ctx, fixtureTools(), fixtureCall)
		if err != nil {
			return false, nil, err.Error()
		}
		return true, rawBool(true), ""
	}
	return false, nil, "unknown go op: " + fn
}

func argMapAny(a map[string]any, key string) map[string]any {
	if m, ok := a[key].(map[string]any); ok {
		return m
	}
	return nil
}

func goCtxFromSpec(m map[string]any) (context.Context, context.CancelFunc) {
	if m == nil {
		return context.Background(), func() {}
	}
	if argBool(m, "cancelled", false) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		return ctx, func() {}
	}
	ca := int64(-1)
	if v, ok := m["cancel_after_ms"]; ok {
		ca = argInt64(m, "cancel_after_ms", -1)
		_ = v
	} else if v, ok := m["cancelAfterMs"]; ok {
		ca = argInt64(map[string]any{"x": v}, "x", -1)
	}
	if ca >= 0 {
		return context.WithTimeout(context.Background(), time.Duration(ca)*time.Millisecond)
	}
	return context.Background(), func() {}
}

// goRetryBackoffCase mirrors TestClientRetryBackoff with real daemon.NewDaemonClient.
func goRetryBackoffCase(args map[string]any) (json.RawMessage, string, bool) {
	blocked := argStr(args, "blocked_xdg")
	good := argStr(args, "good_xdg")
	client := daemon.NewDaemonClient()
	defer client.Close()
	fresh := daemon.NewDaemonClient()
	defer fresh.Close()

	mkCall := func(text string) (map[string]any, string, bool) {
		o, err := client.Call(context.Background(), "cave__fixture_echo", map[string]any{"text": text}, &runtime.CallContext{
			SessionID: "s", Cwd: "/tmp", Env: map[string]string{},
		})
		return callOutcomeMap(o, err)
	}
	mkFreshCall := func(text string) (map[string]any, string, bool) {
		o, err := fresh.Call(context.Background(), "cave__fixture_echo", map[string]any{"text": text}, &runtime.CallContext{
			SessionID: "s", Cwd: "/tmp", Env: map[string]string{},
		})
		return callOutcomeMap(o, err)
	}

	_ = os.Setenv("XDG_RUNTIME_DIR", blocked)
	first, errS, ok := mkCall("first")
	if !ok {
		return nil, errS, false
	}
	_ = os.Setenv("XDG_RUNTIME_DIR", good)
	// same client second call
	second, errS, ok := mkCall("second")
	if !ok {
		return nil, errS, false
	}
	third, errS, ok := mkFreshCall("third")
	if !ok {
		return nil, errS, false
	}
	b, _ := json.Marshal(map[string]any{"first": first, "second": second, "third": third})
	return b, "", true
}

func callOutcomeMap(o daemon.CallOutcome, err error) (map[string]any, string, bool) {
	if err != nil {
		return nil, err.Error(), false
	}
	r := o.Result
	if r.Content == nil {
		r.Content = []types.Content{}
	}
	return map[string]any{"sent": o.Sent, "result": r}, "", true
}
