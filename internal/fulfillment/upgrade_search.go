package fulfillment

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"time"
)

// UpgradeSchedule is the durable upgrade-search cadence of one fulfilled intent
// whose current version is below its profile cutoff.
type UpgradeSchedule struct {
	IntentID       int64     `json:"intentId"`
	Searches       int       `json:"searches"`
	LastSearchedAt time.Time `json:"lastSearchedAt,omitempty"`
	NextSearchAt   time.Time `json:"nextSearchAt"`
}

// UpgradePolicy is a media domain's answer to whether a fulfilled intent's
// current version still falls short of its profile (quality.CutoffUnmet).
type UpgradePolicy interface {
	WantsUpgrade(intentID int64) (bool, error)
}

const (
	upgradeSweepInterval    = 15 * time.Minute
	upgradeBaseInterval     = 24 * time.Hour
	upgradeMaxInterval      = 14 * 24 * time.Hour
	upgradeSearchesPerSweep = 3 // indexer politeness: a large library drains over many sweeps
)

// UpgradeController periodically searches fulfilled intents below cutoff for a
// better release, backing off per fruitless search. All state is in
// fulfillment_upgrade_search_states, so a restart resumes the cadence.
type UpgradeController struct {
	repo     *Repository
	retry    *RetryController
	clock    Clock
	policies map[MediaType]UpgradePolicy
}

type upgradeState struct {
	UpgradeSchedule
	version int64
}

func NewUpgradeController(repo *Repository, retry *RetryController, clock Clock) (*UpgradeController, error) {
	if repo == nil || retry == nil || clock == nil {
		return nil, fmt.Errorf("new upgrade controller: repository, retry controller, and clock are required")
	}
	return &UpgradeController{repo: repo, retry: retry, clock: clock, policies: map[MediaType]UpgradePolicy{}}, nil
}

// SetPolicy installs the upgrade policy of one media type. Intents of a type
// without a policy are never upgrade-searched.
func (c *UpgradeController) SetPolicy(mediaType MediaType, policy UpgradePolicy) {
	c.policies[mediaType] = policy
}

func (c *UpgradeController) Register(s *Scheduler) {
	if s == nil {
		return
	}
	s.RegisterRecurringHandler(WorkKindUpgradeSearch, func(ctx context.Context, _ *WorkItem) (time.Time, error) {
		err := c.sweep(ctx)
		return c.clock.Now().Add(upgradeSweepInterval), err
	})
	_, _ = s.EnqueueGlobal(WorkKindUpgradeSearch, nil, c.clock.Now(), 0)
}

// upgradeBackoff is the wait after n fruitless searches: 24h doubling, capped.
func upgradeBackoff(searches int) time.Duration {
	d := upgradeBaseInterval
	for i := 0; i < searches && d < upgradeMaxInterval; i++ {
		d *= 2
	}
	return min(d, upgradeMaxInterval)
}

