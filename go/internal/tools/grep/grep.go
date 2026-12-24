// Package grep ports src/tools/grep.ts: the cave__grep tool.
package grep

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/groobybugs/cave-tools/go/internal/compression"
	"github.com/groobybugs/cave-tools/go/internal/jsre"
	rt "github.com/groobybugs/cave-tools/go/internal/runtime"
	"github.com/groobybugs/cave-tools/go/internal/tools"
	"github.com/groobybugs/cave-tools/go/internal/types"
)

// port of src/tools/grep.ts:DEFAULT_LIMIT
const defaultLimit = 100

// port of src/tools/grep.ts:PER_FILE_LINE_CAP
const perFileLineCap = 10

// Tool is the cave__grep MCP definition.
var Tool = types.ToolDefinition{
	Name:        "cave__grep",
	Annotations: json.RawMessage(`{"readOnlyHint":true}`),
	Description: "Use instead of Grep (ripgrep) to search file contents; respects .gitignore, caps hits per file, and trims output to a budget. Use cave__find for file paths/names, not content search. pattern is a regex by default; set literal=true for literal text (metacharacters are not escaped automatically).",
	InputSchema: json.RawMessage(`{"type":"object","properties":{"pattern":{"type":"string","description":"Regex by default; literal text with literal=true"},"path":{"type":"string","description":"File or directory to search (default: cwd)"},"glob":{"type":"string","description":"File filter, e.g. '*.ts'"},"ignoreCase":{"type":"boolean","description":"Case-insensitive search"},"literal":{"type":"boolean","description":"Treat pattern as literal text, not regex"},"context":{"type":"number","description":"Lines around each match"},"limit":{"type":"number","description":"Max matches (default 100)"},"edit_refs":{"type":"boolean","description":"Tag each match with a range_checksum for cave__edit, so it can be edited without a read."}},"required":["pattern"]}`),
	Handler:     handle,
}

// handle is the cave__grep handler.
// port of src/tools/grep.ts:grepTool.handler
func handle(ctx context.Context, args map[string]any) (types.ToolResult, error) {
	rawPattern, hasPattern := args["pattern"]
	if !hasPattern || rawPattern == nil || jsre.Trim(jsString(rawPattern)) == "" {
		return errorResult("Error: pattern must be a non-empty string"), nil
	}
	pattern := jsString(rawPattern)
	searchDir := "."
	if raw, ok := args["path"]; ok && jsTruthy(raw) {
		searchDir = jsString(raw)
	}
	globArg := any(nil)
	if raw, ok := args["glob"]; ok && raw != nil {
		globArg = raw
	} else if raw, ok := args["include"]; ok {
		globArg = raw
	}
	glob := ""
	if globArg != nil && jsTruthy(globArg) {
		glob = jsString(globArg)
	}
	ignoreCase := false
	if raw, present := args["ignoreCase"]; present {
		ignoreCase = raw == true
	} else if raw, present := args["caseSensitive"]; present {
		ignoreCase = raw == false
	}
	literal := isTrue(args["literal"])
	contextValue := 0.0
	if raw, ok := args["context"]; ok {
		if number, isNumber := numberValue(raw); isNumber && number > 0 {
			contextValue = number
		}
	}
	effectiveLimit := float64(defaultLimit)
	if raw, ok := args["limit"]; ok && raw != nil {
		effectiveLimit = jsNumber(raw)
	}
	effectiveLimit = math.Max(1, effectiveLimit)

	searchPath := resolvePath(rt.GetCwd(ctx), searchDir)
	info, err := os.Stat(searchPath)
	if err != nil {
		return errorResult("Path not found: " + searchPath + ". Check path, or use cave__find to locate files."), nil
	}
	isDirectory := info.IsDir()

	cwd := searchPath
	file := ""
	if !isDirectory {
		cwd = filepath.Dir(searchPath)
		file = filepath.Base(searchPath)
	}
	result, err := rt.RgGrep(ctx, rt.RgGrepInput{
		Cwd:        cwd,
		Pattern:    pattern,
		File:       file,
		Include:    glob,
		Limit:      effectiveLimit,
		IgnoreCase: ignoreCase,
		Literal:    literal,
	})
	if err != nil {
		message := err.Error()
		lower := strings.ToLower(message)
		hint := ""
		if strings.Contains(lower, "regex parse error") || strings.Contains(lower, "error parsing regex") {
			hint = "\nHint: pattern is regex by default; set literal=true to search literal text, or use cave__find for file paths."
		}
		return errorResult("Error: " + message + hint), nil
	}
	truncated := result.Truncated
	matchesPath := cwd
	if isDirectory {
		matchesPath = searchPath
	}
	output, full := formatMatches(result.Matches, cwd, matchesPath, contextValue, truncated, effectiveLimit, isTrue(args["edit_refs"]))

	if output == "" {
		return textResult("No matches found"), nil
	}

	compressed := compression.ApplyBudget(ctx, output, "grep")
	handle := compression.ArchiveHandle(full, compressed, "grep:"+pattern)
	return textResult(compressed + handle), nil
}

