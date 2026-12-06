package indexer

type Default struct {
	Kind    string `json:"kind"`
	Name    string `json:"name"`
	BaseURL string `json:"baseUrl"`
}

// Defaults are the shipped endpoints. The runtime never follows indexer
// redirects, so each is the final host. EZTV has none because every public
// mirror answers with a bot challenge; Torznab endpoints are always custom.
var Defaults = []Default{
	{Kind: "bitsearch", Name: "BitSearch", BaseURL: "https://bitsearch.eu"},
	{Kind: "torrentdownload", Name: "TorrentDownload", BaseURL: "https://www.torrentdownloads.pro"},
	{Kind: "eztv", Name: "EZTV", BaseURL: ""},
	{Kind: "torznab", Name: "Torznab", BaseURL: ""},
	{Kind: "nyaa", Name: "Nyaa", BaseURL: "https://nyaa.si"},
}

func DefaultFor(kind string) (Default, bool) {
	for _, d := range Defaults {
		if d.Kind == kind {
			return d, true
		}
	}
	return Default{}, false
}
