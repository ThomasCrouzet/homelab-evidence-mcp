package evidence

import (
	"testing"
	"time"
)

func TestProfileThresholds_NamedProfiles(t *testing.T) {
	for _, name := range []string{ProfileFast, ProfileNormal, ProfileSlow} {
		thresholds, err := ProfileThresholds(name)
		if err != nil {
			t.Fatalf("ProfileThresholds(%q): %v", name, err)
		}
		if thresholds.LiveMaxAge <= 0 {
			t.Errorf("%s: LiveMaxAge=%v", name, thresholds.LiveMaxAge)
		}
		if thresholds.RecentMaxAge <= thresholds.LiveMaxAge {
			t.Errorf("%s: RecentMaxAge=%v must exceed LiveMaxAge=%v",
				name, thresholds.RecentMaxAge, thresholds.LiveMaxAge)
		}
		if thresholds.FutureTolerance <= 0 {
			t.Errorf("%s: FutureTolerance=%v", name, thresholds.FutureTolerance)
		}
	}
}

func TestProfileThresholds_EmptyUsesNormal(t *testing.T) {
	got, err := ProfileThresholds("")
	if err != nil {
		t.Fatalf("empty profile: %v", err)
	}
	want, _ := ProfileThresholds(ProfileNormal)
	if got != want {
		t.Fatalf("empty profile=%+v, want normal=%+v", got, want)
	}
}

func TestProfileThresholds_RejectsUnknown(t *testing.T) {
	for _, name := range []string{"turbo", "FAST", " fast", "normal "} {
		if _, err := ProfileThresholds(name); err == nil {
			t.Errorf("ProfileThresholds(%q): expected error", name)
		}
	}
}

func TestProfileThresholds_NormalMatchesComputeFreshness(t *testing.T) {
	normal, err := ProfileThresholds(ProfileNormal)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		age  time.Duration
		want Freshness
	}{
		{0, FreshnessLive},
		{time.Minute, FreshnessLive},
		{2 * time.Minute, FreshnessLive},
		{2*time.Minute + time.Second, FreshnessRecent},
		{15 * time.Minute, FreshnessRecent},
		{15*time.Minute + time.Second, FreshnessStale},
		{-time.Minute, FreshnessLive},
		{-(2*time.Minute - time.Second), FreshnessLive},
		{-2 * time.Minute, FreshnessUnknown},
		{-time.Hour, FreshnessUnknown},
	}
	for _, tc := range cases {
		observed := now.Add(-tc.age)
		gotDefault := ComputeFreshness(observed, now)
		gotWith := ComputeFreshnessWith(observed, now, normal)
		if gotDefault != tc.want {
			t.Errorf("age=%v: ComputeFreshness=%v, want %v", tc.age, gotDefault, tc.want)
		}
		if gotWith != tc.want {
			t.Errorf("age=%v: ComputeFreshnessWith(normal)=%v, want %v", tc.age, gotWith, tc.want)
		}
		if gotDefault != gotWith {
			t.Errorf("age=%v: default=%v but normal profile=%v", tc.age, gotDefault, gotWith)
		}
	}
	// A zero observed time is unknown in both paths.
	if ComputeFreshness(time.Time{}, now) != FreshnessUnknown {
		t.Error("zero observed: ComputeFreshness must be unknown")
	}
	if ComputeFreshnessWith(time.Time{}, now, normal) != FreshnessUnknown {
		t.Error("zero observed: ComputeFreshnessWith must be unknown")
	}
}

func TestComputeFreshnessWith_FastProfile(t *testing.T) {
	fast, err := ProfileThresholds(ProfileFast)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	// With the fast profile, an age of one minute is recent, not live.
	observed := now.Add(-time.Minute)
	if got := ComputeFreshnessWith(observed, now, fast); got != FreshnessRecent {
		t.Fatalf("fast profile age=1m: got %v, want %v", got, FreshnessRecent)
	}
	// The default thresholds call the same age live.
	if got := ComputeFreshness(observed, now); got != FreshnessLive {
		t.Fatalf("default age=1m: got %v, want %v", got, FreshnessLive)
	}
}

func TestComputeFreshnessWith_SlowProfile(t *testing.T) {
	slow, err := ProfileThresholds(ProfileSlow)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	// With the slow profile, an age of 20 minutes is recent, not stale.
	observed := now.Add(-20 * time.Minute)
	if got := ComputeFreshnessWith(observed, now, slow); got != FreshnessRecent {
		t.Fatalf("slow profile age=20m: got %v, want %v", got, FreshnessRecent)
	}
	// The default thresholds call the same age stale.
	if got := ComputeFreshness(observed, now); got != FreshnessStale {
		t.Fatalf("default age=20m: got %v, want %v", got, FreshnessStale)
	}
}

func TestProfileNames_CoversNamedProfiles(t *testing.T) {
	names := ProfileNames()
	if len(names) != 3 {
		t.Fatalf("ProfileNames()=%v, want 3 entries", names)
	}
	seen := map[string]bool{}
	for _, name := range names {
		seen[name] = true
		if _, err := ProfileThresholds(name); err != nil {
			t.Errorf("ProfileNames entry %q does not resolve: %v", name, err)
		}
	}
	for _, want := range []string{ProfileFast, ProfileNormal, ProfileSlow} {
		if !seen[want] {
			t.Errorf("ProfileNames() missing %q", want)
		}
	}
}
