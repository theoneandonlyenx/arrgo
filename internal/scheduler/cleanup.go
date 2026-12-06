package scheduler

import (
	"github.com/theoneandonlyenx/arrgo/internal/logger"
	"time"
)

type LogCleanupJob struct {
	loggerService *logger.Service
	retention     time.Duration
}

func NewLogCleanupJob(loggerSvc *logger.Service, retention time.Duration) *LogCleanupJob {
	return &LogCleanupJob{
		loggerService: loggerSvc,
		retention:     retention,
	}
}

func (j *LogCleanupJob) Run() error {
	return j.loggerService.Cleanup(j.retention)
}

func (j *LogCleanupJob) Name() string {
	return "LogCleanup"
}

func (j *LogCleanupJob) Interval() time.Duration {
	return 1 * time.Hour
}

type ObservationPruner interface {
	PruneSearchCandidateObservations(cutoff time.Time) (int64, error)
}

type ObservationCleanupJob struct {
	pruner    ObservationPruner
	retention time.Duration
}

func NewObservationCleanupJob(pruner ObservationPruner, retention time.Duration) *ObservationCleanupJob {
	return &ObservationCleanupJob{pruner: pruner, retention: retention}
}

func (j *ObservationCleanupJob) Run() error {
	_, err := j.pruner.PruneSearchCandidateObservations(time.Now().Add(-j.retention))
	return err
}

func (j *ObservationCleanupJob) Name() string {
	return "ObservationCleanup"
}

func (j *ObservationCleanupJob) Interval() time.Duration {
	return 1 * time.Hour
}
