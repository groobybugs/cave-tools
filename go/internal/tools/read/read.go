// Package read ports src/tools/read.ts: the cave__read MCP tool.
//
// Layout rule for wave 3: each TS tool file becomes its own Go package
// (go/internal/tools/<name>/<name>.go) exporting var Tool. Byte-for-byte
// parity notes for this tool:
//
//   - JavaScript string lengths are UTF-16 code units, so every length check,
//     ratio and emittedChars value TS computes with String.length uses
//     utf16Len here (never len, which counts UTF-8 bytes).
//   - offset/limit keep JS number semantics: Number(x) || 1, fractional
//     offsets fail the way V8 does, and numbers printed into messages or dedup
//     keys go through jsNumberString.
//   - Path helpers use Node's path.extname/dirname/basename semantics (see
//     path.go), not filepath's: dotfiles and trailing slashes differ.
package read

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/groobybugs/cave-tools/go/internal/compression"
	"github.com/groobybugs/cave-tools/go/internal/jsre"
	rt "github.com/groobybugs/cave-tools/go/internal/runtime"
	"github.com/groobybugs/cave-tools/go/internal/tools"
	"github.com/groobybugs/cave-tools/go/internal/types"
)

// imageMIME maps a lowercased extension to its image mime type.
// port of src/tools/read.ts:IMAGE_MIME
var imageMIME = map[string]string{
	".png":  "image/png",
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".gif":  "image/gif",
	".webp": "image/webp",
	".bmp":  "image/bmp",
	".svg":  "image/svg+xml",
}

const (
	// Hard cap to avoid blowing up the MCP transport with multi-MB base64
	// payloads. Matches opencode 2.0 MAX_MEDIA_INGEST_BYTES (20 MB).
	// port of src/tools/read.ts:MAX_IMAGE_BYTES
	maxImageBytes = 20 * 1024 * 1024
	// Same cap reused for PDFs returned as embedded resources.
	// port of src/tools/read.ts:MAX_PDF_BYTES
	maxPDFBytes = 20 * 1024 * 1024

	// Per-line and per-read byte caps, ported from opencode.
	// port of src/tools/read.ts:MAX_LINE_LENGTH
	maxLineLength = 2000
	// port of src/tools/read.ts:MAX_BYTES
	maxBytes = 50 * 1024

	// Re-read of a changed file returns a unified diff only when it is smaller
	// than this fraction of the full content.
	// port of src/tools/read.ts:DIFF_MAX_RATIO
	diffMaxRatio = 0.4
	// port of src/tools/read.ts:DIFF_HEADER
	diffHeader = "[cave: changed since last read in this session — unified diff; no prior copy? re-read with force=true]"
)

// binaryExtensions are always binary; rejected before attempting a utf-8
// decode.
// port of src/tools/read.ts:BINARY_EXTENSIONS
var binaryExtensions = map[string]struct{}{
	".zip": {}, ".tar": {}, ".gz": {}, ".tgz": {}, ".bz2": {}, ".xz": {}, ".7z": {}, ".rar": {},
	".exe": {}, ".dll": {}, ".so": {}, ".dylib": {}, ".bin": {}, ".dat": {}, ".obj": {}, ".o": {}, ".a": {}, ".lib": {},
	".class": {}, ".jar": {}, ".war": {}, ".wasm": {}, ".pyc": {}, ".pyo": {},
	".doc": {}, ".docx": {}, ".xls": {}, ".xlsx": {}, ".ppt": {}, ".pptx": {}, ".odt": {}, ".ods": {}, ".odp": {},
	".woff": {}, ".woff2": {}, ".ttf": {}, ".otf": {}, ".eot": {},
	".mp3": {}, ".mp4": {}, ".avi": {}, ".mov": {}, ".mkv": {}, ".wav": {}, ".flac": {}, ".ogg": {},
	".ico": {}, ".tiff": {}, ".tif": {}, ".heic": {}, ".psd": {},
}

// startsWith reports whether bytes begins with every byte of prefix.
// port of src/tools/read.ts:startsWith
func startsWith(bytes []byte, prefix []byte) bool {
	if len(bytes) < len(prefix) {
		return false
	}
	for index, value := range prefix {
		if bytes[index] != value {
			return false
		}
	}
	return true
}

// detectImageMagic inspects image magic bytes.
// port of src/tools/read.ts:detectImageMagic
func detectImageMagic(bytes []byte) (string, bool) {
	if startsWith(bytes, []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a}) {
		return "image/png", true
	}
	if startsWith(bytes, []byte{0xff, 0xd8, 0xff}) {
		return "image/jpeg", true
	}
	if startsWith(bytes, []byte{0x47, 0x49, 0x46, 0x38}) {
		return "image/gif", true
	}
	if len(bytes) >= 12 && startsWith(bytes, []byte{0x52, 0x49, 0x46, 0x46}) && startsWith(bytes[8:], []byte{0x57, 0x45, 0x42, 0x50}) {
		return "image/webp", true
	}
	return "", false
}

// readHeader reads up to maxBytes from the start of a file, returning an
// empty slice when the file cannot be read (the normal read path reports it).
// port of src/tools/read.ts:readHeader
func readHeader(filePath string, maxBytes int) []byte {
	handle, err := os.Open(filePath)
	if err != nil {
		return []byte{}
	}
	defer handle.Close()
	buffer := make([]byte, maxBytes)
	bytesRead, readErr := handle.Read(buffer)
	if readErr != nil && readErr != io.EOF {
		return []byte{}
	}
	return buffer[:bytesRead]
}

