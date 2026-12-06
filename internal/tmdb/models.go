package tmdb

type MovieDetails struct {
	ID                int                    `json:"id"`
	Title             string                 `json:"title"`
	Overview          string                 `json:"overview"`
	PosterPath        string                 `json:"poster_path"`
	ReleaseDate       string                 `json:"release_date"`
	Runtime           int                    `json:"runtime"`
	Genres            []Genre                `json:"genres"`
	Status            string                 `json:"status"`
	ImdbID            string                 `json:"imdb_id"`
	OriginalTitle     string                 `json:"original_title"`
	OriginalLanguage  string                 `json:"original_language"`
	AlternativeTitles MovieAlternativeTitles `json:"alternative_titles"`
	Translations      Translations           `json:"translations"`
	ReleaseDates      MovieReleaseDates      `json:"release_dates"`
}

type MovieReleaseDates struct {
	Results []CountryReleaseDates `json:"results"`
}

type CountryReleaseDates struct {
	Country      string        `json:"iso_3166_1"`
	ReleaseDates []ReleaseDate `json:"release_dates"`
}

type ReleaseDate struct {
	ReleaseDate string `json:"release_date"`
	Type        int    `json:"type"`
}

type MovieAlternativeTitles struct {
	Titles []AlternativeTitle `json:"titles"`
}

type TVAlternativeTitles struct {
	Results []AlternativeTitle `json:"results"`
}

type AlternativeTitle struct {
	Title string `json:"title"`
}

type Translations struct {
	Translations []Translation `json:"translations"`
}

type Translation struct {
	Data TranslationData `json:"data"`
}

type TranslationData struct {
	Title string `json:"title"`
	Name  string `json:"name"`
}

type Genre struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

type SearchResult struct {
	Page         int           `json:"page"`
	Results      []MovieResult `json:"results"`
	TotalPages   int           `json:"total_pages"`
	TotalResults int           `json:"total_results"`
}

type MovieResult struct {
	ID            int    `json:"id"`
	Title         string `json:"title"`
	Year          string `json:"release_date"` // We'll parse year from this
	PosterPath    string `json:"poster_path"`
	Overview      string `json:"overview"`
	OriginalTitle string `json:"original_title"`
}

// TVShowResult is a single result from /search/tv.
type TVShowResult struct {
	ID           int    `json:"id"`
	Name         string `json:"name"`
	FirstAirDate string `json:"first_air_date"`
	PosterPath   string `json:"poster_path"`
	Overview     string `json:"overview"`
	OriginalName string `json:"original_name"`
}

// TVSearchResult is the envelope for /search/tv.
type TVSearchResult struct {
	Page         int            `json:"page"`
	Results      []TVShowResult `json:"results"`
	TotalPages   int            `json:"total_pages"`
	TotalResults int            `json:"total_results"`
}

// TVFindResult is the TV portion of TMDb's /find/{external_id} response.
// Seerr supplies TVDB identities to Sonarr's lookup endpoint, so ArrGo uses
// this response to resolve the canonical TMDb show identity before intake.
type TVFindResult struct {
	TVResults []TVShowResult `json:"tv_results"`
}

// FindResult is TMDb's /find/{external_id} response.
type FindResult struct {
	MovieResults []MovieResult  `json:"movie_results"`
	TVResults    []TVShowResult `json:"tv_results"`
}

type TVNetwork struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

// TVSeasonSummary is the season list embedded in /tv/{id}.
type TVSeasonSummary struct {
	ID           int    `json:"id"`
	Name         string `json:"name"`
	SeasonNumber int    `json:"season_number"`
	EpisodeCount int    `json:"episode_count"`
	Overview     string `json:"overview"`
	PosterPath   string `json:"poster_path"`
	AirDate      string `json:"air_date"`
}

// TVShowDetails is the response of /tv/{id}.
type TVShowDetails struct {
	ID                int                 `json:"id"`
	Name              string              `json:"name"`
	Overview          string              `json:"overview"`
	PosterPath        string              `json:"poster_path"`
	BackdropPath      string              `json:"backdrop_path"`
	FirstAirDate      string              `json:"first_air_date"`
	LastAirDate       string              `json:"last_air_date"`
	Status            string              `json:"status"`
	Networks          []TVNetwork         `json:"networks"`
	NumberOfSeasons   int                 `json:"number_of_seasons"`
	Seasons           []TVSeasonSummary   `json:"seasons"`
	OriginalName      string              `json:"original_name"`
	OriginalLanguage  string              `json:"original_language"`
	OriginCountry     []string            `json:"origin_country"`
	EpisodeRunTime    []int               `json:"episode_run_time"`
	AlternativeTitles TVAlternativeTitles `json:"alternative_titles"`
	Translations      Translations        `json:"translations"`
}

// TVEpisode is a single episode from /tv/{id}/season/{n}.
type TVEpisode struct {
	ID            int    `json:"id"`
	Name          string `json:"name"`
	EpisodeNumber int    `json:"episode_number"`
	SeasonNumber  int    `json:"season_number"`
	Overview      string `json:"overview"`
	AirDate       string `json:"air_date"`
	Runtime       int    `json:"runtime"`
}

// TVSeasonDetails is the response of /tv/{id}/season/{n}.
type TVSeasonDetails struct {
	ID           int         `json:"id"`
	Name         string      `json:"name"`
	SeasonNumber int         `json:"season_number"`
	Overview     string      `json:"overview"`
	AirDate      string      `json:"air_date"`
	Episodes     []TVEpisode `json:"episodes"`
}

// TVExternalIDs is the response of /tv/{id}/external_ids.
type TVExternalIDs struct {
	ID       int    `json:"id"`
	ImdbID   string `json:"imdb_id"`
	TvdbID   int    `json:"tvdb_id"`
	TvrageID int    `json:"tvrage_id"`
}