// formatter accumulates formatMatches' output lines and its per-file cap.
// port of src/tools/grep.ts:formatMatches (pushLine / flushOverflow closures)
type formatter struct {
	outputLines    []string
	allLines       []string
	linesTruncated bool
	currentFile    string
	fileLineCount  int
	fileOverflow   int
}

// flushOverflow emits the "+N more in <file>" marker for the current file.
func (f *formatter) flushOverflow() {
	if f.fileOverflow > 0 && f.currentFile != "" {
		f.outputLines = append(f.outputLines, "+"+strconv.Itoa(f.fileOverflow)+" more in "+f.currentFile)
	}
}

// pushLine records a line for the archive and (up to the per-file cap) for the
// shown output.
func (f *formatter) pushLine(relative, line string) {
	f.allLines = append(f.allLines, line)
	if relative != f.currentFile {
		f.flushOverflow()
		f.currentFile = relative
		f.fileLineCount = 0
		f.fileOverflow = 0
	}
	if f.fileLineCount >= perFileLineCap {
		f.fileOverflow++
		return
	}
	f.fileLineCount++
	f.outputLines = append(f.outputLines, line)
}

// formatMatches renders matches with context windows and the per-file cap.
// port of src/tools/grep.ts:formatMatches
func formatMatches(matches []rt.GrepMatch, cwd, searchPath string, contextValue float64, truncated bool, effectiveLimit float64, editRefs bool) (string, string) {
	if len(matches) == 0 {
		return "", ""
	}
	f := &formatter{
		outputLines: []string{},
		allLines:    []string{},
	}
	linesCache := map[string][]string{}
	refCache := map[string]*grepRefLines{}

	for _, match := range matches {
		absolute := resolvePath(cwd, match.Path)
		relative := relativePath(searchPath, absolute)
		if relative == "" {
			relative = filepath.Base(absolute)
		}
		if contextValue == 0 {
			if strings.Contains(match.Text, "...") {
				f.linesTruncated = true
			}
			lineNumber := strconv.FormatInt(match.Line, 10)
			rendered := relative + ":" + lineNumber + ": " + match.Text
			if editRefs {
				if sum := grepRefForFile(absolute, refCache).checksum(int(match.Line), match.Text, 2000); sum != "" {
					rendered = relative + ":" + lineNumber + " [" + sum + "]: " + match.Text
				}
			}
			f.pushLine(relative, rendered)
			continue
		}
		lines, cached := linesCache[absolute]
		if !cached {
			loaded, err := rt.ReadWindowLines(absolute)
			if err != nil {
				lineNumber := strconv.FormatInt(match.Line, 10)
				rendered := relative + ":" + lineNumber + ": " + match.Text
				if editRefs {
					if sum := grepRefForFile(absolute, refCache).checksum(int(match.Line), match.Text, 2000); sum != "" {
						rendered = relative + ":" + lineNumber + " [" + sum + "]: " + match.Text
					}
				}
				f.pushLine(relative, rendered)
				continue
			}
			lines = loaded
			linesCache[absolute] = lines
		}
		for _, item := range rt.LineWindowFromLines(lines, float64(match.Line), contextValue) {
			if strings.Contains(item.Text, "... (truncated)") {
				f.linesTruncated = true
			}
			lineNumber := jsNumberString(item.Line)
			if item.Match {
				rendered := relative + ":" + lineNumber + ": " + item.Text
				if editRefs {
					ln := int(item.Line)
					if float64(ln) == item.Line {
						if sum := grepRefForFile(absolute, refCache).checksum(ln, item.Text, 500); sum != "" {
							rendered = relative + ":" + lineNumber + " [" + sum + "]: " + item.Text
						}
					}
				}
				f.pushLine(relative, rendered)
			} else {
				f.pushLine(relative, relative+"-"+lineNumber+"- "+item.Text)
			}
		}
	}
	f.flushOverflow()

	output := compression.CollapseRepetition(strings.Join(f.outputLines, "\n"))
	full := strings.Join(f.allLines, "\n")
	notices := make([]string, 0, 2)
	if truncated {
		notices = append(notices, jsNumberString(effectiveLimit)+" matches limit. Use limit="+
			jsNumberString(effectiveLimit*2)+" for more, or refine pattern")
	}
	if f.linesTruncated {
		notices = append(notices, "Some lines truncated. Use cave__read to see full lines")
	}
	if len(notices) > 0 {
		notice := "\n\n[" + strings.Join(notices, ". ") + "]"
		output += notice
		full += notice
	}
	return output, full
}