// sniffImageMime inspects magic bytes, falling back to the extension mime.
// port of src/tools/read.ts:sniffImageMime
func sniffImageMime(filePath string, ext string) (string, bool) {
	if ext == ".svg" {
		mime, ok := imageMIME[ext]
		return mime, ok
	}
	extensionMime, hasExtensionMime := imageMIME[ext]
	if mime, ok := detectImageMagic(readHeader(filePath, 16)); ok {
		return mime, true
	}
	return extensionMime, hasExtensionMime
}

// readUtf8StrictSnapshot reads a file as strict UTF-8 (a BOM is stripped, like
// TextDecoder) and hashes the original bytes (BOM included) so the
// numbered-read footer agrees with cave__edit's expected_hash.
// port of src/tools/read.ts:readUtf8StrictSnapshot
func readUtf8StrictSnapshot(filePath string) (string, string, error) {
	bytes, err := os.ReadFile(filePath)
	if err != nil {
		return "", "", err
	}
	content, ok := decodeUTF8Strict(bytes)
	if !ok {
		return "", "", errors.New("File is not valid UTF-8: " + filePath)
	}
	return content, compression.HashContent(bytes), nil
}

// decodeUTF8Strict mirrors `new TextDecoder("utf-8", {fatal: true}).decode`:
// invalid UTF-8 fails, and a leading BOM is dropped (ignoreBOM defaults to
// false in the WHATWG decoder).
func decodeUTF8Strict(bytes []byte) (string, bool) {
	if !utf8.Valid(bytes) {
		return "", false
	}
	const bom = "\xef\xbb\xbf"
	return strings.TrimPrefix(string(bytes), bom), true
}

// isBinaryHeader detects binary content from one 4 KB header read. Known
// binary extensions short-circuit; otherwise a NUL byte or a high ratio of
// non-printable bytes marks the file binary.
// port of src/tools/read.ts:isBinaryHeader
func isBinaryHeader(bytes []byte, ext string) bool {
	if _, ok := binaryExtensions[ext]; ok {
		return true
	}
	if len(bytes) == 0 {
		return false
	}

	nonPrintable := 0
	for i := 0; i < len(bytes); i++ {
		byteValue := bytes[i]
		if byteValue == 0 {
			return true
		}
		// Printable: tab(9) newline(10) cr(13) and >= 32. Count the rest.
		if byteValue < 9 || (byteValue > 13 && byteValue < 32) {
			nonPrintable++
		}
	}
	return float64(nonPrintable)/float64(len(bytes)) > 0.3
}

func isIncompleteUTF8Tail(tail []byte) bool {
	length := len(tail)
	if length == 0 || length > 3 {
		return false
	}
	b0 := tail[0]
	if b0 >= 0xC2 && b0 <= 0xDF {
		return length == 1
	}
	if b0 >= 0xE0 && b0 <= 0xEF {
		if length > 2 {
			return false
		}
		if length == 2 {
			b1 := tail[1]
			if b1 < 0x80 || b1 > 0xBF {
				return false
			}
			if b0 == 0xE0 && b1 < 0xA0 {
				return false
			}
			if b0 == 0xED && b1 > 0x9F {
				return false
			}
		}
		return true
	}
	if b0 >= 0xF0 && b0 <= 0xF4 {
		if length > 3 {
			return false
		}
		if length >= 2 {
			b1 := tail[1]
			if b1 < 0x80 || b1 > 0xBF {
				return false
			}
			if b0 == 0xF0 && b1 < 0x90 {
				return false
			}
			if b0 == 0xF4 && b1 > 0x8F {
				return false
			}
		}
		if length == 3 {
			b2 := tail[2]
			if b2 < 0x80 || b2 > 0xBF {
				return false
			}
		}
		return true
	}
	return false
}

// validateUTF8Chunk validates a raw chunk while carrying an incomplete UTF-8
// prefix across chunk boundaries.
func validateUTF8Chunk(chunk []byte, pending []byte) ([]byte, bool) {
	data := chunk
	if len(pending) > 0 {
		data = append(append([]byte{}, pending...), chunk...)
	}
	if utf8.Valid(data) {
		return nil, true
	}
	maxTail := 3
	if len(data) < maxTail {
		maxTail = len(data)
	}
	for take := 1; take <= maxTail; take++ {
		tail := data[len(data)-take:]
		if isIncompleteUTF8Tail(tail) && utf8.Valid(data[:len(data)-take]) {
			carried := append([]byte{}, tail...)
			return carried, true
		}
	}
	return nil, false
}