func (c *UpgradeController) sweep(ctx context.Context) error {
	intents, err := c.repo.ListIntents()
	if err != nil {
		return fmt.Errorf("upgrade sweep: list intents: %w", err)
	}
	states, err := c.repo.listUpgradeStates()
	if err != nil {
		return err
	}
	now := c.clock.Now()
	var firstErr error
	keep := func(err error) {
		if firstErr == nil {
			firstErr = err
		}
	}
	var due []*upgradeState
	for _, intent := range intents {
		if err := ctx.Err(); err != nil {
			return err
		}
		st := states[intent.ID]
		switch intent.State {
		case IntentFulfilled:
		case IntentCancelled:
			if st != nil {
				keep(c.repo.deleteUpgradeState(intent.ID))
			}
			continue
		case IntentAttempting:
			// An upgrade grab interrupted between attempt creation and the
			// downloader add is resumed here; nothing else would add it.
			if st != nil {
				if _, err := c.retry.resumePendingSuccessor(ctx, intent.ID); err != nil && !errors.Is(err, ErrRetryIneligible) {
					keep(fmt.Errorf("resume upgrade attempt for intent %d: %w", intent.ID, err))
				}
			}
			continue
		default:
			continue
		}
		want, err := c.wants(intent)
		if err != nil {
			keep(err)
			continue
		}
		if !want {
			if st != nil {
				keep(c.repo.deleteUpgradeState(intent.ID))
			}
			continue
		}
		if st, err = c.ensure(intent.ID, st, now); err != nil {
			keep(err)
			continue
		}
		if st.NextSearchAt.After(now) {
			continue
		}
		if paused, err := c.repo.IsAutomationPaused(intent.ID); err != nil {
			keep(err)
			continue
		} else if paused {
			continue
		}
		due = append(due, st)
	}
	sort.Slice(due, func(i, j int) bool {
		if !due[i].NextSearchAt.Equal(due[j].NextSearchAt) {
			return due[i].NextSearchAt.Before(due[j].NextSearchAt)
		}
		return due[i].IntentID < due[j].IntentID
	})
	for i := 0; i < len(due) && i < upgradeSearchesPerSweep; i++ {
		if _, err := c.searchOne(ctx, due[i], TriggerUpgrade); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			keep(err)
		}
	}
	return firstErr
}

func (c *UpgradeController) wants(intent *Intent) (bool, error) {
	policy := c.policies[intent.MediaType]
	if policy == nil || intent.State != IntentFulfilled {
		return false, nil
	}
	want, err := policy.WantsUpgrade(intent.ID)
	if err != nil {
		return false, fmt.Errorf("upgrade policy for intent %d: %w", intent.ID, err)
	}
	return want, nil
}

// ensure creates the row for a newly discovered intent, or resets it when a new
// version was imported since; the first search waits one base interval.
func (c *UpgradeController) ensure(intentID int64, st *upgradeState, now time.Time) (*upgradeState, error) {
	version, err := c.repo.upgradeVersionKey(intentID)
	if err != nil {
		return nil, err
	}
	if st != nil && st.version == version {
		return st, nil
	}
	st = &upgradeState{UpgradeSchedule: UpgradeSchedule{IntentID: intentID, NextSearchAt: now.Add(upgradeBaseInterval)}, version: version}
	return st, c.repo.saveUpgradeState(st)
}

// searchOne runs one upgrade search and grab, then advances the back-off. The
// idempotency keys are derived from durable state, so a crash mid-search
// replays the persisted run instead of contacting indexers again.
func (c *UpgradeController) searchOne(ctx context.Context, st *upgradeState, trigger SearchTrigger) (bool, error) {
	n := st.Searches + 1
	key := fmt.Sprintf("upgrade:%d:%d:%d", st.IntentID, st.version, n)
	_, err := c.retry.search.SearchUpgrade(ctx, st.IntentID, trigger, ActorSystem, key+":search")
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	grabbed := false
	if err == nil {
		grabbed, err = c.retry.StartUpgrade(ctx, st.IntentID, key+":grab")
		if ctx.Err() != nil {
			return grabbed, ctx.Err()
		}
	}
	now := c.clock.Now()
	st.Searches, st.LastSearchedAt, st.NextSearchAt = n, now, now.Add(upgradeBackoff(n))
	if saveErr := c.repo.saveUpgradeState(st); saveErr != nil {
		return grabbed, saveErr
	}
	if err != nil {
		return grabbed, fmt.Errorf("upgrade search for intent %d: %w", st.IntentID, err)
	}
	return grabbed, nil
}

func (c *UpgradeController) wantedState(intentID int64) (*upgradeState, error) {
	intent, err := c.repo.GetIntent(intentID)
	if err != nil {
		return nil, err
	}
	want, err := c.wants(intent)
	if err != nil || !want {
		return nil, err
	}
	states, err := c.repo.listUpgradeStates()
	if err != nil {
		return nil, err
	}
	return c.ensure(intentID, states[intentID], c.clock.Now())
}

