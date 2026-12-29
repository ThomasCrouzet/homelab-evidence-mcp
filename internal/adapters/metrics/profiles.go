package metrics

// The evidence profile allowlists of docs/sources/metrics.md. They are the
// single source of truth: the profile tests in this package and the docscheck
// test in internal/docscheck both read them, so the documented examples, the
// test allowlists, and the fixtures cannot drift apart.
//
// The fixtures follow katbyte/zfs-exporter v0.1.2 and DRuggeri/nut_exporter
// v3.3.0. Neither exporter sends a sample timestamp, so every item states the
// collection time and source_time_known false.

// ZFSProfileFamilies is the family allowlist of the ZFS storage profile.
var ZFSProfileFamilies = []string{
	"zfs_up",
	"zfs_pool_state",
	"zfs_pool_errors_total",
	"zfs_pool_data_errors",
	"zfs_pool_size_bytes",
	"zfs_pool_allocated_bytes",
	"zfs_pool_usable_bytes",
	"zfs_pool_scrub_state",
	"zfs_pool_scrub_start_timestamp_seconds",
	"zfs_pool_scrub_end_timestamp_seconds",
	"zfs_pool_scrub_done_ratio",
	"zfs_pool_scrub_examined_bytes",
	"zfs_pool_scrub_to_examine_bytes",
	"zfs_pool_scrub_errors",
	"zfs_vdev_state",
	"zfs_vdev_errors_total",
}

// ZFSProfileLabels is the label allowlist of the ZFS storage profile.
var ZFSProfileLabels = []string{"pool", "state", "error", "class", "vdev"}

// NUTProfileFamilies is the family allowlist of the NUT UPS profile. The
// exporter must run with a --nut.vars_enable list that names every variable
// behind these families, because the default list of nut_exporter v3.3.0
// omits battery.charge.low, battery.runtime, and battery.runtime.low.
var NUTProfileFamilies = []string{
	"network_ups_tools_ups_status",
	"network_ups_tools_battery_charge",
	"network_ups_tools_battery_charge_low",
	"network_ups_tools_battery_runtime",
	"network_ups_tools_battery_runtime_low",
	"network_ups_tools_ups_load",
}

// NUTProfileLabels is the label allowlist of the NUT UPS profile.
var NUTProfileLabels = []string{"flag"}
