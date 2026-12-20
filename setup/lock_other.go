//go:build !unix

package setup

// lockFile does not lock where flock is missing: two processes may then
// download at once.
func lockFile(string) (func(), error) { return func() {}, nil }