// readBoundedSlice streams a large file, validates strict UTF-8, hashes the
// raw bytes, and keeps only the selected lines (clipped/capped) instead of
// decoding and splitting the entire file.
// port of src/tools/read.ts:readBoundedSlice
func readBoundedSlice(filePath string, offset float64, limit float64) (string, selectResult, error) {
	file, err := os.Open(filePath)
	if err != nil {
		return "", selectResult{}, err
	}
	defer file.Close()

	hasher := sha256.New()
	reader := bufio.NewReaderSize(file, 64*1024)
	start := math.Max(0, offset-1)
	endExclusive := start + limit
	raw := make([]string, 0, 16)
	bytes := 0
	truncatedByBytes := false
	byteCap := false
	totalLines := 0
	lineIndex := 0
	lastEndedWithNewline := false
	selectionFinished := false
	hasMoreLines := false
	var pending []byte
	chunkBuf := make([]byte, 64*1024)

	processLine := func(lineBytes []byte) error {
		if lineIndex == 0 && len(lineBytes) >= 3 && lineBytes[0] == 0xEF && lineBytes[1] == 0xBB && lineBytes[2] == 0xBF {
			lineBytes = lineBytes[3:]
		}
		if !utf8.Valid(lineBytes) {
			return errors.New("File is not valid UTF-8: " + filePath)
		}
		idx := float64(lineIndex)
		if idx >= start && idx < endExclusive && !byteCap {
			line := string(lineBytes)
			if utf16Len(line) > maxLineLength {
				line = utf16Prefix(line, maxLineLength) + "..."
			}
			size := len(line)
			if len(raw) > 0 {
				size++
			}
			if bytes+size > maxBytes {
				truncatedByBytes = true
				byteCap = true
			} else {
				bytes += size
				raw = append(raw, line)
			}
		}
		totalLines++
		lineIndex++
		return nil
	}

	for {
		if selectionFinished {
			n, readErr := reader.Read(chunkBuf)
			if n > 0 {
				chunk := chunkBuf[:n]
				hasher.Write(chunk)
				carried, ok := validateUTF8Chunk(chunk, pending)
				if !ok {
					return "", selectResult{}, errors.New("File is not valid UTF-8: " + filePath)
				}
				pending = carried
			}
			if readErr != nil {
				if readErr == io.EOF {
					if len(pending) > 0 {
						return "", selectResult{}, errors.New("File is not valid UTF-8: " + filePath)
					}
					break
				}
				return "", selectResult{}, readErr
			}
			continue
		}

		data, readErr := reader.ReadBytes('\n')
		if len(data) > 0 {
			hasher.Write(data)
			lineBytes := data
			lineEndedWithNewline := false
			if lineBytes[len(lineBytes)-1] == '\n' {
				lineBytes = lineBytes[:len(lineBytes)-1]
				lastEndedWithNewline = true
				lineEndedWithNewline = true
			} else {
				lastEndedWithNewline = false
			}
			if err := processLine(lineBytes); err != nil {
				return "", selectResult{}, err
			}
			if byteCap {
				selectionFinished = true
			} else if float64(lineIndex) >= endExclusive {
				selectionFinished = true
				if lineEndedWithNewline {
					hasMoreLines = true
				}
			}
		}
		if readErr != nil {
			if readErr == io.EOF {
				if len(data) == 0 && (totalLines == 0 || lastEndedWithNewline) {
					if err := processLine([]byte{}); err != nil {
						return "", selectResult{}, err
					}
				}
				break
			}
			return "", selectResult{}, readErr
		}
	}

	startValue := 0
	if start <= float64(math.MaxInt32) {
		startValue = int(start)
	}
	lastReadLine := startValue + len(raw)
	contentHash := hex.EncodeToString(hasher.Sum(nil))
	if len(raw) == 0 && offset != 1 {
		return contentHash, selectResult{body: "", lastReadLine: lastReadLine, truncated: false, truncatedByBytes: truncatedByBytes}, nil
	}
	body := strings.Join(raw, "\n")
	return contentHash, selectResult{
		body:             body,
		lastReadLine:     lastReadLine,
		truncated:        hasMoreLines || lastReadLine < totalLines || truncatedByBytes,
		truncatedByBytes: truncatedByBytes,
	}, nil
}

// formatReadError renders the TS "File not found" / "Error reading file"
// messages.
// port of src/tools/read.ts:formatReadError
func formatReadError(err error, filePath string, cwd string) string {
	if errors.Is(err, fs.ErrNotExist) {
		return "File not found: " + filePath + rt.SuggestPaths(filePath, cwd)
	}
	return "Error reading file: " + nodeErrorMessage(err)
}

// nodeErrorMessage renders an OS error the way Node's libuv error string does
// ("ENOENT: no such file or directory, open '/path'"). Unix errno text matches
// libuv's for the common cases; anything unmatched keeps Go's message.
func nodeErrorMessage(err error) string {
	var pathErr *fs.PathError
	if !errors.As(err, &pathErr) {
		return err.Error()
	}
	code, description, ok := nodeErrno(pathErr.Err)
	if !ok {
		return err.Error()
	}
	return code + ": " + description + ", " + pathErr.Op + " '" + pathErr.Path + "'"
}

// nodeErrno maps the errno shapes reachable through the read tool.
func nodeErrno(err error) (string, string, bool) {
	if errors.Is(err, fs.ErrPermission) {
		return "EACCES", "permission denied", true
	}
	message := err.Error()
	switch message {
	case "not a directory":
		return "ENOTDIR", "not a directory", true
	case "is a directory":
		return "EISDIR", "illegal operation on a directory", true
	case "too many levels of symbolic links":
		return "ELOOP", "too many symbolic links encountered", true
	case "file name too long":
		return "ENAMETOOLONG", "name too long", true
	case "no space left on device":
		return "ENOSPC", "no space left on device", true
	case "too many open files":
		return "EMFILE", "too many open files", true
	}
	return "", "", false
}

// selectResult is the outcome of selectLines.
// port of src/tools/read.ts:SelectResult
type selectResult struct {
	body             string
	lastReadLine     int
	truncated        bool
	truncatedByBytes bool
}

// errUndefinedLength reproduces the V8 TypeError a fractional offset throws
// when TS indexes lines[1.5].length; the handler's catch turns it into
// "Error reading file: <message>".
var errUndefinedLength = errors.New("Cannot read properties of undefined (reading 'length')")

