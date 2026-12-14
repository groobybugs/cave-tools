//go:build !linux

package runtime

func processIdentitySupported() bool {
	return false
}

func readProcessBirthIdentity(pid int) (string, bool) {
	return "", false
}
