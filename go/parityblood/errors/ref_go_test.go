//go:build parityblood

package errorsparity

import (
	_ "unsafe"

	_ "github.com/groobybugs/cave-tools/go/internal/runtime"
)

//go:linkname goOrcaRedactSecrets github.com/groobybugs/cave-tools/go/internal/runtime.orcaRedactSecrets
func goOrcaRedactSecrets(input string) string

//go:linkname goOrcaNotifyEnabled github.com/groobybugs/cave-tools/go/internal/runtime.orcaNotifyEnabled
func goOrcaNotifyEnabled() bool

//go:linkname goOrcaJobSucceeded github.com/groobybugs/cave-tools/go/internal/runtime.orcaJobSucceeded
func goOrcaJobSucceeded(exitCode *int64, signal *string) bool

//go:linkname goOrcaOutputMode github.com/groobybugs/cave-tools/go/internal/runtime.orcaOutputMode
func goOrcaOutputMode() string

//go:linkname goValidOrcaTerminalHandle github.com/groobybugs/cave-tools/go/internal/runtime.validOrcaTerminalHandle
func goValidOrcaTerminalHandle(handle string) bool

//go:linkname goAllowlistedOrcaCommand github.com/groobybugs/cave-tools/go/internal/runtime.allowlistedOrcaCommand
func goAllowlistedOrcaCommand(raw string) string

//go:linkname goOrcaTruncationHint github.com/groobybugs/cave-tools/go/internal/runtime.orcaTruncationHint
func goOrcaTruncationHint(jobID string) string

//go:linkname goStripJobLogHeader github.com/groobybugs/cave-tools/go/internal/runtime.stripJobLogHeader
func goStripJobLogHeader(lines []string) []string

//go:linkname goScrubOrcaPaths github.com/groobybugs/cave-tools/go/internal/runtime.scrubOrcaPaths
func goScrubOrcaPaths(text, logPath string) string

//go:linkname goTruncateOrcaRunes github.com/groobybugs/cave-tools/go/internal/runtime.truncateOrcaRunes
func goTruncateOrcaRunes(text string, maxChars int) (string, bool)

//go:linkname goReadOrcaTail github.com/groobybugs/cave-tools/go/internal/runtime.readOrcaTail
func goReadOrcaTail(logPath string) (string, bool)

//go:linkname goBuildOrcaNotificationBody github.com/groobybugs/cave-tools/go/internal/runtime.buildOrcaNotificationBody
func goBuildOrcaNotificationBody(jobID, logPath string, exitCode *int64, signal *string) string

//go:linkname goNotifyOrcaJobDone github.com/groobybugs/cave-tools/go/internal/runtime.notifyOrcaJobDone
func goNotifyOrcaJobDone(jobID, logPath string, exitCode *int64, signal *string)

//go:linkname goFirstText github.com/groobybugs/cave-tools/go/internal/runtime.firstText
func goFirstText(result any, maxChars ...int) string

//go:linkname goJSSliceUTF16 github.com/groobybugs/cave-tools/go/internal/runtime.jsSliceUTF16
func goJSSliceUTF16(s string, end int) string

//go:linkname goStripErrorPrefix github.com/groobybugs/cave-tools/go/internal/runtime.stripErrorPrefix
func goStripErrorPrefix(text string) string

//go:linkname goResultIsErrorObject github.com/groobybugs/cave-tools/go/internal/runtime.resultIsErrorObject
func goResultIsErrorObject(result any) bool

//go:linkname goAutoFlushDisabledForTests github.com/groobybugs/cave-tools/go/internal/runtime.autoFlushDisabledForTests
var goAutoFlushDisabledForTests bool
