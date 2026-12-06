package indexer

// TargetKind says whether a Target is a movie or one episode of a show.
type TargetKind string

const (
	TargetMovie   TargetKind = "movie"
	TargetEpisode TargetKind = "episode"
)

// Target is the media item a release must be. Titles[0] is the primary title;
// the rest are aliases.
type Target struct {
	Kind                TargetKind
	Titles              []string
	Year                int
	OriginalLanguage    string
	OriginCountries     []string
	RuntimeMinutes      int
	ImdbID              string
	TmdbID              int
	TvdbID              int
	Season              int
	Episode             int
	AbsoluteEpisode     int
	AirDate             string
	YearEpisode         int // place of the episode among the show's regular episodes of its air year
	YearEpisodeCount    int // regular episodes of the show that aired in AirDate's year
	SeasonEpisodeCount  int
	SeasonWantedCount   int
	SceneEpisodeOffsets map[int]int
}
