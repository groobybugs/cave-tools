package compression

import (
	"regexp"
	"strings"
	"sync/atomic"
	"unicode/utf8"

	"github.com/groobybugs/cave-tools/go/internal/jsre"
)

// RedactPattern is one labelled secret regex.
// port of src/compression/redact.ts:RedactPattern
type RedactPattern struct {
	Label string
	Regex *regexp.Regexp
}

// redactRule couples the public pattern with its replacement template.
// TS derives the template from the capture-group count in the replace
// callback: one group replaces the whole match, two groups keep group 1 and
// drop group 2, three groups keep groups 1 and 3.
type redactRule struct {
	pattern     RedactPattern
	replacement string
	// anchored matches the same pattern only at offset 0 of its input so a
	// candidate position can be tested without rescanning the suffix.
	anchored *regexp.Regexp
	// required lists substrings every regex match must begin with. A missing
	// needle means the rule cannot match; a present one can still be a false
	// positive, so the regex still decides the actual match.
	// fold needles are lower-case ASCII and are matched case-insensitively;
	// non-ASCII input always falls back to the regex because Go's (?i) folds
	// runes an ASCII-only scan would miss (for example Kelvin sign and long s).
	required []string
	fold     bool
	// separator additionally requires `\s*[=:]` after the needle, which
	// keeps replacement labels such as "Bearer token" from defeating the
	// rejection filter for the API-key and generic-secret rules.
	separator bool
}

// redactNeedle is one prefilter entry: a required literal prefix for a rule.
type redactNeedle struct {
	rule      int
	text      string
	second    byte
	fold      bool
	separator bool
}

const maxRedactRules = 16

var (
	redactNeedles   []redactNeedle
	redactExactInit [256][]int
	redactFoldInit  [256][]int
)

// initRedactPrefilter indexes every rule's required needles by first byte so
// one pass over the input can reject all non-matching rules and find the
// earliest candidate offset for the rest.
func initRedactPrefilter() {
	if len(patterns) > maxRedactRules {
		panic("redact patterns exceed maxRedactRules")
	}
	for i := range patterns {
		patterns[i].anchored = regexp.MustCompile(`\A(?:` + patterns[i].pattern.Regex.String() + `)`)
	}
	for ruleIndex, rule := range patterns {
		for _, needle := range rule.required {
			if needle == "" {
				continue
			}
			var second byte
			if len(needle) > 1 {
				second = needle[1]
			}
			id := len(redactNeedles)
			redactNeedles = append(redactNeedles, redactNeedle{
				rule:      ruleIndex,
				text:      needle,
				second:    second,
				fold:      rule.fold,
				separator: rule.separator,
			})
			if rule.fold {
				key := int(lowerASCIIByte(needle[0]))
				redactFoldInit[key] = append(redactFoldInit[key], id)
			} else {
				key := int(needle[0])
				redactExactInit[key] = append(redactExactInit[key], id)
			}
		}
	}
}

func init() {
	initRedactPrefilter()
}

// scanRedactStarts fills earliest and candidate offsets for every rule in one
// left-to-right byte pass. It returns whether the input contains a non-ASCII
// byte; when it does, folded rules fall back to scanning from offset 0 through
// the full Unicode regex (matching the old indexFoldASCII fallback semantics).
func scanRedactStarts(input string, earliest *[maxRedactRules]int, candidates *[maxRedactRules][]int, fromRule int) bool {
	for i := range earliest {
		earliest[i] = -1
	}
	for i := range candidates {
		candidates[i] = candidates[i][:0]
	}
	sawNonASCII := false
	for i := 0; i < len(input); i++ {
		c := input[i]
		if c >= utf8.RuneSelf {
			sawNonASCII = true
			continue
		}
		if ids := redactExactInit[c]; len(ids) > 0 {
			var c2 byte
			hasSecond := i+1 < len(input)
			if hasSecond {
				c2 = input[i+1]
			}
			for _, id := range ids {
				needle := &redactNeedles[id]
				if needle.rule < fromRule {
					continue
				}
				if needle.second != 0 && (!hasSecond || c2 != needle.second) {
					continue
				}
				if !hasExactNeedleAt(input, i, needle.text) {
					continue
				}
				if needle.separator && !hasSeparatorAt(input, i+len(needle.text)) {
					continue
				}
				if earliest[needle.rule] < 0 {
					earliest[needle.rule] = i
				}
				candidates[needle.rule] = append(candidates[needle.rule], i)
			}
		}
		lower := lowerASCIIByte(c)
		if ids := redactFoldInit[lower]; len(ids) > 0 {
			if sawNonASCII || i+1 >= len(input) {
				continue
			}
			c2 := input[i+1]
			if c2 >= utf8.RuneSelf {
				continue
			}
			l2 := lowerASCIIByte(c2)
			for _, id := range ids {
				needle := &redactNeedles[id]
				if needle.rule < fromRule {
					continue
				}
				if needle.second != 0 && l2 != needle.second {
					continue
				}
				if !hasFoldNeedleAt(input, i, needle.text) {
					continue
				}
				if needle.separator && !hasSeparatorAt(input, i+len(needle.text)) {
					continue
				}
				if earliest[needle.rule] < 0 {
					earliest[needle.rule] = i
				}
				candidates[needle.rule] = append(candidates[needle.rule], i)
			}
		}
	}
	if sawNonASCII {
		for ruleIndex, rule := range patterns {
			if rule.fold {
				earliest[ruleIndex] = 0
			}
		}
	}
	return sawNonASCII
}