// selectLines slices lines with offset/limit, capping long lines and total
// bytes. Optionally prefixes opencode-style line numbers (`00001| ...`).
// port of src/tools/read.ts:selectLines
func selectLines(lines []string, offset float64, limit float64, lineNumbers bool) (selectResult, error) {
	start := math.Max(0, offset-1)
	end := math.Min(float64(len(lines)), start+limit)
	raw := make([]string, 0, 16)
	bytes := 0
	truncatedByBytes := false
	startIndex := 0

	// JS indexes lines[1.5] -> undefined, and `.length` on it throws.
	if start < end {
		if start != math.Trunc(start) {
			return selectResult{}, errUndefinedLength
		}
		// start < end <= len(lines), so the conversion is in range.
		startIndex = int(start)
		for i := startIndex; float64(i) < end; i++ {
			line := lines[i]
			if utf16Len(line) > maxLineLength {
				line = utf16Prefix(line, maxLineLength) + "..."
			}
			size := len(line)
			if len(raw) > 0 {
				size++
			}
			if bytes+size > maxBytes {
				truncatedByBytes = true
				break
			}
			bytes += size
			raw = append(raw, line)
		}
	}

	// TS computes start + raw.length even when the window is empty; keep that
	// for the (unobservable) empty case without overflowing on huge offsets.
	startValue := 0
	if start <= float64(math.MaxInt32) {
		startValue = int(start)
	}
	lastReadLine := startValue + len(raw)
	if len(raw) == 0 && offset != 1 {
		return selectResult{body: "", lastReadLine: lastReadLine, truncated: false, truncatedByBytes: truncatedByBytes}, nil
	}
	var body string
	if lineNumbers {
		numbered := make([]string, 0, len(raw))
		for index, line := range raw {
			numbered = append(numbered, tools.FormatNumberedLine(startIndex+index+1, line, true))
		}
		body = strings.Join(numbered, "\n")
	} else {
		body = strings.Join(raw, "\n")
	}

	return selectResult{
		body:             body,
		lastReadLine:     lastReadLine,
		truncated:        lastReadLine < len(lines) || truncatedByBytes,
		truncatedByBytes: truncatedByBytes,
	}, nil
}

// rememberIfFull snapshots content for later re-read diffs, but only when this
// read handed the session the entire file verbatim.
// port of src/tools/read.ts:rememberIfFull
func rememberIfFull(sessionID string, filePath string, hash string, content string, sel selectResult, offset float64, lineNumbers bool) {
	if offset != 1 || lineNumbers || sel.truncated || sel.body != content {
		return
	}
	compression.RememberSnapshot(sessionID, filePath, hash, content)
}

// truncationHint renders the bounce-safe "use offset/limit or force" hint.
// port of src/tools/read.ts:truncationHint
func truncationHint(sel selectResult) string {
	if !sel.truncated {
		return ""
	}
	next := sel.lastReadLine + 1
	if sel.truncatedByBytes {
		return fmt.Sprintf("\n\n(Output truncated at %d bytes. Use offset=%d and limit, or force=true to re-read.)", maxBytes, next)
	}
	return fmt.Sprintf("\n\n(File has more lines. Use offset=%d and limit, or force=true to re-read.)", next)
}

// updateFileCache forwards one delivery to the compression cache. read.ts
// always passes every field, so the Go update mirrors that exactly.
func updateFileCache(ctx context.Context, filePath string, sessionID string, deliveryKey string, hash string, info os.FileInfo, emittedChars int, content []byte) {
	key := deliveryKey
	chars := emittedChars
	var observed *compression.FileIdentity
	if info != nil {
		identity := compression.FileIdentityFromInfo(info)
		observed = &identity
	}
	compression.UpdateFileCache(ctx, filePath, sessionID, compression.FileCacheUpdate{
		DeliveryKey:  &key,
		Content:      content,
		Hash:         hash,
		Observed:     observed,
		EmittedChars: &chars,
	})
}

// textResult wraps one text block.
func textResult(text string) types.ToolResult {
	return types.ToolResult{Content: []types.Content{types.Text(text)}}
}

// errorResult wraps one text block with isError.
func errorResult(text string) types.ToolResult {
	return types.ToolResult{Content: []types.Content{types.Text(text)}, IsError: true}
}

// Tool is the cave__read MCP tool definition.
// port of src/tools/read.ts:readTool
var Tool = types.ToolDefinition{
	Name:        "cave__read",
	Annotations: json.RawMessage(`{"readOnlyHint":true}`),
	Description: "Read files instead of cat or shell slices. Use offset/limit for pages, line_numbers=true before range edits, force=true to refresh an unchanged stub. Images return as image blocks, PDFs as resources; other binary files are rejected.",
	InputSchema: json.RawMessage(`{"type":"object","properties":{"file_path":{"type":"string","description":"File to read; prefer an absolute path."},"offset":{"type":"number","description":"1-indexed start line","default":1},"limit":{"type":"number","description":"Maximum lines per page in full mode.","default":200},"mode":{"type":"string","enum":["full","signatures","aggressive","auto"],"description":"signatures: TS/JS/Rust signatures only; aggressive: drop comments/blank lines. Both ignore offset/limit. auto: full if the file fits one page, else signatures when supported.","default":"full"},"line_numbers":{"type":"boolean","description":"Tag lines and append a file_hash/range_checksum footer for cave__edit range mode. Disables codebook compression.","default":false},"force":{"type":"boolean","description":"Bypass dedup cache","default":false},"file_paths":{"type":"array","items":{"type":"string"},"minItems":1,"maxItems":20,"description":"Read several files in one call instead of file_path; other options apply to each."},"max_chars":{"type":"number","description":"file_paths only: start no more files after this many characters.","default":40000}}}`),
	Handler:     handleRead,
}

