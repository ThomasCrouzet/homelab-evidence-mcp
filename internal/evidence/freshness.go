package evidence

import (
	"fmt"
	"time"
)

// FreshnessThresholds defines the age boundaries of the freshness categories.
// A profile names one set of thresholds. The configuration selects a profile
// globally and per source.
type FreshnessThresholds struct {
	// LiveMaxAge bounds the age of an observation for the live category.
	LiveMaxAge time.Duration
	// RecentMaxAge bounds the age for the recent category. An older
	// observation is stale.
	RecentMaxAge time.Duration
	// FutureTolerance is the allowed lead of a source clock over the server
	// clock. A larger lead marks the observation as unknown.
	FutureTolerance time.Duration
}

// The named freshness profiles. The normal profile keeps the thresholds of
// the first release, so an existing configuration keeps its effective values.
const (
	// ProfileFast fits a source that observes fast changes, such as a log
	// stream or a live endpoint check.
	ProfileFast = "fast"
	// ProfileNormal keeps the original global thresholds of 2 and 15 minutes.
	ProfileNormal = "normal"
	// ProfileSlow fits a source that observes slow changes, such as a
	// firmware state or a daily backup report.
	ProfileSlow = "slow"
)

// ProfileThresholds gives the thresholds of a named profile. An empty name
// selects the normal profile. An unknown name returns an error.
func ProfileThresholds(name string) (FreshnessThresholds, error) {
	switch name {
	case "", ProfileNormal:
		return FreshnessThresholds{
			LiveMaxAge:      2 * time.Minute,
			RecentMaxAge:    15 * time.Minute,
			FutureTolerance: 2 * time.Minute,
		}, nil
	case ProfileFast:
		return FreshnessThresholds{
			LiveMaxAge:      30 * time.Second,
			RecentMaxAge:    2 * time.Minute,
			FutureTolerance: 30 * time.Second,
		}, nil
	case ProfileSlow:
		return FreshnessThresholds{
			LiveMaxAge:      15 * time.Minute,
			RecentMaxAge:    time.Hour,
			FutureTolerance: 5 * time.Minute,
		}, nil
	default:
		return FreshnessThresholds{}, fmt.Errorf("unknown freshness profile %q", name)
	}
}

// ProfileNames gives the accepted profile names in documentation order.
func ProfileNames() []string {
	return []string{ProfileFast, ProfileNormal, ProfileSlow}
}

// ComputeFreshnessWith gives a freshness category for an age relative to now,
// using the given thresholds. A zero observed time is unknown. A source time
// ahead of now beyond the future tolerance is unknown.
func ComputeFreshnessWith(observed, now time.Time, thresholds FreshnessThresholds) Freshness {
	if observed.IsZero() {
		return FreshnessUnknown
	}
	age := now.Sub(observed)
	if age < 0 {
		if -age < thresholds.FutureTolerance {
			return FreshnessLive
		}
		return FreshnessUnknown
	}
	switch {
	case age <= thresholds.LiveMaxAge:
		return FreshnessLive
	case age <= thresholds.RecentMaxAge:
		return FreshnessRecent
	default:
		return FreshnessStale
	}
}