func hasExactNeedleAt(input string, at int, needle string) bool {
	end := at + len(needle)
	return end <= len(input) && input[at:end] == needle
}

func hasFoldNeedleAt(input string, at int, needle string) bool {
	end := at + len(needle)
	if end > len(input) {
		return false
	}
	for k := 0; k < len(needle); k++ {
		c := input[at+k]
		if c >= utf8.RuneSelf || lowerASCIIByte(c) != needle[k] {
			return false
		}
	}
	return true
}

func hasSeparatorAt(input string, at int) bool {
	k := at
	for k < len(input) {
		c := input[k]
		if c >= utf8.RuneSelf || !isJSASCIISpace(c) {
			break
		}
		k++
	}
	return k < len(input) && (input[k] == '=' || input[k] == ':')
}

// isJSASCIISpace reports the ASCII subset of JavaScript's \s.
func isJSASCIISpace(c byte) bool {
	switch c {
	case ' ', '\t', '\n', '\v', '\f', '\r':
		return true
	default:
		return false
	}
}

// lowerASCIIByte lower-cases an ASCII byte; other bytes are unchanged.
func lowerASCIIByte(c byte) byte {
	if c >= 'A' && c <= 'Z' {
		return c + ('a' - 'A')
	}
	return c
}

// patterns mirrors PATTERNS in source order.
// port of src/compression/redact.ts:PATTERNS
var patterns = []redactRule{
	{
		pattern: RedactPattern{
			Label: "Bearer token",
			Regex: jsre.MustCompile(`(bearer\s+)([a-zA-Z0-9\-_.]{8,})`, "gi"),
		},
		replacement: "${1}[REDACTED:Bearer token]",
		required:    []string{"bearer"},
		fold:        true,
	},
	{
		pattern: RedactPattern{
			Label: "Authorization header",
			Regex: jsre.MustCompile(`(authorization:\s*(?:basic|bearer|token)\s+)([^\s\r\n\[]+)`, "gi"),
		},
		replacement: "${1}[REDACTED:Authorization header]",
		required:    []string{"authorization:"},
		fold:        true,
	},
	{
		pattern: RedactPattern{
			Label: "AWS key",
			Regex: jsre.MustCompile(`(AKIA[0-9A-Z]{16})`, "g"),
		},
		replacement: "[REDACTED:AWS key]",
		required:    []string{"AKIA"},
	},
	{
		pattern: RedactPattern{
			Label: "API key param",
			Regex: jsre.MustCompile(`((?:api[_-]?key|apikey|access[_-]?key|secret[_-]?key|token|password|passwd|pwd|secret)\s*[=:]\s*)([^\s\r\n,;&"'\[]+)`, "gi"),
		},
		replacement: "${1}[REDACTED:API key param]",
		required:    []string{"apikey", "api_key", "api-key", "accesskey", "access_key", "access-key", "secretkey", "secret_key", "secret-key", "token", "password", "passwd", "pwd", "secret"},
		fold:        true,
		separator:   true,
	},
	{
		pattern: RedactPattern{
			Label: "Private key block",
			Regex: jsre.MustCompile(`(-----BEGIN\s+(?:RSA\s+)?PRIVATE\s+KEY-----)([\s\S]*?)(-----END\s+(?:RSA\s+)?PRIVATE\s+KEY-----)`, "g"),
		},
		replacement: "${1}[REDACTED:Private key block]${3}",
		required:    []string{"-----BEGIN"},
	},
	{
		pattern: RedactPattern{
			Label: "GitHub token",
			Regex: jsre.MustCompile(`(gh[pousr]_[a-zA-Z0-9]{20,})`, "g"),
		},
		replacement: "[REDACTED:GitHub token]",
		required:    []string{"gh"},
	},
	{
		pattern: RedactPattern{
			Label: "GitLab PAT",
			Regex: jsre.MustCompile(`(glpat-[A-Za-z0-9_\-]{20,})`, "g"),
		},
		replacement: "[REDACTED:GitLab PAT]",
		required:    []string{"glpat-"},
	},
	{
		pattern: RedactPattern{
			Label: "OpenAI key",
			Regex: jsre.MustCompile(`(sk-[A-Za-z0-9]{20,})`, "g"),
		},
		replacement: "[REDACTED:OpenAI key]",
		required:    []string{"sk-"},
	},
	{
		pattern: RedactPattern{
			Label: "Anthropic key",
			Regex: jsre.MustCompile(`(sk-ant-[A-Za-z0-9_\-]{20,})`, "g"),
		},
		replacement: "[REDACTED:Anthropic key]",
		required:    []string{"sk-ant-"},
	},
	{
		pattern: RedactPattern{
			Label: "npm token",
			Regex: jsre.MustCompile(`(npm_[A-Za-z0-9]{10,})`, "g"),
		},
		replacement: "[REDACTED:npm token]",
		required:    []string{"npm_"},
	},
	{
		pattern: RedactPattern{
			Label: "JWT",
			Regex: jsre.MustCompile(`(eyJ[A-Za-z0-9_\-]{10,}\.[A-Za-z0-9_\-]{10,}\.[A-Za-z0-9_\-]*)`, "g"),
		},
		replacement: "[REDACTED:JWT]",
		required:    []string{"eyJ"},
	},
	{
		pattern: RedactPattern{
			Label: "Database URL",
			Regex: jsre.MustCompile(`((?:postgres(?:ql)?|mysql|mongodb(?:\+srv)?|rediss?):\/\/[^\s]*:)([^\s]+)(@)`, "g"),
		},
		replacement: "${1}[REDACTED:Database URL]${3}",
		required:    []string{"postgres", "mysql", "mongodb", "redis"},
	},
	{
		pattern: RedactPattern{
			Label: "Generic long secret",
			Regex: jsre.MustCompile(`((?:key|token|secret|password|credential|auth)\s*[=:]\s*['"]?)([a-zA-Z0-9+/=\-_]{32,})(['"]?)`, "gi"),
		},
		replacement: "${1}[REDACTED:Generic long secret]${3}",
		required:    []string{"key", "token", "secret", "password", "credential", "auth"},
		fold:        true,
		separator:   true,
	},
}

