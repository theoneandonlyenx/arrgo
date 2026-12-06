package shows

import (
	"fmt"
	"path/filepath"
	"sort"

	"github.com/theoneandonlyenx/arrgo/internal/fulfillment"
	"github.com/theoneandonlyenx/arrgo/internal/indexer/parser"
	"github.com/theoneandonlyenx/arrgo/internal/notifications"
	"github.com/theoneandonlyenx/arrgo/internal/tmdb"
)

// seriesPayload carries the show identity every series event shares.
func seriesPayload(show *Show) *notifications.NotificationPayload {
	p := &notifications.NotificationPayload{
		SeriesID:    show.ID,
		SeriesTitle: show.Title,
		SeriesYear:  show.Year,
		TmdbID:      show.TmdbID,
		TvdbID:      show.TvdbID,
		ImdbID:      show.ImdbID,
	}
	if show.RootFolderPath != "" {
		p.SeriesPath = filepath.Join(show.RootFolderPath, show.FolderName())
	}
	if show.PosterPath != "" {
		p.PosterURL = tmdb.ImageBaseURL + show.PosterPath
	}
	return p
}

// episodeInfos resolves refs to ArrGo episode rows, ordered by season and
// episode; refs without a row keep their numbers and a zero id.
func (r *Repository) episodeInfos(showID int, refs []parser.EpisodeRef) []notifications.EpisodeInfo {
	rows, _ := r.Episodes(showID)
	byRef := make(map[parser.EpisodeRef]Episode, len(rows))
	for _, e := range rows {
		byRef[parser.EpisodeRef{Season: e.SeasonNumber, Episode: e.EpisodeNumber}] = e
	}
	infos := make([]notifications.EpisodeInfo, 0, len(refs))
	for _, ref := range refs {
		e := byRef[ref]
		infos = append(infos, notifications.EpisodeInfo{ID: e.ID, SeasonNumber: ref.Season, EpisodeNumber: ref.Episode, Title: e.Title})
	}
	sort.Slice(infos, func(i, j int) bool {
		if infos[i].SeasonNumber != infos[j].SeasonNumber {
			return infos[i].SeasonNumber < infos[j].SeasonNumber
		}
		return infos[i].EpisodeNumber < infos[j].EpisodeNumber
	})
	return infos
}

// HandleFulfillmentEvent is an events.Manager subscriber. The engine publishes
// after commit but holds its lock, so this only reads and hands off to Notify.
func (s *Service) HandleFulfillmentEvent(eventType string, payload any) {
	if s.notificationSvc == nil || s.lifecycle == nil {
		return
	}
	switch v := payload.(type) {
	case *fulfillment.DownloadAttempt:
		if eventType != fulfillment.EventAttemptTransitioned || v.State != fulfillment.AttemptFailed {
			return
		}
		if intent, err := s.lifecycle.fulfillmentRepo.GetIntent(v.IntentID); err == nil {
			s.notifyIntent(intent, notifications.EventTypeDownloadFailure, "Download Failed", "download failed", v.Reason, fmt.Sprintf("failure:%d", v.ID))
		}
	case *fulfillment.Intent:
		if eventType == fulfillment.EventIntentTransitioned && v.State == fulfillment.IntentNeedsAttention {
			s.notifyIntent(v, notifications.EventTypeManualInteraction, "Manual Interaction Required", "needs attention", v.Reason, fmt.Sprintf("attention:%d:%d", v.ID, v.PolicyVersion))
		}
	}
}

func (s *Service) notifyIntent(intent *fulfillment.Intent, eventType notifications.EventType, subject, what, reason, key string) {
	showID, season, episode, ok := ParseEpisodeKey(intent.ExternalKey)
	if !ok {
		return
	}
	show, err := s.repo.GetByTmdbID(showID)
	if err != nil || show == nil {
		return
	}
	payload := seriesPayload(show)
	payload.SeasonNumber = season
	payload.Episodes = s.repo.episodeInfos(show.ID, []parser.EpisodeRef{{Season: season, Episode: episode}})
	payload.Reason = reason
	payload.DedupKey = key
	s.notificationSvc.Notify(eventType, subject, episodeSubject(show, season, episode, episodeTitleOf(payload.Episodes, season, episode))+" "+what, payload)
}
