//go:build parityblood

package redactparity

import (
	"math/rand"
	"strings"
	"testing"

	"github.com/groobybugs/cave-tools/go/internal/compression"
)

type strCase struct {
	name  string
	input string
}

func redactCases() []strCase {
	repeat := strings.Repeat
	return []strCase{
		// redact_test.go
		{"bearer token", "Authorization: Bearer sk-live-abc123xyz789secret"},
		{"lowercase bearer", "bearer abcdefgh12345678"},
		{"authorization header basic", "authorization: Basic dXNlcjpwYXNz"},
		{"aws key wins over api key param", "api_key=AKIAIOSFODNN7EXAMPLE"},
		{"aws key", "id AKIAABCDEFGHIJKLMNOP x"},
		{"github token", "export GH ghp_abcdefghijklmnopqrstuvwxyz0123456789 done"},
		{"anthropic key", "my key sk-ant-abcdefghijklmnopqrstuvwxyz12345 end"},
		{"openai key", "key sk-abcdefghijklmnopqrstuvwxyz12345 end"},
		{"gitlab pat", "glpat-abcdefghijklmnopqrst"},
		{"npm token", "npm_abcdefghijklmnop"},
		{"jwt", "jwt eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.abcdefghij"},
		{"database url keeps the at sign", "postgres://user:s3cr3tp4ss@host:5432/db"},
		{"postgresql url", "postgresql://app:s3cret@db/x"},
		{"mongodb srv url", "mongodb+srv://u:pw1@c.example.net/db"},
		{"redis url with empty user", "redis://:pw@cache:6379"},
		{"rediss url", "rediss://u:pw2@cache:6380"},
		{"api key param beats github token", "token=ghp_abcdefghijklmnopqrstuvwxyz0123456789"},
		{"generic long secret double quotes", "password = \"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\""},
		{"generic long secret single quotes", "client_secret: 'BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB'"},
		{"rsa private key block", "-----BEGIN RSA PRIVATE KEY-----\nMIIEow\n-----END RSA PRIVATE KEY-----"},
		{"private key block", "-----BEGIN PRIVATE KEY-----\nMIIEow\n-----END PRIVATE KEY-----"},
		{"no secret", "nothing secret here"},
		{"already redacted github token", "export GH [REDACTED:GitHub token] done"},
		{"already redacted anthropic key", "my key [REDACTED:Anthropic key] end"},
		{"already redacted aws key", "id [REDACTED:AWS key] x"},
		{"already redacted api key param", "token=[REDACTED:API key param]"},
		{"nbsp bearer token", "Authorization: Bearer\u00a0abcdef123456"},
		{"nbsp bearer token alone", "bearer\u00a0abcdefgh12345678"},
		{"nbsp authorization header", "authorization: Basic\u00a0dXNlcjpwYXNz"},
		{"bom before bearer", "Authorization:\ufeffBearer\u00a0abcdef123456"},

		// redact_differential_test.go
		{"bearer start", "bearer abcdefgh"},
		{"bearer middle", "prefix bearer abcdefgh suffix"},
		{"bearer end", "prefix bearer abcdefgh"},
		{"bearer min-1", "bearer abcdefg"},
		{"bearer case", "BEARER ABCDEFGH"},
		{"authorization basic", "authorization: Basic dXNlcjpwYXNz"},
		{"authorization bearer", "AUTHORIZATION:\u00a0Bearer abcdefgh"},
		{"authorization token", "authorization:\u2028token\u2029abcdefgh"},
		{"aws start", "AKIAIOSFODNN7EXAMPLE"},
		{"aws middle", "id AKIAABCDEFGHIJKLMNOP x"},
		{"aws min-1", "AKIAABCDEFGHIJKLMNO"},
		{"api-key hyphen", "api-key=abcdefgh"},
		{"api_key underscore", "api_key: abcdefgh"},
		{"apikey no separator", "apikey=abcdefgh"},
		{"access-key hyphen", "access-key=abcdefgh"},
		{"access_key underscore", "access_key: abcdefgh"},
		{"accesskey no separator", "accesskey=abcdefgh"},
		{"secret-key hyphen", "secret-key=abcdefgh"},
		{"secret_key underscore", "secret_key: abcdefgh"},
		{"secretkey no separator", "secretkey=abcdefgh"},
		{"token", "token=abcdefgh"},
		{"password", "password=abcdefgh"},
		{"passwd", "passwd=abcdefgh"},
		{"pwd", "pwd=abcdefgh"},
		{"secret", "secret=abcdefgh"},
		{"api-key wrong separator", "api-key abcdefgh"},
		{"private key multiline", "-----BEGIN RSA PRIVATE KEY-----\nMIIEow\n-----END RSA PRIVATE KEY-----"},
		{"private key no newline", "-----BEGIN PRIVATE KEY-----MIIEow-----END PRIVATE KEY-----"},
		{"private key already redacted", "-----BEGIN PRIVATE KEY-----[REDACTED:Private key block]-----END PRIVATE KEY-----"},
		{"github", "ghp_abcdefghijklmnopqrstuvwxyz0123456789"},
		{"github min-1", "ghp_" + repeat("a", 19)},
		{"github min", "ghp_" + repeat("a", 20)},
		{"github all prefixes", "gho_abcdefghijklmnopqrst ghu_abcdefghijklmnopqrst ghs_abcdefghijklmnopqrst ghr_abcdefghijklmnopqrst"},
		{"gitlab", "glpat-abcdefghijklmnopqrst"},
		{"gitlab min-1", "glpat-" + repeat("a", 19)},
		{"gitlab min", "glpat-" + repeat("a", 20)},
		{"openai", "sk-abcdefghijklmnopqrstuvwxyz12345"},
		{"openai min-1", "sk-" + repeat("a", 19)},
		{"openai min", "sk-" + repeat("a", 20)},
		{"anthropic", "sk-ant-abcdefghijklmnopqrstuvwxyz12345"},
		{"anthropic min-1", "sk-ant-" + repeat("a", 19)},
		{"anthropic min", "sk-ant-" + repeat("a", 20)},
		{"npm", "npm_abcdefghijklmnop"},
		{"npm min-1", "npm_abcdefghi"},
		{"jwt", "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.abcdefghij"},
		{"jwt min-1 first segment", "eyJ" + repeat("a", 9) + "." + repeat("b", 10) + ".c"},
		{"jwt min first segment", "eyJ" + repeat("a", 10) + "." + repeat("b", 10) + ".c"},
		{"jwt min-1 second segment", "eyJ" + repeat("a", 10) + "." + repeat("b", 9) + ".c"},
		{"jwt min second segment", "eyJ" + repeat("a", 10) + "." + repeat("b", 10) + ".c"},
		{"api-key uppercase", "API-KEY=abcdefgh"},
		{"token uppercase", "TOKEN=abcdefgh"},
		{"password uppercase", "PASSWORD=abcdefgh"},
		{"secret-key uppercase", "SECRET-KEY=abcdefgh"},
		{"database postgres", "postgres://user:s3cr3tp4ss@host:5432/db"},
		{"database postgresql", "postgresql://app:s3cret@db/x"},
		{"database mysql", "mysql://u:p@host/db"},
		{"database mongodb", "mongodb://u:p@host/db"},
		{"database mongodb srv", "mongodb+srv://u:pw1@c.example.net/db"},
		{"database redis empty user", "redis://:pw@cache:6379"},
		{"database rediss", "rediss://u:pw2@cache:6380"},
		{"generic key", "key=" + repeat("a", 32)},
		{"generic token", "token=" + repeat("a", 32)},
		{"generic secret", "secret:" + repeat("a", 32)},
		{"generic password", "password=" + repeat("a", 32)},
		{"generic credential", "credential=" + repeat("a", 32)},
		{"generic auth", "auth=" + repeat("a", 32)},
		{"generic quoted", "password = \"" + repeat("b", 32) + "\""},
		{"generic single quoted", "secret: '" + repeat("b", 32) + "'"},
		{"generic min-1", "key=" + repeat("a", 31)},
		{"nbsp bearer", "Authorization: Bearer\u00a0abcdef123456"},
		{"bom bearer", "Authorization:\ufeffBearer\u00a0abcdef123456"},
		{"line separator bearer", "bearer\u2028abcdefgh"},
		{"paragraph separator bearer", "bearer\u2029abcdefgh"},
		{"nbsp generic", "key\u00a0=\u00a0" + repeat("a", 32)},
		{"bom generic", "key\ufeff=\ufeff" + repeat("a", 32)},
		{"line separator generic", "key\u2028=\u2029" + repeat("a", 32)},
		{"paragraph separator generic", "key\u2029=\u2028" + repeat("a", 32)},
		{"newline generic", "key=\n" + repeat("a", 32)},
		{"emoji cjk", "😀 中文 token=ghp_abcdefghijklmnopqrstuvwxyz0123456789 中文 😀"},
		{"emoji before aws", "😀中文 AKIAIOSFODNN7EXAMPLE"},
		{"cjk before private key", "中文-----BEGIN PRIVATE KEY-----\nMIIEow\n-----END PRIVATE KEY-----"},
		{"kelvin token", "to\u212aen=abcdefgh"},
		{"long s password", "pa\u017fsword=abcdefgh"},
		{"kelvin generic", "\u212aey=" + repeat("a", 32)},
		{"long s generic", "pa\u017fecret=" + repeat("a", 32)},
		{"invalid before bearer replacement", "\ufffd\ufffd bearer abcdefgh"},
		{"invalid inside bearer replacement", "bearer abcdef\ufffdgh"},
		{"invalid before aws replacement", "\ufffdAKIAIOSFODNN7EXAMPLE"},
		{"invalid before generic replacement", "\ufffdkey=" + repeat("a", 32)},
		{"multiple bearer", "bearer abcdefgh bearer ijklmnop"},
		{"multiple generic", "key=" + repeat("a", 32) + " token=" + repeat("b", 32)},
		{"multiple classes", "bearer abcdefgh AKIAIOSFODNN7EXAMPLE token=ghp_abcdefghijklmnopqrstuvwxyz0123456789"},
		{"aws before api", "api_key=AKIAIOSFODNN7EXAMPLE"},
		{"private key containing token", "-----BEGIN PRIVATE KEY-----\ntoken=abcdefgh\n-----END PRIVATE KEY-----"},
		{"bearer label then status", "bearer abcdefgh\nstatus=200\n"},
		{"generic after bearer label", "bearer abcdefgh token=" + repeat("a", 32)},
		{"quoted generic after api label", "token=abcdefgh password='" + repeat("b", 32) + "'"},
		{"long generic 1680", "key=" + repeat("a", 1680)},
		{"long generic 3000", "key=" + repeat("a", 3000)},
		{"late secret baseline", repeat("ordinary log line\n", 200) + "token=ghp_abcdefghijklmnopqrstuvwxyz0123456789"},

		// Additional embedded / overlapping / near-miss coverage.
		{"json embedded", "{\"api_key\":\"AKIAIOSFODNN7EXAMPLE\",\"note\":\"Authorization: Bearer abcdefgh\"}"},
		{"embedded in word", "monkey=" + repeat("a", 32)},
		{"embedded bearer word", "token=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa bearer=abcdefgh"},
		{"overlap bearer and authorization", "authorization: Bearer abcdefgh"},
		{"overlap authorization token", "authorization: token abcdefgh"},
		{"multi-line mixed", "prefix line\ntoken=abcdefgh\npassword = \"" + repeat("a", 32) + "\"\nsuffix line"},
		{"multi private keys", "-----BEGIN PRIVATE KEY-----\nA\n-----END PRIVATE KEY-----\n-----BEGIN RSA PRIVATE KEY-----\nB\n-----END RSA PRIVATE KEY-----"},
		{"private key already redacted with token before", "token=abcdefgh\n-----BEGIN PRIVATE KEY-----[REDACTED:Private key block]-----END PRIVATE KEY-----"},
		{"all whitespace separator", "key \t\v\f\r\n= " + repeat("a", 32)},
		{"other database schemes not matched", "sqlite://user:pw@host/db"},
		{"database missing at", "postgres://user:pw@host/db"},
		{"api key wrong separator embedded", "token : " + repeat("a", 32)},
		{"generic key length 32 with slash plus eq", "key=abcd+/=" + repeat("z", 27)},
		{"generic quoted longer", "password=\"" + repeat("a", 33) + "\""},
		{"empty", ""},
		{"just marker", "[REDACTED:Private key block]"},
		{"ambiguous lower api", "api-key: AKIAIOSFODNN7EXAMPLE"},
		{"unicode long s near miss", "pa\u017fsword=abcdefgh"},
		{"unicode kelvin generic", "\u212aey=" + repeat("a", 32)},
	}
}