// handleRead is the cave__read handler. TS writes it as an inline async arrow
// on readTool.handler; it never throws because every failure is caught and
// returned as an isError result.
// port of src/tools/read.ts:readTool.handler
func handleRead(ctx context.Context, args map[string]any) (types.ToolResult, error) {
	if rawPaths, present := args["file_paths"]; present && rawPaths != nil {
		return handleBatchRead(ctx, args, rawPaths), nil
	}
	rawPath, hasPath := args["file_path"]
	if !hasPath || rawPath == nil {
		if rawAlias, ok := args["path"]; ok {
			rawPath = rawAlias
			hasPath = true
		}
	}
	filePath, isPath := rawPath.(string)
	if !isPath || strings.TrimSpace(filePath) == "" {
		return errorResult("file_path must be a non-empty string. Retry cave__read with file_path, not path."), nil
	}
	offset := jsNumber(args["offset"])
	if offset == 0 || math.IsNaN(offset) {
		offset = 1
	}
	limit := jsNumber(args["limit"])
	if limit == 0 || math.IsNaN(limit) {
		limit = 200
	}
	mode := jsString(orDefault(args["mode"], "full"))
	lineNumbers := args["line_numbers"] == true
	force := args["force"] == true
	textDeliveryKey := fmt.Sprintf("text:%s:offset=%s:limit=%s:numbered=%t",
		mode, jsNumberString(offset), jsNumberString(limit), lineNumbers)
	// Session id injected by dispatch from MCP _meta.sessionID.
	// Falls back to "default" for clients that don't send _meta.
	sessionID := compression.DefaultSession
	if raw, ok := args["__sessionId"]; ok && raw != nil {
		sessionID = jsString(raw)
	}

	ext := jsre.ToLowerJS(nodeExtname(filePath))
	mediaDeliveryKey := "media:" + orUnknown(ext)

	fileStat, statErr := os.Stat(filePath)
	if statErr == nil && fileStat.IsDir() {
		if result, handled := listDirectory(ctx, filePath, offset, limit); handled {
			return result, nil
		}
	}

	var observedIdentity *compression.FileIdentity
	if fileStat != nil {
		identity := compression.FileIdentityFromInfo(fileStat)
		observedIdentity = &identity
	}
	forceFull := compression.ShouldForceFull(ctx, filePath)
	allowStub := !force && (!forceFull || (mode == "full" && !lineNumbers &&
		compression.HasDeliveredSinceLastEdit(filePath, sessionID, textDeliveryKey)))
	// Only a previously delivered text representation may skip media sniffing.
	// Metadata-only: changed metadata falls through to hash verification later.
	if allowStub && observedIdentity != nil &&
		compression.IsFileUnchangedObserved(ctx, filePath, sessionID, textDeliveryKey, observedIdentity, true, nil) {
		if forceFull {
			compression.RecordDedupDiagnostic(ctx, compression.DedupHit)
		}
		stub := compression.ReadStubFor(filePath, sessionID)
		compression.RecordRead(ctx, filePath, false, int64(utf16Len(stub)))
		return textResult(stub), nil
	}

	_, isImageExt := imageMIME[ext]
	imageMime := ""
	isImage := false
	isPdf := ext == ".pdf"
	var headerBytes []byte
	hasHeader := false

	if isImageExt {
		imageMime, isImage = sniffImageMime(filePath, ext)
	} else if ext == "" {
		headerBytes = readHeader(filePath, 4096)
		hasHeader = true
		if mime, ok := detectImageMagic(headerBytes); ok {
			imageMime, isImage = mime, true
		} else if startsWith(headerBytes, []byte{0x25, 0x50, 0x44, 0x46, 0x2d}) {
			isPdf = true
		}
	}

	if isImage {
		imageError := func(err error) types.ToolResult {
			return errorResult("Error reading image: " + nodeErrorMessage(err))
		}
		if !force && compression.IsFileUnchanged(ctx, filePath, sessionID, mediaDeliveryKey) {
			return textResult(compression.ReadStubFor(filePath, sessionID)), nil
		}

		imageStat := fileStat
		if imageStat == nil {
			var err error
			imageStat, err = os.Stat(filePath)
			if err != nil {
				return imageError(err), nil
			}
		}
		if imageStat.Size() > maxImageBytes {
			return errorResult(fmt.Sprintf("Image too large (%d bytes, max %d). Resize or crop before reading.", imageStat.Size(), maxImageBytes)), nil
		}

		// SVG: send as text (it's just XML), keeps the image route for raster only.
		if ext == ".svg" {
			svg, svgHash, err := readUtf8StrictSnapshot(filePath)
			if err != nil {
				return imageError(err), nil
			}
			updateFileCache(ctx, filePath, sessionID, mediaDeliveryKey, svgHash, imageStat, utf16Len(svg), nil)
			return textResult(svg), nil
		}

		buffer, err := os.ReadFile(filePath)
		if err != nil {
			return imageError(err), nil
		}
		data := base64.StdEncoding.EncodeToString(buffer)
		updateFileCache(ctx, filePath, sessionID, mediaDeliveryKey, compression.HashContent(buffer), imageStat, len(data), nil)
		return types.ToolResult{Content: []types.Content{types.Image(data, imageMime)}}, nil
	}

	if isPdf {
		pdfError := func(err error) types.ToolResult {
			return errorResult("Error reading PDF: " + nodeErrorMessage(err))
		}
		if !force && compression.IsFileUnchanged(ctx, filePath, sessionID, mediaDeliveryKey) {
			return textResult(compression.ReadStubFor(filePath, sessionID)), nil
		}

		pdfStat, err := os.Stat(filePath)
		if err != nil {
			return pdfError(err), nil
		}
		if pdfStat.Size() > maxPDFBytes {
			return errorResult(fmt.Sprintf("PDF too large (%d bytes, max %d).", pdfStat.Size(), maxPDFBytes)), nil
		}

		buffer, err := os.ReadFile(filePath)
		if err != nil {
			return pdfError(err), nil
		}
		blob := base64.StdEncoding.EncodeToString(buffer)
		updateFileCache(ctx, filePath, sessionID, mediaDeliveryKey, compression.HashContent(buffer), pdfStat, len(blob), nil)
		return types.ToolResult{Content: []types.Content{types.ResourceBlock("file://"+filePath, "application/pdf", blob)}}, nil
	}

	// Guard every text path against binary content. Reuse the extensionless
	// header read and do a single 4 KB open for other non-binary extensions.
	if !hasHeader {
		if _, isBinaryExt := binaryExtensions[ext]; isBinaryExt {
			headerBytes = []byte{}
		} else {
			headerBytes = readHeader(filePath, 4096)
		}
	}
	if isBinaryHeader(headerBytes, ext) {
		return errorResult("Cannot read binary file: " + filePath), nil
	}

	autoFromSignatures := false
	autoLineCount := 0
	if mode == "auto" {
		resolved := "full"
		if offset == 1 && !lineNumbers {
			if content, _, err := readUtf8StrictSnapshot(filePath); err == nil {
				lines := strings.Split(content, "\n")
				autoLineCount = len(lines)
				if float64(len(lines)) > limit {
					sigs := compression.FormatSignatures(content, ext)
					if sigs != "" && float64(utf16Len(sigs)) < float64(utf16Len(content))/2 {
						resolved = "signatures"
					}
				}
			}
		}
		mode = resolved
		autoFromSignatures = mode == "signatures"
	}

	// Plain full re-read of a file whose last full content this session
	// received is snapshotted: answer with a diff when it changed. Checked
	// before the recently-edited bypass on purpose — a diff is lossless, and
	// re-reading right after an edit is where it saves the most.
	hadPrevSnapshot := false
	hasSnapshot := false
	snapshotContent := ""
	snapshotHash := ""
	if mode == "full" && offset == 1 && !lineNumbers && !force && !compression.IsSubagentContext(ctx) {
		if previous := compression.GetSnapshot(sessionID, filePath); previous != nil {
			hadPrevSnapshot = true
			// Errors fall through; the normal path reports read errors.
			if content, contentHash, err := readUtf8StrictSnapshot(filePath); err == nil {
				hasSnapshot = true
				snapshotContent, snapshotHash = content, contentHash
				if contentHash != previous.Hash {
					if sel, selErr := selectLines(strings.Split(content, "\n"), 1, limit, false); selErr == nil {
						var diff *string
						if !sel.truncated && sel.body == content {
							diff = compression.UnifiedDiff(previous.Content, content)
						}
						if diff != nil && float64(utf16Len(*diff)) < diffMaxRatio*float64(utf16Len(content)) {
							text := diffHeader + "\n" + *diff
							compression.RememberSnapshot(sessionID, filePath, contentHash, content)
							updateFileCache(ctx, filePath, sessionID, textDeliveryKey, contentHash, fileStat, utf16Len(text), nil)
							compression.RecordRead(ctx, filePath, false, int64(utf16Len(text)))
							return textResult(text), nil
						}
					}
				}
			}
		}
	}

	// Slow cache check after the snapshot/diff read: metadata changes may hash
	// here or reuse the snapshot hash, and only matching entries are certified.
	if allowStub && observedIdentity != nil {
		var knownHash *string
		if hasSnapshot {
			knownHash = &snapshotHash
		}
		if compression.IsFileUnchangedObserved(ctx, filePath, sessionID, textDeliveryKey, observedIdentity, false, knownHash) {
			if forceFull {
				compression.RecordDedupDiagnostic(ctx, compression.DedupHit)
			}
			stub := compression.ReadStubFor(filePath, sessionID)
			compression.RecordRead(ctx, filePath, false, int64(utf16Len(stub)))
			return textResult(stub), nil
		}
	}

	useStreaming := !forceFull && mode == "full" && !lineNumbers && !force &&
		!compression.IsSubagentContext(ctx) && !hadPrevSnapshot &&
		!math.IsNaN(offset) && !math.IsInf(offset, 0) && offset == math.Trunc(offset) &&
		!math.IsNaN(limit) && !math.IsInf(limit, 0) && limit == math.Trunc(limit) &&
		limit > 0 && offset >= 1 &&
		fileStat != nil && fileStat.Size() > int64(compression.MaxSnapshotFileBytes)+4

	if useStreaming {
		contentHash, sel, err := readBoundedSlice(filePath, offset, limit)
		if err != nil {
			return errorResult(formatReadError(err, filePath, rt.GetCwd(ctx))), nil
		}
		if sel.body == "" && offset != 1 {
			return errorResult(fmt.Sprintf("Offset %s is out of range", jsNumberString(offset))), nil
		}
		if compression.FitsBudget(sel.body, "read", maxBytes) {
			outText := sel.body + truncationHint(sel)
			updateFileCache(ctx, filePath, sessionID, textDeliveryKey, contentHash, fileStat, utf16Len(outText), nil)
			compression.RecordRead(ctx, filePath, false, int64(utf16Len(outText)))
			return textResult(outText), nil
		}
	}

	content := snapshotContent
	contentHash := snapshotHash
	if !hasSnapshot {
		var err error
		content, contentHash, err = readUtf8StrictSnapshot(filePath)
		if err != nil {
			return errorResult(formatReadError(err, filePath, rt.GetCwd(ctx))), nil
		}
	}

	if !forceFull && mode == "aggressive" {
		compressedContent := compression.AggressiveCompress(content, ext)
		output := content
		if utf16Len(compressedContent) < utf16Len(content) {
			output = compressedContent
		}
		compressed := compression.ApplyBudget(ctx, output, "read")
		wasCompressed := utf16Len(compressed) < utf16Len(output)
		updateFileCache(ctx, filePath, sessionID, textDeliveryKey, contentHash, fileStat, utf16Len(compressed), nil)
		compression.RecordRead(ctx, filePath, wasCompressed, int64(utf16Len(compressed)))
		return textResult(compressed), nil
	}

	if !forceFull && mode == "signatures" {
		signatures := compression.FormatSignatures(content, ext)
		output := signatures
		if output == "" {
			output = "(no signatures extracted for this file type)"
		}
		compressed := compression.ApplyBudget(ctx, output, "read")
		if autoFromSignatures {
			compressed += fmt.Sprintf("\n\n[cave: signatures of %d lines; use offset/limit or mode=full for bodies]", autoLineCount)
		}
		wasCompressed := utf16Len(compressed) < utf16Len(output)
		updateFileCache(ctx, filePath, sessionID, textDeliveryKey, contentHash, fileStat, utf16Len(compressed), nil)
		compression.RecordRead(ctx, filePath, wasCompressed, int64(utf16Len(compressed)))
		return textResult(compressed), nil
	}

	lines := strings.Split(content, "\n")
	sel, err := selectLines(lines, offset, limit, lineNumbers)
	if err != nil {
		return errorResult(formatReadError(err, filePath, rt.GetCwd(ctx))), nil
	}
	if sel.body == "" && offset != 1 {
		return errorResult(fmt.Sprintf("Offset %s is out of range", jsNumberString(offset))), nil
	}
	// Forced reads skip compression, not the numbered edit-proof footer.
	if forceFull {
		if !force && mode == "full" && !lineNumbers && !compression.IsSubagentContext(ctx) {
			if compression.HasCacheEntry(filePath, sessionID) {
				compression.RecordDedupDiagnostic(ctx, compression.DedupRepeatedMiss)
			} else {
				compression.RecordDedupDiagnostic(ctx, compression.DedupColdFirst)
			}
		}
		compression.RecordDedupDiagnostic(ctx, compression.DedupForcedBypassed)
	}
	skipPipeline := forceFull || compression.FitsBudget(sel.body, "read", maxBytes)

	var outText string
	if lineNumbers {
		// Numbered lines defeat cross-file codebook matching; skip it.
		outText = sel.body
		// Footer for line-range cave__edit: file_hash + range_checksum + line tags above.
		hash := contentHash
		totalLines := len(lines)
		first := int(math.Max(1, offset))
		last := sel.lastReadLine
		windowChecksum := ""
		if last >= first {
			windowChecksum = tools.RangeChecksum(tools.ToLfLines(content), first, last)
		}
		outText += "\n--- cave_edit_meta ---\n" +
			"path: " + filePath + "\n" +
			fmt.Sprintf("lines: %d-%d of %d\n", first, last, totalLines)
		if hash != "" {
			outText += "file_hash: " + hash[:16] + "\n"
		}
		if windowChecksum != "" {
			outText += fmt.Sprintf("range_checksum: %d-%d:%s\n", first, last, windowChecksum)
		}
		outText += "// cave__edit: start_line/end_line/content + expected_hash and/or expected_range_checksum\n"
	} else if skipPipeline {
		outText = sel.body
	} else {
		compression.AddCodebookFile(filePath, content)
		codebookText, legend, _ := compression.CompressWithCodebook(sel.body)
		if legend != "" {
			outText = codebookText + "\n\n" + legend
		} else {
			outText = codebookText
		}
	}
	outText += truncationHint(sel)

	if skipPipeline {
		rememberIfFull(sessionID, filePath, contentHash, content, sel, offset, lineNumbers)
		updateFileCache(ctx, filePath, sessionID, textDeliveryKey, contentHash, fileStat, utf16Len(outText), nil)
		compression.RecordRead(ctx, filePath, false, int64(utf16Len(outText)))
		return textResult(outText), nil
	}

	compressed := compression.ApplyBudget(ctx, outText, "read")
	wasCompressed := utf16Len(compressed) < utf16Len(sel.body)
	updateFileCache(ctx, filePath, sessionID, textDeliveryKey, contentHash, fileStat, utf16Len(compressed), nil)
	compression.RecordRead(ctx, filePath, wasCompressed, int64(utf16Len(compressed)))
	return textResult(compressed), nil
}

