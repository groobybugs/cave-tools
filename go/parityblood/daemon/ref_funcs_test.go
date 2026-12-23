//go:build parityblood

package daemonparity

// Verbatim copies of unexported Go functions in go/internal/daemon so parity tests can
// compare them directly without editing go/internal. Exported functions are always
// called from the real daemon package, never from these copies.

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/groobybugs/cave-tools/go/internal/daemon"
	"github.com/groobybugs/cave-tools/go/internal/jsjson"
	"github.com/groobybugs/cave-tools/go/internal/jsre"
	"github.com/groobybugs/cave-tools/go/internal/types"
)

const refDistDirEnv = "CAVE_TOOLS_GO_DIST_DIR"

// go/internal/daemon/server.go idleMs
func refIdleMs() time.Duration {
	const defaultIdleMS = 10 * 60 * 1000
	raw := jsre.Trim(os.Getenv("CAVE_TOOLS_DAEMON_IDLE_MS"))
	value, err := strconv.ParseFloat(raw, 64)
	if err == nil && !math.IsNaN(value) && !math.IsInf(value, 0) && value > 0 {
		return time.Duration(value * float64(time.Millisecond))
	}
	return defaultIdleMS * time.Millisecond
}

// go/internal/daemon/server.go requestMethod..decodeEnv
func refRequestMethod(raw json.RawMessage) string {
	value, ok := refRequestStringOK(raw)
	if !ok {
		return "\x00"
	}
	return value
}

func refRequestString(raw json.RawMessage) string {
	value, _ := refRequestStringOK(raw)
	return value
}

func refRequestStringOK(raw json.RawMessage) (string, bool) {
	if len(raw) == 0 {
		return "", false
	}
	var value string
	if json.Unmarshal(raw, &value) != nil {
		return "", false
	}
	return value, true
}

func refRequestInteger(raw json.RawMessage) (int, bool) {
	if len(raw) == 0 {
		return 0, false
	}
	value, err := strconv.ParseFloat(string(raw), 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) || value != math.Trunc(value) {
		return 0, false
	}
	return int(value), true
}

func refRequestValueString(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return "undefined"
	}
	var value any
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.UseNumber()
	if decoder.Decode(&value) != nil {
		return "undefined"
	}
	switch typed := value.(type) {
	case string:
		return typed
	case bool:
		return strconv.FormatBool(typed)
	case json.Number:
		return typed.String()
	default:
		return string(raw)
	}
}

func refRequestSessionID(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return "default"
	}
	return refRequestValueString(raw)
}

func refDecodeArgs(raw json.RawMessage) map[string]any {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	parsed, err := jsjson.Parse(string(raw))
	if err != nil {
		return nil
	}
	args, ok := parsed.(map[string]any)
	if !ok {
		return nil
	}
	return args
}

func refDecodeEnv(raw json.RawMessage) map[string]string {
	env := map[string]string{}
	if len(raw) == 0 || string(raw) == "null" {
		return env
	}
	var values map[string]string
	if json.Unmarshal(raw, &values) == nil && values != nil {
		return values
	}
	return env
}

// go/internal/daemon/paths.go jsLen, claudeConfigDir, formatMtimeMs
func refJsLen(s string) int {
	n := 0
	for _, r := range s {
		if r > 0xFFFF {
			n += 2
		} else {
			n++
		}
	}
	return n
}

func refClaudeConfigDir() string {
	if dir := os.Getenv("CLAUDE_CONFIG_DIR"); dir != "" {
		return dir
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".claude")
}

func refFormatMtimeMs(t time.Time) string {
	ms := float64(t.Unix())*1000 + float64(t.Nanosecond())/1e6
	return strconv.FormatFloat(ms, 'f', -1, 64)
}

// go/internal/daemon/paths_unix.go nodeTmpDir
func refNodeTmpDir() string {
	for _, name := range []string{"TMPDIR", "TMP", "TEMP", "TEMPDIR"} {
		path := os.Getenv(name)
		if path == "" {
			continue
		}
		if len(path) > 1 && strings.HasSuffix(path, "/") {
			path = path[:len(path)-1]
		}
		return path
	}
	return "/tmp"
}

// go/internal/daemon/paths.go tsDistDir + helpers
func refTsDistDir() (string, error) {
	if hinted := os.Getenv(refDistDirEnv); hinted != "" && refIsDirectory(hinted) {
		return hinted, nil
	}
	var starts []string
	if exe, err := os.Executable(); err == nil {
		starts = append(starts, filepath.Dir(exe))
	}
	if cwd, err := os.Getwd(); err == nil {
		starts = append(starts, cwd)
	}
	seen := make(map[string]struct{}, len(starts))
	for _, start := range starts {
		for dir := start; ; dir = filepath.Dir(dir) {
			if _, ok := seen[dir]; ok {
				break
			}
			seen[dir] = struct{}{}
			dist := filepath.Join(dir, "dist")
			if refIsDirectory(dist) && refIsFile(filepath.Join(dir, "package.json")) {
				return dist, nil
			}
			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}
		}
	}
	return "", fmt.Errorf("dist directory not found")
}