// grepRefLines holds one file's strict UTF-8 LF lines for edit_refs tags.
type grepRefLines struct {
	ok    bool
	lines []string
}

// grepRefForFile loads and decodes a file once per formatMatches call.
func grepRefForFile(absolute string, cache map[string]*grepRefLines) *grepRefLines {
	if cached, ok := cache[absolute]; ok {
		return cached
	}
	info := &grepRefLines{}
	cache[absolute] = info
	raw, err := os.ReadFile(absolute)
	if err != nil {
		return info
	}
	text, _, decErr := rt.DecodeUtf8PreserveBom(raw)
	if decErr != nil || hasLoneCR(text) {
		return info
	}
	info.lines = tools.ToLfLines(text)
	info.ok = true
	return info
}

// checksum returns the range_checksum for line when it is safe to edit directly.
func (rf *grepRefLines) checksum(line int, text string, maxTextLen int) string {
	if rf == nil || !rf.ok || line < 1 || line > len(rf.lines) {
		return ""
	}
	if grepUTF16Len(text) > maxTextLen {
		return ""
	}
	if rf.lines[line-1] != text {
		return ""
	}
	return tools.RangeChecksum(rf.lines, line, line)
}

func hasLoneCR(text string) bool {
	for i := 0; i < len(text); i++ {
		if text[i] == '\r' && (i+1 >= len(text) || text[i+1] != '\n') {
			return true
		}
	}
	return false
}

func grepUTF16Len(value string) int {
	n := 0
	for _, r := range value {
		if r > 0xFFFF {
			n += 2
		} else {
			n++
		}
	}
	return n
}

// resolvePath mirrors Node's path.resolve(cwd, value): absolute values win,
// everything else is joined to cwd and cleaned.
func resolvePath(cwd, value string) string {
	if filepath.IsAbs(value) {
		return filepath.Clean(value)
	}
	return filepath.Join(cwd, value)
}

// relativePath mirrors path.relative(...).replace(/\\/g, "/").
func relativePath(from, to string) string {
	relative, err := filepath.Rel(from, to)
	if err != nil {
		// Node returns the absolute target when the paths have no relative
		// form (different Windows volumes).
		return filepath.ToSlash(to)
	}
	if relative == "." {
		// path.relative returns "" for the same path.
		return ""
	}
	return filepath.ToSlash(relative)
}

func textResult(text string) types.ToolResult {
	return types.ToolResult{Content: []types.Content{types.Text(text)}}
}

func errorResult(text string) types.ToolResult {
	return types.ToolResult{Content: []types.Content{types.Text(text)}, IsError: true}
}

func isTrue(value any) bool {
	boolean, ok := value.(bool)
	return ok && boolean
}
