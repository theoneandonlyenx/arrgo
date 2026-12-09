package fulfillment

import "fmt"

type IntentState string

const (
	IntentWanted         IntentState = "intent.wanted"
	IntentSearching      IntentState = "intent.searching"
	IntentAttempting     IntentState = "intent.attempting"
	IntentVerifying      IntentState = "intent.verifying"
	IntentFulfilled      IntentState = "intent.fulfilled"
	IntentNeedsAttention IntentState = "intent.needs_attention"
	IntentCancelled      IntentState = "intent.cancelled"
)

type AttemptState string

const (
	AttemptPending              AttemptState = "attempt.pending"
	AttemptQueued               AttemptState = "attempt.queued"
	AttemptActive               AttemptState = "attempt.active"
	AttemptAwaitingVerification AttemptState = "attempt.awaiting_verification"
	AttemptVerifying            AttemptState = "attempt.verifying"
	AttemptVerified             AttemptState = "attempt.verified"
	AttemptImported             AttemptState = "attempt.imported"
	AttemptFailed               AttemptState = "attempt.failed"
	AttemptCancelled            AttemptState = "attempt.cancelled"
	AttemptSuperseded           AttemptState = "attempt.superseded"
)

type SearchRunState string

const (
	SearchRunning   SearchRunState = "search_run.running"
	SearchCompleted SearchRunState = "search_run.completed"
	SearchFailed    SearchRunState = "search_run.failed"
	SearchCancelled SearchRunState = "search_run.cancelled"
)

// Structured reason codes. Stable contract: never rename a published code.
const (
	ReasonIntentCreated                = "intent_created"
	ReasonIntentDuplicateRejected      = "intent_duplicate_rejected"
	ReasonMediaAlreadyPresent          = "media_already_present"
	ReasonFulfilledViaImport           = "fulfilled_via_import"
	ReasonFulfilledViaPack             = "fulfilled_via_pack"
	ReasonSearchTriggered              = "search_triggered"
	ReasonSearchCompleted              = "search_completed"
	ReasonSearchFailed                 = "search_failed"
	ReasonSearchCancelled              = "search_cancelled"
	ReasonSearchEmpty                  = "search_empty"
	ReasonCandidatesReady              = "candidates_ready"
	ReasonSearchInterrupted            = "search_interrupted"
	ReasonCandidateSelected            = "candidate_selected"
	ReasonCandidateRejected            = "candidate_rejected"
	ReasonAttemptCreated               = "attempt_created"
	ReasonAttemptAddSucceeded          = "attempt_add_succeeded"
	ReasonAttemptAddFailed             = "attempt_add_failed"
	ReasonAttemptObservedActive        = "attempt_observed_active"
	ReasonAttemptObservedComplete      = "attempt_observed_complete"
	ReasonAttemptVerificationStarted   = "attempt_verification_started"
	ReasonAttemptVerificationPassed    = "attempt_verification_passed"
	ReasonAttemptVerificationFailed    = "attempt_verification_failed"
	ReasonAttemptImportCompleted       = "attempt_import_completed"
	ReasonAttemptImportFailed          = "attempt_import_failed"
	ReasonAttemptFailedMissing         = "attempt_failed_missing"
	ReasonAttemptFailedDownloaderError = "attempt_failed_downloader_error"
	ReasonAttemptFailedHealth          = "attempt_failed_health"
	ReasonAttemptCancelledUser         = "attempt_cancelled_user"
	ReasonAttemptCancelledExternal     = "attempt_cancelled_external"
	ReasonAttemptSuperseded            = "attempt_superseded"
	ReasonNeedsAttentionNoCandidates   = "needs_attention_no_candidates"
	ReasonNeedsAttentionAllRejected    = "needs_attention_all_rejected"
	ReasonNeedsAttentionUnrecoverable  = "needs_attention_unrecoverable"
	ReasonCancelledByUser              = "cancelled_by_user"
	ReasonCancelledExternal            = "cancelled_external"
	ReasonRetryFromNeedsAttention      = "retry_from_needs_attention"
	ReasonRetryScheduled               = "retry_scheduled"
	ReasonAdoptedFromLegacy            = "adopted_from_legacy"
	ReasonQualityUpgradeRequested      = "quality_upgrade_requested"
	ReasonQualityUpgradeAbandoned      = "quality_upgrade_abandoned"
	ReasonImportedMediaMissing         = "imported_media_missing"
	ReasonMonitoringReenabled          = "monitoring_reenabled"
	// ReasonUpgradeSearchTriggered records an upgrade search run on a
	// fulfilled intent; the intent's state does not change.
	ReasonUpgradeSearchTriggered = "upgrade_search_triggered"
)

// Edge names a permitted target state for a source state plus the reason
// codes allowed on that edge of the transition table.
type Edge struct {
	To      State
	Reasons []string
}

