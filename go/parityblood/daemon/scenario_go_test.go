//go:build parityblood

package daemonparity

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/groobybugs/cave-tools/go/internal/daemon"
	"github.com/groobybugs/cave-tools/go/internal/runtime"
	"github.com/groobybugs/cave-tools/go/internal/types"
)

type scenarioStepOut struct {
	Op       string          `json:"op"`
	Sent     bool            `json:"sent"`
	Failed   bool            `json:"failed"`
	Error    string          `json:"error"`
	Result   json.RawMessage `json:"result"`
	Nil      bool            `json:"nil"`
	Tools    json.RawMessage `json:"tools"`
	ClientID string          `json:"clientId"`
}

func rawNull() json.RawMessage { return json.RawMessage("null") }

func baseStepOut(op string) scenarioStepOut {
	return scenarioStepOut{Op: op, Result: rawNull(), Tools: rawNull()}
}

func goClientIDShape(s string, pid int) string {
	prefix := fmt.Sprintf("%d-", pid)
	if len(s) < len(prefix) || s[:len(prefix)] != prefix {
		return "bad-prefix"
	}
	hp := s[len(prefix):]
	if len(hp) != 8 {
		return "bad-len"
	}
	for i := 0; i < len(hp); i++ {
		c := hp[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return "bad-hex"
		}
	}
	return "valid"
}

func specCallCtx(m map[string]any) *runtime.CallContext {
	if m == nil {
		return nil
	}
	if v, ok := m["null"]; ok && v == true {
		return nil
	}
	env := map[string]string{}
	if em := argMapAny(m, "env"); em != nil {
		for k, v := range em {
			s, _ := v.(string)
			env[k] = s
		}
	}
	var cpid *int
	if pv, ok := m["clientPid"]; ok && pv != nil {
		n := int(argInt64(map[string]any{"p": pv}, "p", 0))
		cpid = &n
	}
	return &runtime.CallContext{
		SessionID:        argStr(m, "sessionId"),
		Cwd:              argStr(m, "cwd"),
		Env:              env,
		ClientID:         argStr(m, "clientId"),
		ClientPID:        cpid,
		SessionNamespace: argStr(m, "sessionNamespace"),
	}
}

func specArgs(st map[string]any) map[string]any {
	if m, ok := st["args"].(map[string]any); ok {
		return m
	}
	return nil
}

func callToStepOut(op string, o daemon.CallOutcome, err error) scenarioStepOut {
	out := baseStepOut(op)
	out.Sent = o.Sent
	if err != nil {
		out.Failed = true
		out.Error = err.Error()
		return out
	}
	r := o.Result
	if r.Content == nil {
		r.Content = []types.Content{}
	}
	rb, _ := json.Marshal(r)
	out.Result = rb
	return out
}

func listToStepOut(tools []types.ToolDefinition, err error) scenarioStepOut {
	out := baseStepOut("list")
	if err != nil {
		out.Failed = true
		out.Error = err.Error()
		return out
	}
	if tools == nil {
		out.Nil = true
		return out
	}
	if len(tools) == 0 {
		out.Tools = json.RawMessage("[]")
		return out
	}
	b, _ := json.Marshal(tools)
	out.Tools = b
	return out
}

