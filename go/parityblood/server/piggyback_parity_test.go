//go:build parityblood

package server

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"
	"time"
)

var reJobIDLine = regexp.MustCompile(`jobId: ([0-9a-z]+)`)

func contentTexts(t *testing.T, line string) []string {
	t.Helper()
	var msg struct {
		Result struct {
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(line), &msg); err != nil {
		t.Fatalf("parse result content %q: %v", line, err)
	}
	texts := make([]string, len(msg.Result.Content))
	for i, block := range msg.Result.Content {
		if block.Type != "text" {
			t.Fatalf("content block %d type = %q, want text", i, block.Type)
		}
		texts[i] = block.Text
	}
	return texts
}

type piggybackResult struct {
	side       *side
	status     procStatus
	stderr     string
	transcript []string
}

func runPiggybackSide(t *testing.T, label, binary string) piggybackResult {
	t.Helper()
	s := newSide(t, label, binary)
	note := s.writeCWD("note.txt", "hello piggy\n")
	p := startServer(t, s, []string{"mcp"}, nil)
	var transcript []string
	transcript = append(transcript, p.initialize(t))
	meta := map[string]any{"sessionID": "s1"}

	startLine := sendCall(t, p, &transcript, 2, "cave__bash_start", map[string]any{
		"command":     "printf piggy-output; exit 0",
		"description": "piggyback parity job",
	}, meta)
	match := reJobIDLine.FindStringSubmatch(startLine)
	if match == nil {
		t.Fatalf("%s bash_start response has no jobId: %s", label, startLine)
	}
	jobID := match[1]
	waitJobFinished(t, s, jobID)

	nextLine := sendCall(t, p, &transcript, 3, "cave__read", map[string]any{"file_path": note}, meta)
	nextTexts := contentTexts(t, nextLine)
	if len(nextTexts) != 2 {
		t.Fatalf("%s next call content blocks = %#v, want result + piggyback", label, nextTexts)
	}
	if nextTexts[0] != "hello piggy\n" {
		t.Fatalf("%s read text = %q", label, nextTexts[0])
	}
	if !strings.Contains(nextTexts[1], "[cave-job completed]") ||
		!strings.Contains(nextTexts[1], "exited with exit code 0") ||
		!strings.Contains(nextTexts[1], "piggy-output") {
		t.Fatalf("%s piggyback block = %q", label, nextTexts[1])
	}

	laterLine := sendCall(t, p, &transcript, 4, "cave__read", map[string]any{"file_path": note}, meta)
	laterTexts := contentTexts(t, laterLine)
	if len(laterTexts) != 1 || strings.Contains(laterTexts[0], "[cave-job completed]") {
		t.Fatalf("%s piggyback repeated on later call: %#v", label, laterTexts)
	}

	_ = p.closeStdin()
	status := p.waitExit(t, 5*time.Second)
	transcript = append(transcript, p.allLines()...)
	return piggybackResult{side: s, status: status, stderr: p.stderr(), transcript: transcript}
}

func TestFinishedJobPiggybackOnceParity(t *testing.T) {
	goRes := runPiggybackSide(t, "go", goBin)
	bloodRes := runPiggybackSide(t, "blood", bloodBin)
	compareStatus(t, "status", goRes.status, bloodRes.status)
	compareText(t, "stderr", goRes.side, bloodRes.side, goRes.stderr, bloodRes.stderr)
	compareStringSlices(t, "stdout", goRes.side, bloodRes.side, goRes.transcript, bloodRes.transcript)
}
