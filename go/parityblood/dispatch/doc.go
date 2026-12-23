//go:build parityblood

// Package dispatchparity compares the Blood port of go/internal/server
// dispatch.go, tool_list.go and index.go pure helpers against the real Go
// implementation, reached through a temporary test file inside a temp copy of
// package server (never editing go/internal).
package dispatchparity