// State is a union over the state types so the transition table is one map.
type State string

func (s IntentState) State() State { return State(s) }

func (s AttemptState) State() State { return State(s) }

func (s SearchRunState) State() State { return State(s) }

// transitionTable is the single source of truth for every permitted state
// change; state_test.go pins its properties.
var transitionTable = map[State][]Edge{
	IntentWanted.State(): {
		{To: IntentSearching.State(), Reasons: []string{ReasonSearchTriggered}},
		{To: IntentVerifying.State(), Reasons: []string{ReasonMediaAlreadyPresent}},
		{To: IntentCancelled.State(), Reasons: []string{ReasonCancelledByUser, ReasonCancelledExternal}},
		{To: IntentNeedsAttention.State(), Reasons: []string{ReasonNeedsAttentionNoCandidates, ReasonNeedsAttentionAllRejected, ReasonNeedsAttentionUnrecoverable}},
		{To: IntentFulfilled.State(), Reasons: []string{ReasonQualityUpgradeAbandoned}},
	},
	IntentSearching.State(): {
		{To: IntentAttempting.State(), Reasons: []string{ReasonCandidateSelected}},
		{To: IntentWanted.State(), Reasons: []string{ReasonSearchEmpty, ReasonSearchFailed, ReasonSearchCancelled, ReasonCandidatesReady, ReasonSearchInterrupted}},
		{To: IntentCancelled.State(), Reasons: []string{ReasonCancelledByUser, ReasonCancelledExternal}},
		{To: IntentNeedsAttention.State(), Reasons: []string{ReasonNeedsAttentionNoCandidates, ReasonNeedsAttentionAllRejected}},
	},
	IntentAttempting.State(): {
		{To: IntentVerifying.State(), Reasons: []string{ReasonAttemptObservedComplete, ReasonMediaAlreadyPresent}},
		{To: IntentWanted.State(), Reasons: []string{ReasonAttemptFailedMissing, ReasonAttemptFailedDownloaderError, ReasonRetryScheduled}},
		{To: IntentCancelled.State(), Reasons: []string{ReasonCancelledByUser, ReasonCancelledExternal}},
		{To: IntentNeedsAttention.State(), Reasons: []string{ReasonNeedsAttentionUnrecoverable}},
		// A failed quality upgrade returns to the file that was already verified and imported.
		{To: IntentFulfilled.State(), Reasons: []string{ReasonQualityUpgradeAbandoned}},
	},
	IntentVerifying.State(): {
		// Fulfilled is reachable only from Verifying, and the engine also requires
		// a committed attempt.imported. FulfilledViaPack marks a sibling episode
		// whose file was verified inside another episode's pack.
		{To: IntentFulfilled.State(), Reasons: []string{ReasonFulfilledViaImport, ReasonFulfilledViaPack}},
		{To: IntentAttempting.State(), Reasons: []string{ReasonAttemptVerificationFailed, ReasonAttemptImportFailed}},
		{To: IntentWanted.State(), Reasons: []string{ReasonAttemptFailedMissing}},
		{To: IntentCancelled.State(), Reasons: []string{ReasonCancelledByUser, ReasonCancelledExternal}},
		{To: IntentNeedsAttention.State(), Reasons: []string{ReasonNeedsAttentionUnrecoverable}},
	},
	IntentFulfilled.State(): {
		// A verified movie remains available while a strictly better version is
		// fetched. The upgrade importer owns promotion of the new current file.
		{To: IntentWanted.State(), Reasons: []string{ReasonQualityUpgradeRequested, ReasonImportedMediaMissing}},
	},
	IntentCancelled.State(): {
		// An explicit monitoring re-enable reopens a cancelled episode intent so
		// its download can resume.
		{To: IntentWanted.State(), Reasons: []string{ReasonMonitoringReenabled}},
	},
	IntentNeedsAttention.State(): {
		{To: IntentWanted.State(), Reasons: []string{ReasonRetryFromNeedsAttention}},
		{To: IntentSearching.State(), Reasons: []string{ReasonRetryFromNeedsAttention}},
		{To: IntentCancelled.State(), Reasons: []string{ReasonCancelledByUser, ReasonCancelledExternal}},
	},
	AttemptPending.State(): {
		{To: AttemptQueued.State(), Reasons: []string{ReasonAttemptAddSucceeded}},
		{To: AttemptFailed.State(), Reasons: []string{ReasonAttemptAddFailed, ReasonAttemptFailedDownloaderError}},
		{To: AttemptCancelled.State(), Reasons: []string{ReasonAttemptCancelledUser, ReasonAttemptCancelledExternal}},
		{To: AttemptSuperseded.State(), Reasons: []string{ReasonAttemptSuperseded}},
	},
	AttemptQueued.State(): {
		{To: AttemptActive.State(), Reasons: []string{ReasonAttemptObservedActive}},
		{To: AttemptAwaitingVerification.State(), Reasons: []string{ReasonAttemptObservedComplete}},
		{To: AttemptFailed.State(), Reasons: []string{ReasonAttemptFailedMissing, ReasonAttemptFailedDownloaderError, ReasonAttemptFailedHealth}},
		{To: AttemptCancelled.State(), Reasons: []string{ReasonAttemptCancelledUser, ReasonAttemptCancelledExternal}},
		{To: AttemptSuperseded.State(), Reasons: []string{ReasonAttemptSuperseded}},
	},
	AttemptActive.State(): {
		{To: AttemptAwaitingVerification.State(), Reasons: []string{ReasonAttemptObservedComplete}},
		{To: AttemptFailed.State(), Reasons: []string{ReasonAttemptFailedMissing, ReasonAttemptFailedDownloaderError, ReasonAttemptFailedHealth}},
		{To: AttemptCancelled.State(), Reasons: []string{ReasonAttemptCancelledUser, ReasonAttemptCancelledExternal}},
		{To: AttemptSuperseded.State(), Reasons: []string{ReasonAttemptSuperseded}},
	},
	AttemptAwaitingVerification.State(): {
		{To: AttemptVerifying.State(), Reasons: []string{ReasonAttemptVerificationStarted}},
		{To: AttemptFailed.State(), Reasons: []string{ReasonAttemptFailedMissing, ReasonAttemptFailedDownloaderError}},
		{To: AttemptCancelled.State(), Reasons: []string{ReasonAttemptCancelledUser, ReasonAttemptCancelledExternal}},
		{To: AttemptSuperseded.State(), Reasons: []string{ReasonAttemptSuperseded}},
	},
	AttemptVerifying.State(): {
		{To: AttemptVerified.State(), Reasons: []string{ReasonAttemptVerificationPassed}},
		{To: AttemptFailed.State(), Reasons: []string{ReasonAttemptVerificationFailed, ReasonAttemptFailedMissing, ReasonAttemptFailedDownloaderError}},
		{To: AttemptCancelled.State(), Reasons: []string{ReasonAttemptCancelledUser, ReasonAttemptCancelledExternal}},
		{To: AttemptSuperseded.State(), Reasons: []string{ReasonAttemptSuperseded}},
	},
	AttemptVerified.State(): {
		{To: AttemptImported.State(), Reasons: []string{ReasonAttemptImportCompleted}},
		{To: AttemptFailed.State(), Reasons: []string{ReasonAttemptImportFailed}},
		{To: AttemptSuperseded.State(), Reasons: []string{ReasonAttemptSuperseded}},
	},
	AttemptImported.State():   {}, // terminal success
	AttemptFailed.State():     {}, // terminal; a replacement is a new attempt
	AttemptCancelled.State():  {}, // terminal
	AttemptSuperseded.State(): {}, // terminal
	SearchRunning.State(): {
		{To: SearchCompleted.State(), Reasons: []string{ReasonSearchCompleted}},
		{To: SearchFailed.State(), Reasons: []string{ReasonSearchFailed, ReasonSearchInterrupted}},
		{To: SearchCancelled.State(), Reasons: []string{ReasonSearchCancelled}},
	},
	SearchCompleted.State(): {}, // terminal
	SearchFailed.State():    {}, // terminal
	SearchCancelled.State(): {}, // terminal
}