func goRunClientScenario(spec map[string]any) ([]scenarioStepOut, error) {
	clients := map[string]*daemon.DaemonClient{}
	allClients := []*daemon.DaemonClient{}
	defer func() {
		for _, c := range allClients {
			c.Close()
		}
	}()

	getClient := func(name string) *daemon.DaemonClient {
		if c, ok := clients[name]; ok {
			return c
		}
		c := daemon.NewDaemonClient()
		clients[name] = c
		allClients = append(allClients, c)
		return c
	}

	var steps []map[string]any
	if arr, ok := spec["steps"].([]any); ok {
		for _, e := range arr {
			if m, ok := e.(map[string]any); ok {
				steps = append(steps, m)
			}
		}
	}

	results := make([]scenarioStepOut, 0, len(steps))
	for _, st := range steps {
		op := argStr(st, "op")
		name := argStr(st, "name")

		switch op {
		case "new":
			c := daemon.NewDaemonClient(daemon.HelloOptions{Kind: argStr(st, "kind"), ExplicitSession: argBool(st, "explicitSession", false)})
			clients[name] = c
			allClients = append(allClients, c)
			results = append(results, baseStepOut(op))
			continue
		case "shared":
			c := daemon.GetDaemonClient(daemon.HelloOptions{Kind: argStr(st, "kind"), ExplicitSession: argBool(st, "explicitSession", false)})
			clients[name] = c
			// Note: do not append shared singleton twice to allClients close loop; Close idempotent anyway.
			allClients = append(allClients, c)
			results = append(results, baseStepOut(op))
			continue
		}

		c := getClient(name)
		switch op {
		case "client_id":
			o := baseStepOut(op)
			o.ClientID = goClientIDShape(c.ClientID(), os.Getpid())
			results = append(results, o)
		case "same_client":
			o := baseStepOut(op)
			oc := getClient(argStr(st, "other"))
			if c.ClientID() == oc.ClientID() {
				o.ClientID = "same"
			} else {
				o.ClientID = "different"
			}
			results = append(results, o)
		case "close":
			c.Close()
			results = append(results, baseStepOut(op))
		case "stop_daemon":
			o := baseStepOut(op)
			var buf bytes.Buffer
			code, err := daemon.DaemonStop(&buf)
			if err != nil {
				o.Failed = true
				o.Error = err.Error()
			}
			bm, _ := json.Marshal(map[string]any{"code": code, "out": buf.String()})
			o.Result = bm
			results = append(results, o)
		case "kill_daemon":
			o := baseStepOut(op)
			hadPid := false
			killed := false
			reply, err := refRPC("hello")
			if err == nil && reply != nil && reply.Result != nil && reply.Result.PID != nil {
				pid := int(*reply.Result.PID)
				if pid > 0 {
					hadPid = true
					if syscall.Kill(pid, syscall.SIGKILL) == nil {
						killed = true
					}
				}
			}
			bm, _ := json.Marshal(map[string]any{"killed": killed, "hadPid": hadPid})
			o.Result = bm
			results = append(results, o)
		case "sleep":
			ms := argInt64(st, "ms", 10)
			if ms < 0 {
				ms = 0
			}
			time.Sleep(time.Duration(ms) * time.Millisecond)
			results = append(results, baseStepOut(op))
		case "call":
			tool := argStr(st, "tool")
			args := specArgs(st)
			ctx, cancel := goCtxFromSpec(argMapAny(st, "ctx"))
			callCtx := specCallCtx(argMapAny(st, "call"))
			if argBool(st, "has_raw", false) {
				o, err := c.CallRaw(ctx, tool, args, json.RawMessage(argStr(st, "raw_args")), callCtx)
				results = append(results, callToStepOut(op, o, err))
			} else {
				o, err := c.Call(ctx, tool, args, callCtx)
				results = append(results, callToStepOut(op, o, err))
			}
			cancel()
		case "list":
			ctx, cancel := goCtxFromSpec(argMapAny(st, "ctx"))
			tools, err := c.List(ctx)
			results = append(results, listToStepOut(tools, err))
			cancel()
		case "call_cancel":
			tool := argStr(st, "tool")
			args := specArgs(st)
			callCtx := specCallCtx(argMapAny(st, "call"))
			mode := argStr(st, "mode")
			delayMs := argInt64(st, "delay_ms", 100)
			if mode == "deadline" {
				ctx, cancel := context.WithTimeout(context.Background(), time.Duration(delayMs)*time.Millisecond)
				o, err := c.Call(ctx, tool, args, callCtx)
				results = append(results, callToStepOut(op, o, err))
				cancel()
			} else {
				ctx, cancel := context.WithCancel(context.Background())
				type resT struct {
					o   daemon.CallOutcome
					err error
				}
				ch := make(chan resT, 1)
				go func() {
					o, err := c.Call(ctx, tool, args, callCtx)
					ch <- resT{o, err}
				}()
				if delayMs < 0 {
					delayMs = 0
				}
				time.Sleep(time.Duration(delayMs) * time.Millisecond)
				cancel()
				select {
				case rr := <-ch:
					results = append(results, callToStepOut(op, rr.o, rr.err))
				case <-time.After(8 * time.Second):
					cancel()
					return nil, fmt.Errorf("external cancel call timed out")
				}
			}
		case "parallel_calls":
			tool := argStr(st, "tool")
			baseArgs := specArgs(st)
			callCtx := specCallCtx(argMapAny(st, "call"))
			mode := argStr(st, "mode")
			varyText := argBool(st, "vary_text", false)
			n := int(argInt64(st, "n", 2))
			if n < 0 {
				n = 0
			}
			if n > 64 {
				n = 64
			}
			parOut := make([]scenarioStepOut, n)
			var wg sync.WaitGroup
			for i := 0; i < n; i++ {
				wg.Add(1)
				idx := i
				go func() {
					defer wg.Done()
					if mode == "list" {
						tools, err := c.List(context.Background())
						parOut[idx] = listToStepOut(tools, err)
						return
					}
					var av map[string]any
					if varyText {
						av = map[string]any{}
						for k, v := range baseArgs {
							av[k] = v
						}
						bt, _ := baseArgs["text"].(string)
						av["text"] = fmt.Sprintf("%s-%d", bt, idx)
					} else {
						av = baseArgs
					}
					o, err := c.Call(context.Background(), tool, av, callCtx)
					parOut[idx] = callToStepOut("call", o, err)
				}()
			}
			wg.Wait()
			for _, po := range parOut {
				if po.Result == nil {
					po.Result = rawNull()
				}
				if po.Tools == nil {
					po.Tools = rawNull()
				}
				results = append(results, po)
			}
		case "parallel_real_mix":
			work := argStr(st, "work")
			names := []string{}
			if arr, ok := st["names"].([]any); ok {
				for _, e := range arr {
					if s, ok := e.(string); ok && s != "" {
						names = append(names, s)
					}
				}
			}
			cs := make([]*daemon.DaemonClient, len(names))
			for i, nm := range names {
				cs[i] = getClient(nm)
			}
			n := int(argInt64(st, "n", 32))
			if n < 0 {
				n = 0
			}
			if n > 64 {
				n = 64
			}
			if len(cs) == 0 {
				cs = append(cs, getClient("fallback_real"))
			}
			parOut := make([]scenarioStepOut, n)
			var wg sync.WaitGroup
			for i := 0; i < n; i++ {
				wg.Add(1)
				idx := i
				go func() {
					defer wg.Done()
					c := cs[idx%len(cs)]
					var tool string
					av := map[string]any{}
					switch idx % 3 {
					case 0:
						tool = "cave__bash"
						av["command"] = fmt.Sprintf("printf 'bash-out-%d\n'", idx)
						av["description"] = fmt.Sprintf("parallel bash %d", idx)
					case 1:
						tool = "cave__read"
						av["file_path"] = filepath.Join(work, fmt.Sprintf("f%d.txt", idx))
					default:
						tool = "cave__grep"
						av["pattern"] = fmt.Sprintf("needle%d", idx%5)
						av["path"] = filepath.Join(work, "grepdir", fmt.Sprintf("g%d.txt", idx%5))
						av["literal"] = true
					}
					callCtx := &runtime.CallContext{SessionID: fmt.Sprintf("real-sess-%d", idx), Cwd: work, Env: map[string]string{"PATH": os.Getenv("PATH")}}
					o, err := c.Call(context.Background(), tool, av, callCtx)
					parOut[idx] = callToStepOut("call", o, err)
				}()
			}
			wg.Wait()
			for _, po := range parOut {
				if po.Result == nil {
					po.Result = rawNull()
				}
				if po.Tools == nil {
					po.Tools = rawNull()
				}
				results = append(results, po)
			}
		default:
			o := baseStepOut(op)
			o.Failed = true
			o.Error = "unknown scenario op"
			results = append(results, o)
		}
	}
	return results, nil
}
