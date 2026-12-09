package downloader

import "testing"

func TestNormalizeTorrentState(t *testing.T) {
	cases := map[string]TorrentState{
		"queuedDL": StateQueued, "queuedUP": StateQueued,
		"checkingDL": StateChecking, "checkingUP": StateChecking, "checkingResumeData": StateChecking,
		"metaDL": StateMetadata, "forcedMetaDL": StateMetadata,
		"downloading": StateDownloading, "forcedDL": StateDownloading,
		"stalledDL": StateStalled,
		"pausedDL":  StatePaused, "pausedUP": StatePaused,
		"stoppedDL": StatePaused, "stoppedUP": StatePaused,
		"uploading": StateSeeding, "forcedUP": StateSeeding, "stalledUP": StateSeeding,
		"moving": StateMoving, "allocating": StateAllocating,
		"error": StateError, "missingFiles": StateError, "unknown": StateError,
		"someFutureState": StateUnknown,
	}
	for raw, want := range cases {
		if got := NormalizeTorrentState(raw); got != want {
			t.Errorf("NormalizeTorrentState(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestTorrentIsComplete(t *testing.T) {
	cases := []struct {
		name string
		t    Torrent
		want bool
	}{
		{"finished by progress", Torrent{Progress: 1.0, State: StateDownloading}, true},
		{"seeding", Torrent{Progress: 1.0, State: StateSeeding}, true},
		{"paused after download", Torrent{Progress: 1.0, State: StatePaused}, true},
		{"paused mid-download", Torrent{Progress: 0.5, State: StatePaused}, false},
		{"partial active", Torrent{Progress: 0.5, State: StateDownloading}, false},
		{"stalled partial", Torrent{Progress: 0.3, State: StateStalled}, false},
		{"metadata waiting", Torrent{Progress: 0.0, State: StateMetadata}, false},
		{"queued", Torrent{Progress: 0.0, State: StateQueued}, false},
		{"errored at full progress", Torrent{Progress: 1.0, State: StateError}, false},
		{"moving at full progress", Torrent{Progress: 1.0, State: StateMoving}, false},
		{"rechecking at full progress", Torrent{Progress: 1.0, State: StateChecking}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.t.IsComplete(); got != tc.want {
				t.Errorf("IsComplete() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestTorrentIsActive(t *testing.T) {
	if !(Torrent{State: StateDownloading}).IsActive() {
		t.Error("active torrent must report IsActive")
	}
	if (Torrent{State: StateStalled}).IsActive() {
		t.Error("stalled torrent must not report IsActive")
	}
	if (Torrent{State: StateQueued}).IsActive() {
		t.Error("queued torrent must not report IsActive")
	}
}

func TestCapabilities(t *testing.T) {
	var c Capabilities
	if c.Has(CapabilityAdd) {
		t.Error("empty capabilities must not report Has")
	}
	c.Add(CapabilityList, CapabilityAdd, CapabilityList)
	if !c.Has(CapabilityAdd) || !c.Has(CapabilityList) {
		t.Error("added capabilities must be reported")
	}
	if c.Has(CapabilityPause) {
		t.Error("unadded capability must not be reported")
	}
	got := c.All()
	if len(got) != 2 || got[0] != CapabilityAdd || got[1] != CapabilityList {
		t.Errorf("All() = %v, want sorted [add list]", got)
	}
}

func TestTorrentStateLabel(t *testing.T) {
	cases := map[TorrentState]string{
		StateQueued:      "Queued",
		StateChecking:    "Checking",
		StateMetadata:    "Metadata pending",
		StateDownloading: "Downloading",
		StateStalled:     "Stalled",
		StatePaused:      "Paused",
		StateSeeding:     "Seeding",
		StateMoving:      "Moving",
		StateAllocating:  "Allocating",
		StateError:       "Error",
		StateUnknown:     "Unknown",
	}
	for state, want := range cases {
		if got := state.Label(); got != want {
			t.Errorf("Label(%s) = %q, want %q", state, got, want)
		}
	}
	if got := TorrentState("future").Label(); got != "Unknown" {
		t.Errorf("Label of unmapped state = %q, want Unknown", got)
	}
}

func TestNormalizeTrackerState(t *testing.T) {
	cases := map[int]TrackerState{
		0: TrackerDisabled, 1: TrackerNotContacted, 2: TrackerWorking,
		3: TrackerUpdating, 4: TrackerNotWorking,
		5: TrackerUnknown, -1: TrackerUnknown,
	}
	for raw, want := range cases {
		if got := NormalizeTrackerState(raw); got != want {
			t.Errorf("NormalizeTrackerState(%d) = %q, want %q", raw, got, want)
		}
	}
}

func TestKindOf(t *testing.T) {
	if KindOf(nil) != "" {
		t.Error("KindOf(nil) must be empty")
	}
	if KindOf(&Error{Kind: ErrKindNotFound}) != ErrKindNotFound {
		t.Error("KindOf must unwrap *Error")
	}
	if KindOf(&Error{Kind: ErrKindNotFound, Err: &Error{Kind: ErrKindUnavailable}}) != ErrKindNotFound {
		t.Error("KindOf must report the outer *Error kind")
	}
	if KindOf(&fakeErr{}) != ErrKindInternal {
		t.Error("KindOf of a foreign error must be internal")
	}
}

type fakeErr struct{}

func (fakeErr) Error() string { return "boom" }
