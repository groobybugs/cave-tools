// Package runtime holds the per-call execution context.
//
// Progress reporting rides the call context like CallContext does: MCP
// handlers can attach a reporter for the request's progressToken, and long
// waits read it without threading an extra parameter through every layer.
package runtime

import (
	"context"
	"time"
)

// ProgressReporter emits one MCP notifications/progress update. progress and
// total are seconds for bash_status waits; message is a short status line.
type ProgressReporter func(progress, total float64, message string)

// ProgressInterval is how long a blocking wait runs between progress updates.
// Tests may shorten it.
var ProgressInterval = 15 * time.Second

type progressReporterKey struct{}

// WithProgressReporter attaches reporter to ctx.
func WithProgressReporter(ctx context.Context, reporter ProgressReporter) context.Context {
	if reporter == nil {
		return ctx
	}
	return context.WithValue(ctx, progressReporterKey{}, reporter)
}

// ProgressReporterFrom returns the reporter attached to ctx, or nil.
func ProgressReporterFrom(ctx context.Context) ProgressReporter {
	if ctx == nil {
		return nil
	}
	reporter, _ := ctx.Value(progressReporterKey{}).(ProgressReporter)
	return reporter
}
