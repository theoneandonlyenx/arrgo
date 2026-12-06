package notifications

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// LastWatched asks the first Jellyfin/Emby channel for the furthest episode of
// a show any user has watched. ok is false when no server is set up, the show
// isn't there, or nothing has been watched.
func (s *Service) LastWatched(tmdbID int, title string) (season, episode int, ok bool) {
	channels, err := s.GetAll()
	if err != nil {
		return 0, 0, false
	}
	for _, n := range channels {
		if n.Implementation != "Jellyfin" {
			continue
		}
		var config JellyfinConfig
		if decodeConfig(n, &config) != nil || config.Host == "" || config.APIKey == "" {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		season, episode, ok = lastWatched(ctx, config, tmdbID, title)
		cancel()
		return season, episode, ok
	}
	return 0, 0, false
}

func lastWatched(ctx context.Context, config JellyfinConfig, tmdbID int, title string) (int, int, bool) {
	baseURL, header := mediaServerRequest(config, strings.ToLower(strings.TrimSpace(config.ServerType)))
	var users []struct{ Id string }
	if err := getJSON(ctx, baseURL+"/Users", header, &users); err != nil || len(users) == 0 {
		return 0, 0, false
	}
	var series struct {
		Items []struct {
			Id          string
			ProviderIds map[string]string
		}
	}
	query := url.Values{"IncludeItemTypes": {"Series"}, "Recursive": {"true"}, "Fields": {"ProviderIds"}, "SearchTerm": {title}, "userId": {users[0].Id}}
	if err := getJSON(ctx, baseURL+"/Items?"+query.Encode(), header, &series); err != nil {
		return 0, 0, false
	}
	seriesID := ""
	for _, item := range series.Items {
		if item.ProviderIds["Tmdb"] == strconv.Itoa(tmdbID) {
			seriesID = item.Id
			break
		}
	}
	if seriesID == "" {
		return 0, 0, false
	}
	bestSeason, bestEpisode, found := 0, 0, false
	for _, user := range users {
		var episodes struct {
			Items []struct {
				ParentIndexNumber int
				IndexNumber       int
				UserData          struct{ Played bool }
			}
		}
		target := fmt.Sprintf("%s/Shows/%s/Episodes?userId=%s&Fields=UserData", baseURL, url.PathEscape(seriesID), url.QueryEscape(user.Id))
		if getJSON(ctx, target, header, &episodes) != nil {
			continue
		}
		for _, ep := range episodes.Items {
			if !ep.UserData.Played || ep.ParentIndexNumber < 1 {
				continue
			}
			if !found || ep.ParentIndexNumber > bestSeason || (ep.ParentIndexNumber == bestSeason && ep.IndexNumber > bestEpisode) {
				bestSeason, bestEpisode, found = ep.ParentIndexNumber, ep.IndexNumber, true
			}
		}
	}
	return bestSeason, bestEpisode, found
}
