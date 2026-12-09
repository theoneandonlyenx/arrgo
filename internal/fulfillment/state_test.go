package fulfillment

import (
	"sort"
	"strings"
	"testing"
)

func distinctIntentStates() []State {
	return []State{
		IntentWanted.State(), IntentSearching.State(), IntentAttempting.State(),
		IntentVerifying.State(), IntentFulfilled.State(),
		IntentNeedsAttention.State(), IntentCancelled.State(),
	}
}

func TestIntentStatesDistinct(t *testing.T) {
	seen := map[State]bool{}
	for _, s := range distinctIntentStates() {
		if seen[s] {
			t.Errorf("duplicate intent state %q", s)
		}
		seen[s] = true
	}
}

func TestDistinctConceptsAreDistinctStates(t *testing.T) {
	type concept struct {
		name  string
		state State
	}
	concepts := []concept{
		{"absence", IntentWanted.State()},
		{"failure", AttemptFailed.State()},
		{"cancellation", IntentCancelled.State()},
		{"completion", AttemptAwaitingVerification.State()},
		{"verification", AttemptVerified.State()},
		{"import", AttemptImported.State()},
	}
	seen := map[State]string{}
	for _, c := range concepts {
		if prev, ok := seen[c.state]; ok {
			t.Errorf("%q and %q share state %q", prev, c.name, c.state)
		}
		seen[c.state] = c.name
	}
	// "import" (attempt.imported) is an attempt state, "fulfilled"
	// (intent.fulfilled) is an intent state: no value collision.
	if State(AttemptImported) == State(IntentFulfilled) {
		t.Error("attempt.imported and intent.fulfilled must remain distinct states")
	}
}

func TestNoPathBypassesVerification(t *testing.T) {
	for from, ts := range transitionTable {
		for _, tr := range ts {
			if tr.To != IntentFulfilled.State() {
				continue
			}
			// A failed quality upgrade returns to its already-verified file; the engine
			// refuses this reason unless the intent left fulfilled for that upgrade and
			// still owns an imported attempt.
			if from != IntentVerifying.State() && !(len(tr.Reasons) == 1 && tr.Reasons[0] == ReasonQualityUpgradeAbandoned) {
				t.Errorf("fulfilled reachable directly from %q — verification bypass", from)
			}
		}
	}
	// media_already_present intake still routes through verifying.
	if !IsValidTransition(IntentWanted.State(), IntentVerifying.State(), ReasonMediaAlreadyPresent) {
		t.Error("media_already_present intake path must route through verifying")
	}
	// Every non-verifying intent state must NOT jump straight to fulfilled.
	for _, s := range distinctIntentStates() {
		if s == IntentVerifying.State() {
			continue
		}
		if IsValidTransition(s, IntentFulfilled.State(), ReasonFulfilledViaImport) {
			t.Errorf("state %q has a direct edge to fulfilled", s)
		}
	}
}

func TestTransitionTableComplete(t *testing.T) {
	all := map[State]bool{}
	for _, s := range distinctIntentStates() {
		all[s] = true
	}
	for _, s := range []State{
		AttemptPending.State(), AttemptQueued.State(), AttemptActive.State(),
		AttemptAwaitingVerification.State(), AttemptVerifying.State(),
		AttemptVerified.State(), AttemptImported.State(), AttemptFailed.State(),
		AttemptCancelled.State(), AttemptSuperseded.State(),
		SearchRunning.State(), SearchCompleted.State(), SearchFailed.State(),
		SearchCancelled.State(),
	} {
		all[s] = true
	}
	for s := range all {
		if _, ok := transitionTable[s]; !ok {
			t.Errorf("state %q is missing from the transition table", s)
		}
	}
	for from, ts := range transitionTable {
		for _, tr := range ts {
			if tr.To == from {
				t.Errorf("self-loop at %q", from)
			}
			if _, ok := all[tr.To]; !ok {
				t.Errorf("edge %q → %q targets an unknown state", from, tr.To)
			}
			if len(tr.Reasons) == 0 {
				t.Errorf("edge %q → %q has no allowed reasons", from, tr.To)
			}
		}
	}
}

