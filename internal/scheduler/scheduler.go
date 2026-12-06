package scheduler

import (
	"log"
	"time"
)

type Job interface {
	Run() error
	Name() string
	Interval() time.Duration
}

type Scheduler struct {
	jobs []Job
	stop chan struct{}
}

func New() *Scheduler {
	return &Scheduler{
		jobs: []Job{},
		stop: make(chan struct{}),
	}
}

func (s *Scheduler) Register(job Job) {
	s.jobs = append(s.jobs, job)
}

func (s *Scheduler) Start() {
	for _, job := range s.jobs {
		go s.runJob(job)
	}
}

func (s *Scheduler) Stop() {
	close(s.stop)
}

func (s *Scheduler) runJob(job Job) {
	interval := job.Interval()
	if interval == 0 {
		interval = 30 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	log.Printf("Starting background job: %s (Interval: %v)", job.Name(), interval)

	for {
		select {
		case <-ticker.C:
			if err := job.Run(); err != nil {
				log.Printf("Background job '%s' failed: %v", job.Name(), err)
			}
		case <-s.stop:
			return
		}
	}
}

type DownloadSyncJob struct {
	movieService SyncableService
}

type SyncableService interface {
	SyncQueue() error
}

func NewDownloadSyncJob(movieSvc SyncableService) *DownloadSyncJob {
	return &DownloadSyncJob{
		movieService: movieSvc,
	}
}

func (j *DownloadSyncJob) Run() error {
	return j.movieService.SyncQueue()
}

func (j *DownloadSyncJob) Name() string {
	return "DownloadSync"
}

func (j *DownloadSyncJob) Interval() time.Duration {
	return 30 * time.Second
}