func TestRedactSecretsParity(t *testing.T) {
	cases := redactCases()
	reqs := make([]map[string]any, 0, len(cases)*2)
	labels := make([]string, 0, len(cases)*2)
	wants := make([]any, 0, len(cases)*2)
	for _, c := range cases {
		reqs = append(reqs, makeReq("redact_secrets", map[string]any{"s1": c.input}))
		labels = append(labels, c.name)
		wants = append(wants, compression.RedactSecrets(c.input))
	}
	for _, c := range cases {
		once := compression.RedactSecrets(c.input)
		reqs = append(reqs, makeReq("redact_secrets", map[string]any{"s1": once}))
		labels = append(labels, c.name+" (idempotent)")
		wants = append(wants, compression.RedactSecrets(once))
	}
	replies := runProbeLines(t, reqs)
	compareProbeValues(t, labels, replies, wants)
}

func randomRedactInput(rng *rand.Rand, i int) string {
	alphabets := []string{
		"abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789 =:._-/\"'\n\t",
		"abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789 =:;_-,&[]{}()!?\r\n",
		"\u00a0\ufeff\u2028\u2029\u212a\u017f😀中文é\u000b\u000c",
	}
	fragments := []string{
		"bearer abcdefgh", "Bearer abcdefgh1234", "Authorization: Basic dXNlcjpwYXNz",
		"authorization: token abcdefgh", "AKIAIOSFODNN7EXAMPLE", "api-key=abcdefgh",
		"api_key=abcdefgh", "apikey=abcdefgh", "access-key=abcdefgh", "access_key=abcdefgh",
		"accesskey=abcdefgh", "secret-key=abcdefgh", "secret_key=abcdefgh", "secretkey=abcdefgh",
		"token=abcdefgh", "password=abcdefgh", "passwd=abcdefgh", "pwd=abcdefgh", "secret=abcdefgh",
		"ghp_abcdefghijklmnopqrstuvwxyz0123456789",
		"gho_abcdefghijklmnopqrst", "ghu_abcdefghijklmnopqrst", "ghs_abcdefghijklmnopqrst", "ghr_abcdefghijklmnopqrst",
		"glpat-abcdefghijklmnopqrst", "sk-abcdefghijklmnopqrstuvwxyz12345",
		"sk-ant-abcdefghijklmnopqrstuvwxyz12345", "npm_abcdefghijklmnop",
		"eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.abcdefghij",
		"postgres://user:s3cr3tp4ss@host:5432/db", "mysql://u:p@host/db",
		"mongodb+srv://u:pw1@c.example.net/db", "redis://:pw@cache:6379",
		"rediss://u:pw2@cache:6380", "key=" + strings.Repeat("a", 32),
		"token=" + strings.Repeat("b", 32), "password = \"" + strings.Repeat("c", 32) + "\"",
		"secret: '" + strings.Repeat("d", 32) + "'",
		"-----BEGIN PRIVATE KEY-----\nMIIEow\n-----END PRIVATE KEY-----",
		"-----BEGIN RSA PRIVATE KEY-----\nMIIEow\n-----END RSA PRIVATE KEY-----",
		"[REDACTED:Bearer token]", "[REDACTED:Generic long secret]", "[REDACTED:API key param]",
		"key=\n" + strings.Repeat("e", 32),
	}
	alphabetRunes := []rune(alphabets[rng.Intn(len(alphabets))])
	n := rng.Intn(120)
	runes := make([]rune, 0, n+64)
	for j := 0; j < n; j++ {
		runes = append(runes, alphabetRunes[rng.Intn(len(alphabetRunes))])
	}
	if rng.Intn(2) == 0 {
		fragRunes := []rune(fragments[rng.Intn(len(fragments))])
		at := rng.Intn(len(runes) + 1)
		combined := make([]rune, 0, len(runes)+len(fragRunes))
		combined = append(combined, runes[:at]...)
		combined = append(combined, fragRunes...)
		combined = append(combined, runes[at:]...)
		runes = combined
	}
	if rng.Intn(5) == 0 {
		prefix := []rune("\ufffd")
		at := rng.Intn(len(runes) + 1)
		combined := make([]rune, 0, len(runes)+1)
		combined = append(combined, runes[:at]...)
		combined = append(combined, prefix...)
		combined = append(combined, runes[at:]...)
		runes = combined
	}
	// Keep the label distinguishable across iterations while preserving the
	// generated text's own content.
	_ = i
	return string(runes)
}