func TestPublishedStringsStable(t *testing.T) {
	expected := []string{
		"intent.wanted", "intent.searching", "intent.attempting",
		"intent.verifying", "intent.fulfilled", "intent.needs_attention",
		"intent.cancelled",
		"attempt.pending", "attempt.queued", "attempt.active",
		"attempt.awaiting_verification", "attempt.verifying", "attempt.verified",
		"attempt.imported", "attempt.failed", "attempt.cancelled",
		"attempt.superseded",
		"search_run.running", "search_run.completed", "search_run.failed",
		"search_run.cancelled",
	}
	for _, want := range expected {
		found := false
		for s := range transitionTable {
			if string(s) == want {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("published state %q missing from the transition table", want)
		}
	}
	// Reverse direction: every table key must be a published string (catches
	// typo'd extra keys such as "intent.fulfiled").
	for s := range transitionTable {
		found := false
		for _, want := range expected {
			if string(s) == want {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("table key %q is not a published state string", s)
		}
	}
	for _, want := range []string{
		ReasonIntentCreated, ReasonIntentDuplicateRejected, ReasonMediaAlreadyPresent,
		ReasonFulfilledViaImport, ReasonCandidateSelected, ReasonCandidateRejected,
		ReasonAttemptCreated, ReasonAttemptAddSucceeded, ReasonAttemptAddFailed,
		ReasonAttemptObservedComplete, ReasonAttemptVerificationPassed,
		ReasonAttemptVerificationFailed, ReasonAttemptImportCompleted,
		ReasonAttemptImportFailed, ReasonAttemptFailedMissing,
		ReasonNeedsAttentionNoCandidates, ReasonCancelledByUser,
		ReasonCancelledExternal, ReasonAdoptedFromLegacy,
	} {
		if want == "" || strings.Contains(want, " ") {
			t.Errorf("reason code %q must be a stable snake_case token", want)
		}
	}
}

// Cancellation semantics: every non-terminal intent state can be cancelled,
// including needs_attention (a stuck request can always be cancelled).
func TestCancellationSemantics(t *testing.T) {
	for _, s := range []State{
		IntentWanted.State(), IntentSearching.State(), IntentAttempting.State(),
		IntentVerifying.State(), IntentNeedsAttention.State(),
	} {
		if !IsValidTransition(s, IntentCancelled.State(), ReasonCancelledByUser) {
			t.Errorf("state %q cannot be cancelled by the user", s)
		}
		if !IsValidTransition(s, IntentCancelled.State(), ReasonCancelledExternal) {
			t.Errorf("state %q cannot be cancelled externally", s)
		}
	}
	if !IsValidTransition(IntentFulfilled.State(), IntentWanted.State(), ReasonQualityUpgradeRequested) {
		t.Error("fulfilled must permit a guarded quality upgrade")
	}
	if !IsValidTransition(IntentFulfilled.State(), IntentWanted.State(), ReasonImportedMediaMissing) {
		t.Error("fulfilled must permit recovery from missing imported media")
	}
	// Negative direction: terminal states must not be cancellable (and a
	// cancelled intent must not be re-cancelled).
	for _, s := range []State{IntentFulfilled.State(), IntentCancelled.State()} {
		if IsValidTransition(s, IntentCancelled.State(), ReasonCancelledByUser) {
			t.Errorf("terminal state %q must not be cancellable", s)
		}
	}
}

// Monitoring re-enable semantics: a cancelled episode intent reopens to wanted
// only through the explicit monitoring_reenabled reason; ordinary cancellation
// reasons can never resurrect it.
func TestMonitoringReenableReopensCancelledIntent(t *testing.T) {
	if !IsValidTransition(IntentCancelled.State(), IntentWanted.State(), ReasonMonitoringReenabled) {
		t.Error("cancelled must reopen to wanted on monitoring_reenabled")
	}
	for _, reason := range []string{ReasonCancelledByUser, ReasonCancelledExternal, ReasonRetryScheduled, ReasonRetryFromNeedsAttention} {
		if IsValidTransition(IntentCancelled.State(), IntentWanted.State(), reason) {
			t.Errorf("cancelled must not reopen via %q", reason)
		}
	}
}

// Needs-attention semantics: reachable from any non-terminal intent state;
// recovery goes through wanted/searching, never directly to fulfilled.
func TestNeedsAttentionSemantics(t *testing.T) {
	for _, s := range []State{
		IntentWanted.State(), IntentSearching.State(), IntentAttempting.State(),
		IntentVerifying.State(),
	} {
		rs := ReasonsFor(s, IntentNeedsAttention.State())
		if len(rs) == 0 {
			t.Errorf("state %q cannot reach needs_attention", s)
			continue
		}
		if !IsValidTransition(s, IntentNeedsAttention.State(), rs[0]) {
			t.Errorf("state %q needs_attention edge is not usable", s)
		}
	}
	for _, tr := range transitionTable[IntentNeedsAttention.State()] {
		if tr.To == IntentFulfilled.State() || tr.To == IntentAttempting.State() {
			t.Errorf("needs_attention cannot jump to %q directly", tr.To)
		}
	}
	if !IsValidTransition(IntentNeedsAttention.State(), IntentWanted.State(), ReasonRetryFromNeedsAttention) {
		t.Error("needs_attention must support retry back to wanted")
	}
}

func TestValidateTransitionRejectsIllegal(t *testing.T) {
	cases := []struct {
		name     string
		from, to State
		reason   string
	}{
		{"direct-to-fulfilled", IntentWanted.State(), IntentFulfilled.State(), ReasonFulfilledViaImport},
		{"skips-verification", AttemptActive.State(), AttemptImported.State(), ReasonAttemptImportCompleted},
		{"wrong-reason-on-valid-edge", IntentSearching.State(), IntentAttempting.State(), ReasonSearchTriggered},
		{"self-loop", IntentSearching.State(), IntentSearching.State(), ReasonSearchTriggered},
		{"unknown-target", IntentWanted.State(), "intent.unknown", ReasonCancelledByUser},
		{"resurrection", AttemptFailed.State(), AttemptActive.State(), ReasonAttemptObservedActive},
	}
	for _, c := range cases {
		if err := ValidateTransition(c.from, c.to, c.reason); err == nil {
			t.Errorf("%s: transition %q → %q (%q) should be rejected", c.name, c.from, c.to, c.reason)
		}
	}
}

func TestValidateTransitionAcceptsValid(t *testing.T) {
	cases := []struct {
		from, to State
		reason   string
	}{
		{IntentWanted.State(), IntentSearching.State(), ReasonSearchTriggered},
		{IntentSearching.State(), IntentAttempting.State(), ReasonCandidateSelected},
		{IntentAttempting.State(), IntentVerifying.State(), ReasonAttemptObservedComplete},
		{IntentVerifying.State(), IntentFulfilled.State(), ReasonFulfilledViaImport},
		{AttemptPending.State(), AttemptQueued.State(), ReasonAttemptAddSucceeded},
		{AttemptVerifying.State(), AttemptVerified.State(), ReasonAttemptVerificationPassed},
		{AttemptVerified.State(), AttemptImported.State(), ReasonAttemptImportCompleted},
		{SearchRunning.State(), SearchCompleted.State(), ReasonSearchCompleted},
	}
	for _, c := range cases {
		if err := ValidateTransition(c.from, c.to, c.reason); err != nil {
			t.Errorf("valid transition %q → %q (%q) rejected: %v", c.from, c.to, c.reason, err)
		}
	}
}

// Creation/decision reasons are stable tokens used at entity creation, never
// on transition edges.
func TestReasonsDocumentedAndUsed(t *testing.T) {
	edgeReasons := []string{
		ReasonMediaAlreadyPresent, ReasonFulfilledViaImport, ReasonFulfilledViaPack,
		ReasonSearchTriggered, ReasonSearchCompleted,
		ReasonSearchFailed, ReasonSearchCancelled, ReasonSearchEmpty, ReasonCandidatesReady, ReasonSearchInterrupted,
		ReasonCandidateSelected, ReasonAttemptAddSucceeded,
		ReasonAttemptAddFailed, ReasonAttemptObservedActive,
		ReasonAttemptObservedComplete, ReasonAttemptVerificationStarted,
		ReasonAttemptVerificationPassed, ReasonAttemptVerificationFailed,
		ReasonAttemptImportCompleted, ReasonAttemptImportFailed,
		ReasonAttemptFailedMissing, ReasonAttemptFailedDownloaderError, ReasonAttemptFailedHealth,
		ReasonAttemptCancelledUser, ReasonAttemptCancelledExternal,
		ReasonAttemptSuperseded, ReasonNeedsAttentionNoCandidates,
		ReasonNeedsAttentionAllRejected, ReasonNeedsAttentionUnrecoverable,
		ReasonCancelledByUser, ReasonCancelledExternal,
		ReasonRetryFromNeedsAttention, ReasonRetryScheduled,
		ReasonQualityUpgradeRequested, ReasonQualityUpgradeAbandoned, ReasonImportedMediaMissing,
		ReasonMonitoringReenabled,
	}
	creationReasons := []string{
		ReasonIntentCreated, ReasonIntentDuplicateRejected,
		ReasonCandidateRejected, ReasonAttemptCreated, ReasonAdoptedFromLegacy,
		ReasonLibraryImported,
		ReasonUpgradeSearchTriggered,
	}
	used := map[string]bool{}
	for _, ts := range transitionTable {
		for _, tr := range ts {
			for _, r := range tr.Reasons {
				used[r] = true
			}
		}
	}
	for _, d := range edgeReasons {
		if !used[d] {
			t.Errorf("documented edge reason %q never used on an edge", d)
		}
	}
	for r := range used {
		found := false
		for _, d := range edgeReasons {
			if d == r {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("used edge reason %q is not in the documented edge list", r)
		}
	}
	all := append(append([]string{}, edgeReasons...), creationReasons...)
	for _, d := range all {
		if d == "" || strings.Contains(d, " ") {
			t.Errorf("reason code %q must be a stable snake_case token", d)
		}
	}
}

// Deterministic iteration over the table (map iteration is nondeterministic;
// the tests that enumerate edges sort them).
func TestSortedEdgeListing(t *testing.T) {
	froms := make([]string, 0, len(transitionTable))
	for from := range transitionTable {
		froms = append(froms, string(from))
	}
	sort.Strings(froms)
	if len(froms) == 0 {
		t.Fatal("transition table is empty")
	}
	for _, f := range froms {
		if !strings.HasPrefix(f, "intent.") && !strings.HasPrefix(f, "attempt.") && !strings.HasPrefix(f, "search_run.") {
			t.Errorf("state %q does not use a domain prefix", f)
		}
	}
}