// IsValidTransition reports whether from→to with reason is in the table.
func IsValidTransition(from, to State, reason string) bool {
	for _, t := range transitionTable[from] {
		if t.To != to {
			continue
		}
		for _, r := range t.Reasons {
			if r == reason {
				return true
			}
		}
	}
	return false
}

// ReasonsFor returns the allowed reasons for the from→to edge, or nil if the
// edge is not permitted at all. The returned slice is a copy: callers must
// not mutate the reviewed table.
func ReasonsFor(from, to State) []string {
	for _, t := range transitionTable[from] {
		if t.To == to {
			return append([]string(nil), t.Reasons...)
		}
	}
	return nil
}

func IsTerminal(s State) bool { return len(transitionTable[s]) == 0 }

// ValidateTransition returns an error describing why from→to/reason is
// illegal, or nil when permitted.
func ValidateTransition(from, to State, reason string) error {
	if from == to {
		return fmt.Errorf("transition %q → %q is a self-loop and is not permitted", from, to)
	}
	rs := ReasonsFor(from, to)
	if rs == nil {
		return fmt.Errorf("transition %q → %q is not permitted by the transition table", from, to)
	}
	for _, r := range rs {
		if r == reason {
			return nil
		}
	}
	return fmt.Errorf("transition %q → %q with reason %q is not permitted (allowed: %v)", from, to, reason, rs)
}
