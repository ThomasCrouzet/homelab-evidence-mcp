//go:build !race

package mcpserver

// loadRaceBuild reports whether the test binary builds with the race
// detector. The load report records it, because the race build changes the
// memory peaks of a scenario.
const loadRaceBuild = false
