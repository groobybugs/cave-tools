//go:build parityblood

package server

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type procSide struct {
	pc      *procClient
	dataDir string
}

type mcpPair struct {
	t     *testing.T
	goS   procSide
	blood procSide
}

func startSide(t *testing.T, label string, extra map[string]string) procSide {
	t.Helper()
	env := map[string]string{}
	for k, v := range extra {
		env[k] = v
	}
	var pc *procClient
	var root string
	if label == "go" {
		env["CAVE_MCP_GO_HELPER"] = "1"
		exe, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		pc, root = startProc(t, "go", exe, []string{"-test.run=^$"}, env)
	} else {
		pc, root = startProc(t, "blood", bloodProbeBin, nil, env)
	}
	t.Cleanup(func() { pc.stop() })
	return procSide{pc: pc, dataDir: filepath.Join(root, "data")}
}

func newMCPPair(t *testing.T, extra map[string]string) *mcpPair {
	t.Helper()
	return &mcpPair{t: t, goS: startSide(t, "go", extra), blood: startSide(t, "blood", extra)}
}

func (p *mcpPair) sendBoth(raw string) {
	p.t.Helper()
	if err := p.goS.pc.send(raw); err != nil {
		p.t.Fatalf("go send: %v", err)
	}
	if err := p.blood.pc.send(raw); err != nil {
		p.t.Fatalf("blood send: %v", err)
	}
}

func (p *mcpPair) recvBoth(timeout time.Duration) (string, string) {
	p.t.Helper()
	gs, gok := p.goS.pc.recv(timeout)
	bs, bok := p.blood.pc.recv(timeout)
	if !gok || !bok {
		p.t.Fatalf("timeout receiving: go ok=%v (%q) stderr=%q; blood ok=%v (%q) stderr=%q", gok, gs, p.goS.pc.errBuf.String(), bok, bs, p.blood.pc.errBuf.String())
	}
	return gs, bs
}

func (p *mcpPair) step(raw string) string {
	p.t.Helper()
	p.sendBoth(raw)
	gs, bs := p.recvBoth(3 * time.Second)
	if gs != bs {
		p.t.Fatalf("response mismatch for %s\n go:    %s\n blood: %s", raw, gs, bs)
	}
	return gs
}

func (p *mcpPair) expectLines(n int, raw string) []string {
	p.t.Helper()
	p.sendBoth(raw)
	out := make([]string, 0, n)
	for i := 0; i < n; i++ {
		gs, bs := p.recvBoth(3 * time.Second)
		if gs != bs {
			p.t.Fatalf("message %d mismatch for %s\n go:    %s\n blood: %s", i, raw, gs, bs)
		}
		out = append(out, gs)
	}
	return out
}

