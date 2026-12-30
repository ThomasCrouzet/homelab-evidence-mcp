//go:build !linux && !darwin

package mcpserver

// rssSourceName names the RSS read of this platform for the load report.
// This platform has no RSS read method, so the report records "none".
const rssSourceName = loadRSSSourceNone

// processRSSBytes reports no RSS value on this platform. The load report
// then records a null peak_rss_bytes and the rss_source value "none".
func processRSSBytes() (uint64, bool) {
	return 0, false
}
