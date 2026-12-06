package quality

import "testing"

func TestCutoffUnmet(t *testing.T) {
	profile := func(upgrades bool, cutoff int) *QualityProfile {
		return &QualityProfile{UpgradeAllowed: upgrades, Cutoff: cutoff}
	}
	cases := []struct {
		name    string
		profile *QualityProfile
		current *InstalledVersion
		want    bool
	}{
		{"below cutoff", profile(true, 10), &InstalledVersion{QualityID: 9}, true},
		{"at cutoff", profile(true, 10), &InstalledVersion{QualityID: 10}, false},
		{"above cutoff", profile(true, 10), &InstalledVersion{QualityID: 11}, false},
		{"upgrades disabled", profile(false, 10), &InstalledVersion{QualityID: 9}, false},
		{"unknown current", profile(true, 10), &InstalledVersion{QualityID: 1}, false},
		{"no current", profile(true, 10), nil, false},
		{"no profile", nil, &InstalledVersion{QualityID: 9}, false},
		{"missing cutoff quality", profile(true, 99), &InstalledVersion{QualityID: 15}, true},
	}
	for _, tc := range cases {
		if got := CutoffUnmet(tc.profile, tc.current); got != tc.want {
			t.Errorf("%s: CutoffUnmet = %v, want %v", tc.name, got, tc.want)
		}
	}
}