// SearchNow searches one intent immediately, outside the per-sweep cap.
func (c *UpgradeController) SearchNow(ctx context.Context, intentID int64) (bool, error) {
	st, err := c.wantedState(intentID)
	if err != nil {
		return false, err
	}
	if st == nil {
		return false, fmt.Errorf("intent %d does not want an upgrade", intentID)
	}
	return c.searchOne(ctx, st, TriggerManual)
}

// MarkDue makes the given intents due now if they want an upgrade; the sweep
// drains them at its per-sweep cap. It returns how many were marked.
func (c *UpgradeController) MarkDue(intentIDs []int64) (int, error) {
	marked := 0
	for _, id := range intentIDs {
		st, err := c.wantedState(id)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return marked, err
		}
		if st == nil {
			continue
		}
		st.NextSearchAt = c.clock.Now()
		if err := c.repo.saveUpgradeState(st); err != nil {
			return marked, err
		}
		marked++
	}
	return marked, nil
}

// Schedule returns the persisted cadence of those intents that have one.
func (c *UpgradeController) Schedule(intentIDs []int64) (map[int64]UpgradeSchedule, error) {
	states, err := c.repo.listUpgradeStates()
	if err != nil {
		return nil, err
	}
	out := make(map[int64]UpgradeSchedule, len(intentIDs))
	for _, id := range intentIDs {
		if st, ok := states[id]; ok {
			out[id] = st.UpgradeSchedule
		}
	}
	return out, nil
}

// upgradeVersionKey identifies the intent's current version: the latest
// transition into fulfilled. It changes exactly when a new version arrives,
// including pack-covered episodes that have no import row of their own.
func (r *Repository) upgradeVersionKey(intentID int64) (int64, error) {
	var key int64
	err := r.exec().QueryRow(`SELECT COALESCE(MAX(id), 0) FROM fulfillment_transitions
		WHERE entity_type=? AND entity_id=? AND to_state=? AND from_state<>?`,
		EntityIntent, intentID, IntentFulfilled, IntentFulfilled).Scan(&key)
	if err != nil {
		return 0, fmt.Errorf("upgrade version key: %w", err)
	}
	return key, nil
}

func (r *Repository) listUpgradeStates() (map[int64]*upgradeState, error) {
	rows, err := r.exec().Query(`SELECT intent_id, version_key, searches, last_searched_at, next_search_at FROM fulfillment_upgrade_search_states`)
	if err != nil {
		return nil, fmt.Errorf("list upgrade search states: %w", err)
	}
	defer rows.Close()
	out := map[int64]*upgradeState{}
	for rows.Next() {
		st := &upgradeState{}
		var last sql.NullString
		var next string
		if err := rows.Scan(&st.IntentID, &st.version, &st.Searches, &last, &next); err != nil {
			return nil, fmt.Errorf("scan upgrade search state: %w", err)
		}
		if err := scanOptionalTime(last, &st.LastSearchedAt); err != nil {
			return nil, err
		}
		if st.NextSearchAt, err = parseTime(next); err != nil {
			return nil, err
		}
		out[st.IntentID] = st
	}
	return out, rows.Err()
}

func (r *Repository) saveUpgradeState(st *upgradeState) error {
	_, err := r.exec().Exec(`INSERT INTO fulfillment_upgrade_search_states (intent_id, version_key, searches, last_searched_at, next_search_at)
		VALUES (?,?,?,?,?)
		ON CONFLICT(intent_id) DO UPDATE SET version_key=excluded.version_key, searches=excluded.searches,
			last_searched_at=excluded.last_searched_at, next_search_at=excluded.next_search_at`,
		st.IntentID, st.version, st.Searches, nullTimeString(st.LastSearchedAt), fmtTime(st.NextSearchAt))
	if err != nil {
		return fmt.Errorf("save upgrade search state: %w", err)
	}
	return nil
}

func (r *Repository) deleteUpgradeState(intentID int64) error {
	if _, err := r.exec().Exec(`DELETE FROM fulfillment_upgrade_search_states WHERE intent_id=?`, intentID); err != nil {
		return fmt.Errorf("delete upgrade search state: %w", err)
	}
	return nil
}
