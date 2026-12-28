//go:build !(darwin || dragonfly || freebsd || linux || netbsd || openbsd)

package tfcheck

// lockFile does nothing here: two validations at the same time are not
// prevented from interfering with each other on this platform.
func lockFile(string, func()) (unlock func(), err error) {
	return func() {}, nil
}
