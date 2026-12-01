//go:build race

package warden

// slower is how much longer a timed test may take in this build. The race
// detector makes the 400-segment line about seven times slower.
const slower = 10
