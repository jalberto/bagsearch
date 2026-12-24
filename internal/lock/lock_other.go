//go:build !unix

package lock

// File does not lock where flock is missing: two processes may then do the
// same work at once.
func File(string) (func(), error) { return func() {}, nil }