func refIsDirectory(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func refIsFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

// go/internal/daemon/client.go setEnv, errorResult, decodeToolResult
func refSetEnv(env []string, key, value string) []string {
	prefix := key + "="
	out := make([]string, 0, len(env)+1)
	for _, entry := range env {
		if !strings.HasPrefix(entry, prefix) {
			out = append(out, entry)
		}
	}
	return append(out, prefix+value)
}

func refErrorResult(text string) types.ToolResult {
	return types.ToolResult{
		Content: []types.Content{types.Text(text)},
		IsError: true,
	}
}

func refDecodeToolResult(raw json.RawMessage) (types.ToolResult, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return types.ToolResult{}, nil
	}
	var envelope struct {
		Content []json.RawMessage `json:"content"`
		IsError bool              `json:"isError"`
		Meta    map[string]any    `json:"_meta"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return types.ToolResult{}, err
	}
	result := types.ToolResult{IsError: envelope.IsError, Meta: envelope.Meta}
	for _, block := range envelope.Content {
		var head struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal(block, &head); err != nil {
			return types.ToolResult{}, err
		}
		switch head.Type {
		case "text":
			var text types.TextContent
			if err := json.Unmarshal(block, &text); err != nil {
				return types.ToolResult{}, err
			}
			result.Content = append(result.Content, text)
		case "image":
			var image types.ImageContent
			if err := json.Unmarshal(block, &image); err != nil {
				return types.ToolResult{}, err
			}
			result.Content = append(result.Content, image)
		case "resource":
			var resource types.ResourceContent
			if err := json.Unmarshal(block, &resource); err != nil {
				return types.ToolResult{}, err
			}
			result.Content = append(result.Content, resource)
		default:
			return types.ToolResult{}, fmt.Errorf("daemon: unsupported content type %q", head.Type)
		}
	}
	return result, nil
}

// go/internal/daemon/client.go acquireLock, releaseLock
const refStaleLockMS = 10_000

func refAcquireLock(key string) bool {
	file, err := daemon.LockPath(key)
	if err != nil {
		return false
	}
	for attempt := 0; attempt < 2; attempt++ {
		fd, err := os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			fmt.Fprintf(fd, "%d %d", os.Getpid(), time.Now().UnixMilli())
			fd.Close()
			return true
		}
		if !errors.Is(err, fs.ErrExist) {
			return false
		}
		info, statErr := os.Stat(file)
		if statErr != nil {
			continue
		}
		if time.Since(info.ModTime()) > refStaleLockMS*time.Millisecond {
			os.Remove(file)
			continue
		}
		return false
	}
	return false
}

func refReleaseLock(key string) {
	file, err := daemon.LockPath(key)
	if err != nil {
		return
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return
	}
	owner := strings.SplitN(string(raw), " ", 2)[0]
	if owner == strconv.Itoa(os.Getpid()) {
		os.Remove(file)
	}
}

// go/internal/daemon/control.go rpc (dialDaemon = net.DialTimeout("unix", path, timeout))
type refRPCResult struct {
	PID     *int64  `json:"pid"`
	BuildID *string `json:"buildId"`
}

type refRPCReply struct {
	ID     int           `json:"id"`
	Result *refRPCResult `json:"result"`
	Error  *string       `json:"error"`
}

func refWriteJSONLine(w io.Writer, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	_, err = w.Write(raw)
	return err
}

func refRPC(method string) (*refRPCReply, error) {
	const rpcTimeout = 2 * time.Second
	path, err := daemon.SocketPath()
	if err != nil {
		return nil, err
	}
	conn, err := net.DialTimeout("unix", path, rpcTimeout)
	if err != nil {
		return nil, nil
	}
	defer conn.Close()

	wantID := 1
	if method != "hello" {
		wantID = 2
	}

	replies := make(chan *refRPCReply, 1)
	go func() {
		hello := struct {
			ID        int    `json:"id"`
			Method    string `json:"method"`
			ClientPID int    `json:"clientPid"`
		}{ID: 1, Method: "hello", ClientPID: os.Getpid()}
		if err := refWriteJSONLine(conn, hello); err != nil {
			replies <- nil
			return
		}
		if method != "hello" {
			request := struct {
				ID     int    `json:"id"`
				Method string `json:"method"`
			}{ID: 2, Method: method}
			if err := refWriteJSONLine(conn, request); err != nil {
				replies <- nil
				return
			}
		}
		scanner := bufio.NewScanner(conn)
		scanner.Buffer(make([]byte, 0, 64*1024), 64*1024*1024)
		for scanner.Scan() {
			var msg refRPCReply
			if json.Unmarshal(scanner.Bytes(), &msg) != nil {
				continue
			}
			if msg.ID == wantID {
				replies <- &msg
				return
			}
		}
		replies <- nil
	}()

	select {
	case reply := <-replies:
		return reply, nil
	case <-time.After(rpcTimeout):
		conn.Close()
		return nil, nil
	}
}
