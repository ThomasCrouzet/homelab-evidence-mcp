//go:build linux

package mcpserver

import (
	"os"
	"strconv"
	"strings"
)

// rssSourceName names the RSS read of this platform for the load report.
const rssSourceName = "proc_self_statm"

// processRSSBytes reads the resident set size of the test process from
// /proc/self/statm. The second field counts the resident pages.
func processRSSBytes() (uint64, bool) {
	data, err := os.ReadFile("/proc/self/statm")
	if err != nil {
		return 0, false
	}
	fields := strings.Fields(string(data))
	if len(fields) < 2 {
		return 0, false
	}
	pages, err := strconv.ParseUint(fields[1], 10, 64)
	if err != nil {
		return 0, false
	}
	return pages * uint64(os.Getpagesize()), true
}
