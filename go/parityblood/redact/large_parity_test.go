//go:build parityblood

package redactparity

import (
	"testing"

	"github.com/groobybugs/cave-tools/go/internal/compression"
)

// TestFiveMBInputsParity exercises every payload-taking public API on 5 MB
// inputs and compares the exact output against Go.
func TestFiveMBInputsParity(t *testing.T) {
	const size = 5 * 1024 * 1024
	logPayload := benchLogPayload(size)
	secretPayload := benchSecretPayload(size)
	codePayload := benchCodePayload(size)
	aggressivePayload := benchAggressivePayload(size)
	markerish := benchMarkerishPayload(size)
	codebookDoc := benchCodebookDoc(size)
	docs := []string{codebookDoc, codebookDoc, codebookDoc}

	params := "a"
	for len(params) < size {
		params += params
	}
	params = params[:size]
	sig := compression.Signature{
		Kind: compression.SigFn, Name: "loadUser", Params: params,
		ReturnType: "Promise<User>", IsAsync: true, IsExported: true, Indent: 2,
	}

	reqs := []map[string]any{
		makeReq("redact_secrets", map[string]any{"s1": logPayload}),
		makeReq("redact_secrets", map[string]any{"s1": secretPayload}),
		makeReq("classify_command", map[string]any{"s1": logPayload}),
		makeReq("is_repetition_marker", map[string]any{"s1": markerish}),
		makeReq("collapse_repetition", map[string]any{"s1": logPayload}),
		makeReq("extract_signatures", map[string]any{"s1": codePayload, "s2": ".ts"}),
		makeReq("format_signatures", map[string]any{"s1": codePayload, "s2": ".ts"}),
		formatSignatureReq(sig),
		makeReq("aggressive_compress", map[string]any{"s1": aggressivePayload, "s2": ".ts"}),
		makeReq("codebook_local", map[string]any{"lines1": docs, "s1": codebookDoc}),
	}
	wants := []any{
		compression.RedactSecrets(logPayload),
		compression.RedactSecrets(secretPayload),
		compression.ClassifyCommand(logPayload),
		compression.IsRepetitionMarker(markerish),
		compression.CollapseRepetition(logPayload),
		sigsToProbe(compression.ExtractSignatures(codePayload, ".ts")),
		compression.FormatSignatures(codePayload, ".ts"),
		compression.FormatSignature(sig),
		compression.AggressiveCompress(aggressivePayload, ".ts"),
		runGoCodebookLocal(docs, codebookDoc),
	}
	labels := []string{
		"redact_secrets 5MB clean", "redact_secrets 5MB secrets", "classify_command 5MB",
		"is_repetition_marker 5MB", "collapse_repetition 5MB", "extract_signatures 5MB",
		"format_signatures 5MB", "format_signature 5MB params", "aggressive_compress 5MB",
		"codebook_local 5MB docs",
	}
	replies := runProbeLines(t, reqs)
	compareProbeValues(t, labels, replies, wants)
}
