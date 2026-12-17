//go:build race

package main

// The race detector instruments the pure-Go SQLite driver itself. Keep running
// the full load workload under -race with a calibrated budget instead of
// skipping it.
const raceDetectorEnabled = true