// handleBatchRead implements cave__read's file_paths batch mode.
func handleBatchRead(ctx context.Context, args map[string]any, rawPaths any) types.ToolResult {
	if value, ok := args["file_path"]; ok && value != nil {
		return errorResult("Pass file_path or file_paths, not both.")
	}
	if value, ok := args["path"]; ok && value != nil {
		return errorResult("Pass file_path or file_paths, not both.")
	}

	var list []any
	switch typed := rawPaths.(type) {
	case []any:
		list = typed
	case []string:
		list = make([]any, len(typed))
		for i, item := range typed {
			list[i] = item
		}
	default:
		return errorResult("file_paths must be an array of 1 to 20 non-empty strings.")
	}
	if len(list) == 0 || len(list) > 20 {
		return errorResult("file_paths must be an array of 1 to 20 non-empty strings.")
	}
	for _, item := range list {
		text, isString := item.(string)
		if !isString || jsre.Trim(text) == "" {
			return errorResult("file_paths must be an array of 1 to 20 non-empty strings.")
		}
	}

	maxChars := float64(40000)
	if rawMax, ok := args["max_chars"]; ok && rawMax != nil {
		value, isNumber := batchJSONNumber(rawMax)
		if !isNumber || math.IsNaN(value) || math.IsInf(value, 0) || value < 1 {
			return errorResult("max_chars must be a number >= 1.")
		}
		maxChars = value
	}

	paths := make([]string, 0, len(list))
	seen := make(map[string]bool, len(list))
	for _, item := range list {
		path := item.(string)
		if !seen[path] {
			seen[path] = true
			paths = append(paths, path)
		}
	}

	sections := make([]string, 0, len(paths)+1)
	media := make([]types.Content, 0)
	skipped := make([]string, 0)
	total := 0
	readCount := 0
	failedCount := 0

	for _, path := range paths {
		if float64(total) >= maxChars {
			skipped = append(skipped, path)
			continue
		}
		subArgs := make(map[string]any, len(args))
		for key, value := range args {
			if key == "file_paths" || key == "max_chars" {
				continue
			}
			subArgs[key] = value
		}
		subArgs["file_path"] = path

		result, runErr := handleRead(ctx, subArgs)
		parts := make([]string, 0, len(result.Content))
		for _, block := range result.Content {
			switch typed := block.(type) {
			case types.TextContent:
				parts = append(parts, typed.Text)
			case types.ImageContent:
				media = append(media, block)
				parts = append(parts, "(image attached)")
			case types.ResourceContent:
				media = append(media, block)
				parts = append(parts, "(resource attached)")
			}
		}
		text := strings.Join(parts, "\n")
		isError := result.IsError
		if runErr != nil {
			isError = true
			if text == "" {
				text = runErr.Error()
			}
		}
		header := "=== " + path + " ===\n"
		if isError {
			header = "=== " + path + " === [error]\n"
		}
		section := header + text
		sections = append(sections, section)
		total += utf16Len(section)
		readCount++
		if isError {
			failedCount++
		}
	}

	if len(skipped) > 0 {
		sections = append(sections, "[cave: "+strconv.Itoa(len(skipped))+" not read, max_chars reached: "+strings.Join(skipped, ", ")+"]")
	}

	content := make([]types.Content, 0, len(media)+1)
	content = append(content, types.Text(strings.Join(sections, "\n\n")))
	content = append(content, media...)
	return types.ToolResult{
		Content: content,
		IsError: readCount > 0 && failedCount == readCount,
	}
}

