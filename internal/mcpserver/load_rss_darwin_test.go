//go:build darwin

package mcpserver

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
)

// rssSourceName names the RSS read of this platform for the load report.
const rssSourceName = "ps"

// processRSSBytes reads the resident set size of the test process with ps.
// The rss column counts kilobytes.
func processRSSBytes() (uint64, bool) {
	out, err := exec.Command("ps", "-o", "rss=", "-p", strconv.Itoa(os.Getpid())).Output()
	if err != nil {
		return 0, false
	}
	kb, err := strconv.ParseUint(strings.TrimSpace(string(out)), 10, 64)
	if err != nil {
		return 0, false
	}
	return kb * 1024, true
}
