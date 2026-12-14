//go:build linux

package runtime

import (
	"os"
	"strconv"
	"strings"
)

func processIdentitySupported() bool {
	return true
}

// readProcessBirthIdentity returns field 22 (starttime) of /proc/<pid>/stat,
// the kernel's birth identity for the process.
func readProcessBirthIdentity(pid int) (string, bool) {
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return "", false
	}
	text := string(data)
	// The comm field (field 2) is parenthesized and may contain spaces or ')'.
	closeParen := strings.LastIndexByte(text, ')')
	if closeParen < 0 || closeParen+2 >= len(text) {
		return "", false
	}
	fields := strings.Fields(text[closeParen+2:])
	// fields[0] is field 3 (state); field 22 is at index 22-3 = 19.
	if len(fields) <= 19 {
		return "", false
	}
	state := fields[0]
	if state == "Z" || state == "X" || state == "x" {
		return "", false
	}
	startTime := fields[19]
	if startTime == "" {
		return "", false
	}
	for i := 0; i < len(startTime); i++ {
		if startTime[i] < '0' || startTime[i] > '9' {
			return "", false
		}
	}
	return startTime, true
}