func (p *mcpPair) initLegacy(version string) string {
	p.t.Helper()
	p.sendBoth(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"` + version + `","capabilities":{},"clientInfo":{"name":"c","version":"1"}}}`)
	gs, bs := p.recvBoth(3 * time.Second)
	if gs != bs {
		p.t.Fatalf("initialize mismatch\n go:    %s\n blood: %s", gs, bs)
	}
	return gs
}

func (p *mcpPair) waitBoth(timeout time.Duration) (int, string) {
	p.t.Helper()
	type res struct {
		code int
		err  string
	}
	ch := make(chan res, 1)
	go func() {
		code, se := p.goS.pc.closeStdinAndWait(timeout)
		ch <- res{code, se}
	}()
	bc, be := p.blood.pc.closeStdinAndWait(timeout)
	gr := <-ch
	if gr.code != bc {
		p.t.Fatalf("exit code mismatch: go=%d blood=%d\n go stderr=%q\n blood stderr=%q", gr.code, bc, gr.err, be)
	}
	return bc, be
}

func (p *mcpPair) finishClean() {
	p.t.Helper()
	p.closeBothWait()
	if gs := p.goS.pc.errBuf.String(); gs != bootLine+"\n" {
		p.t.Fatalf("go stderr = %q, want boot line", gs)
	}
	if bs := p.blood.pc.errBuf.String(); bs != bootLine+"\n" {
		p.t.Fatalf("blood stderr = %q, want boot line", bs)
	}
}

func (p *mcpPair) closeBothWait() (int, string) {
	p.t.Helper()
	bcode, berr := p.blood.pc.closeStdinAndWait(5 * time.Second)
	_ = p.goS.pc.stdin.Close()
	select {
	case err := <-p.goS.pc.done:
		p.goS.pc.stopped = true
		code := 0
		if err != nil {
			if ee, ok := err.(*exec.ExitError); ok {
				code = ee.ExitCode()
			} else {
				code = -1
			}
		}
		if code != bcode {
			p.t.Fatalf("exit code mismatch: go=%d blood=%d", code, bcode)
		}
		return code, berr
	case <-time.After(5 * time.Second):
		_ = p.goS.pc.cmd.Process.Kill()
		<-p.goS.pc.done
		p.goS.pc.stopped = true
		p.t.Fatalf("go helper did not exit; blood code=%d", bcode)
		return -1, berr
	}
}

func compareRawLine(t *testing.T, label, goLine, bloodLine string) {
	t.Helper()
	if goLine != bloodLine {
		t.Fatalf("%s mismatch\n go:    %s\n blood: %s", label, goLine, bloodLine)
	}
}

func waitForLine(t *testing.T, pc *procClient, timeout time.Duration) string {
	t.Helper()
	line, ok := pc.recv(timeout)
	if !ok {
		t.Fatalf("%s timed out; stderr=%q", pc.label, pc.errBuf.String())
	}
	return line
}

func startRawPair(t *testing.T, extra map[string]string) *mcpPair {
	t.Helper()
	return newMCPPair(t, extra)
}

func rawFatalCase(t *testing.T, name string, input []byte, extra map[string]string, explicit map[string]bool) {
	t.Helper()
	p := newMCPPair(t, extra)
	// Write all bytes, then close stdin and collect stdout + exit status.
	if err := p.goS.pc.writeRaw(input); err != nil {
		t.Fatalf("%s go write: %v", name, err)
	}
	if err := p.blood.pc.writeRaw(input); err != nil {
		t.Fatalf("%s blood write: %v", name, err)
	}
	time.Sleep(20 * time.Millisecond)
	gc, ge := p.goS.pc.closeStdinAndWait(4 * time.Second)
	bc, be := p.blood.pc.closeStdinAndWait(4 * time.Second)
	gout := drainLines(p.goS.pc)
	bout := drainLines(p.blood.pc)
	if gc != bc {
		t.Fatalf("%s exit codes: go=%d blood=%d\n go stderr=%q\n blood stderr=%q", name, gc, bc, ge, be)
	}
	if strings.Join(gout, "\n") != strings.Join(bout, "\n") {
		t.Fatalf("%s stdout differs\n go=%q\n blood=%q", name, gout, bout)
	}
	gl := strings.Split(strings.TrimRight(ge, "\n"), "\n")
	bl := strings.Split(strings.TrimRight(be, "\n"), "\n")
	if len(gl) == 0 || gl[0] != bootLine {
		t.Fatalf("%s go stderr first line = %q", name, ge)
	}
	if len(bl) == 0 || bl[0] != bootLine {
		t.Fatalf("%s blood stderr first line = %q", name, be)
	}
	if explicit[name] {
		// Panic stack trace wording differs by construction; both must report a panic.
		if len(gl) < 2 || !strings.Contains(gl[1], "panic") {
			t.Fatalf("%s go stderr missing panic: %q", name, ge)
		}
		if len(bl) < 2 || !strings.Contains(bl[1], "panic") {
			t.Fatalf("%s blood stderr missing panic: %q", name, be)
		}
		return
	}
	if ge != be {
		t.Fatalf("%s stderr differs\n go:    %q\n blood: %q", name, ge, be)
	}
}

func drainLines(pc *procClient) []string {
	out := []string{}
	for {
		s, ok := pc.recv(10 * time.Millisecond)
		if !ok {
			return out
		}
		out = append(out, s)
	}
}