// batchJSONNumber reports whether value is a JSON number (not a string or bool).
func batchJSONNumber(value any) (float64, bool) {
	switch typed := value.(type) {
	case float64:
		return typed, true
	case float32:
		return float64(typed), true
	case int:
		return float64(typed), true
	case int64:
		return float64(typed), true
	case json.Number:
		parsed, err := typed.Float64()
		return parsed, err == nil
	default:
		return 0, false
	}
}

// listDirectory renders a directory listing with offset/limit pagination.
// It is the body of read.ts's `if (fileStat.isDirectory())` block; handled is
// false when readdir fails so the caller falls through to the file read path
// exactly like the TS try/catch.
func listDirectory(ctx context.Context, filePath string, offset float64, limit float64) (types.ToolResult, bool) {
	handle, err := os.Open(filePath)
	if err != nil {
		return types.ToolResult{}, false
	}
	defer handle.Close()
	entries, err := handle.ReadDir(-1)
	if err != nil {
		return types.ToolResult{}, false
	}
	// Node's readdir uses libuv's scandir, which sorts entries bytewise (strcmp)
	// on POSIX; Go's File.ReadDir preserves filesystem order. The locale sort
	// below is stable, so names the collator considers equal (canonically
	// equivalent or otherwise ignorable) would otherwise keep a different order.
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Name() < entries[j].Name()
	})

	rows := make([]directoryRow, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		fullPath := filepath.Join(filePath, name)
		target, err := filepath.EvalSymlinks(fullPath)
		if err != nil {
			continue
		}
		if !rt.ContainsPath(filePath, target) {
			continue
		}
		info, err := os.Stat(fullPath)
		if err != nil {
			continue
		}
		if info.IsDir() {
			rows = append(rows, directoryRow{name: name + "/", kind: "directory"})
		} else if info.Mode().IsRegular() {
			rows = append(rows, directoryRow{name: name, kind: "file"})
		}
	}
	// localeCompare on the name first (stable), then directories to the front:
	// the two-pass form of `a.type === b.type ? a.name.localeCompare(b.name) : ...`.
	rt.SortStableByLocale(rows, func(row directoryRow) string { return row.name })
	sort.SliceStable(rows, func(i int, j int) bool {
		return rows[i].kind == "directory" && rows[j].kind != "directory"
	})

	from, to := jsSliceBounds(offset-1, offset-1+limit, len(rows))
	selected := make([]string, 0, to-from)
	for _, row := range rows[from:to] {
		selected = append(selected, row.name)
	}
	if len(selected) == 0 && offset != 1 {
		return errorResult(fmt.Sprintf("Offset %s is out of range", jsNumberString(offset))), true
	}

	text := "(empty directory)"
	if len(selected) > 0 {
		text = strings.Join(selected, "\n")
	}
	if offset-1+float64(len(selected)) < float64(len(rows)) {
		text += fmt.Sprintf("\n\n(Directory has more entries. Use 'offset'=%s)", jsNumberString(offset+float64(len(selected))))
	}
	return textResult(compression.ApplyBudget(ctx, text, "read")), true
}

// directoryRow is one directory listing entry.
type directoryRow struct {
	name string
	kind string // "directory" or "file"
}

func orDefault(value any, fallback string) any {
	if isFalsy(value) {
		return fallback
	}
	return value
}

func orUnknown(ext string) string {
	if ext == "" {
		return "unknown"
	}
	return ext
}