// redactionCount mirrors the TS module-level counter (incremented, never read).
var redactionCount atomic.Int64

// redactSecrets replaces every known secret shape with a labelled marker.
// port of src/compression/redact.ts:redactSecrets
func RedactSecrets(input string) string {
	result := input

	var earliest [maxRedactRules]int
	var candidates [maxRedactRules][]int
	nonASCII := scanRedactStarts(result, &earliest, &candidates, 0)
	dirty := false
	for ruleIndex, rule := range patterns {
		if dirty {
			nonASCII = scanRedactStarts(result, &earliest, &candidates, ruleIndex)
			dirty = false
		}
		possible := earliest[ruleIndex] >= 0
		start := earliest[ruleIndex]
		if len(rule.required) == 0 {
			possible = true
			start = 0
		} else if rule.fold && nonASCII {
			possible = true
			start = 0
		}
		if !possible {
			continue
		}
		regex := rule.pattern.Regex
		var matches [][]int
		if len(rule.required) > 0 && !(rule.fold && nonASCII) {
			lastEnd := 0
			for _, pos := range candidates[ruleIndex] {
				if pos < lastEnd {
					continue
				}
				match := rule.anchored.FindStringSubmatchIndex(result[pos:])
				if match == nil {
					continue
				}
				for i, index := range match {
					if index >= 0 {
						match[i] = index + pos
					}
				}
				matches = append(matches, match)
				lastEnd = match[1]
			}
		} else {
			matches = regex.FindAllStringSubmatchIndex(result[start:], -1)
			for _, match := range matches {
				for i, index := range match {
					if index >= 0 {
						match[i] = index + start
					}
				}
			}
		}
		if len(matches) == 0 {
			continue
		}
		var replaced strings.Builder
		replaced.Grow(len(result))
		last := 0
		changed := false
		for _, match := range matches {
			redactionCount.Add(1)
			replaced.WriteString(result[last:match[0]])
			expanded := regex.ExpandString(nil, rule.replacement, result, match)
			if string(expanded) != result[match[0]:match[1]] {
				changed = true
			}
			replaced.Write(expanded)
			last = match[1]
		}
		replaced.WriteString(result[last:])
		if changed {
			result = replaced.String()
			dirty = true
		}
	}

	return result
}