func TestRedactSecretsRandomParity(t *testing.T) {
	rng := rand.New(rand.NewSource(42))
	const total = 2500
	inputs := make([]string, total)
	for i := 0; i < total; i++ {
		inputs[i] = randomRedactInput(rng, i)
	}
	reqs := make([]map[string]any, total)
	labels := make([]string, total)
	wants := make([]any, total)
	for i, input := range inputs {
		reqs[i] = makeReq("redact_secrets", map[string]any{"s1": input})
		labels[i] = shortLabel("redact_random", input)
		wants[i] = compression.RedactSecrets(input)
	}
	replies := runProbeLines(t, reqs)
	compareProbeValues(t, labels, replies, wants)
}

func TestRedactionCounterProbe(t *testing.T) {
	reqs := []map[string]any{
		makeReq("reset_redaction_count", nil),
		makeReq("redact_secrets", map[string]any{"s1": "bearer abcdefgh bearer ijklmnop"}),
		makeReq("redaction_count", nil),
		makeReq("redact_secrets", map[string]any{"s1": "-----BEGIN PRIVATE KEY-----\nMIIEow\n-----END PRIVATE KEY-----"}),
		makeReq("redact_secrets", map[string]any{"s1": "-----BEGIN PRIVATE KEY-----[REDACTED:Private key block]-----END PRIVATE KEY-----"}),
		makeReq("redaction_count", nil),
	}
	replies := runProbeLines(t, reqs)
	wants := []any{true, "bearer [REDACTED:Bearer token] bearer [REDACTED:Bearer token]", int64(2),
		"-----BEGIN PRIVATE KEY-----[REDACTED:Private key block]-----END PRIVATE KEY-----",
		"-----BEGIN PRIVATE KEY-----[REDACTED:Private key block]-----END PRIVATE KEY-----", int64(4)}
	labels := []string{"reset counter", "redact bearer", "counter after 2", "redact private key", "redact already redacted", "counter after 2 more"}
	compareProbeValues(t, labels, replies, wants)
}
