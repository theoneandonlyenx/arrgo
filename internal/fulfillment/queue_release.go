package fulfillment

// AttemptRelease names the reservoir release an attempt downloads and the first
// indexer that supplied it. Both are empty for manual intake without a candidate.
func (r *Repository) AttemptRelease(a *DownloadAttempt) (title, indexer string, err error) {
	if a == nil || a.CandidateID == 0 {
		return "", "", nil
	}
	entries, err := r.ListReservoirByIntent(a.IntentID)
	if err != nil {
		return "", "", err
	}
	for _, entry := range entries {
		if entry.ID == a.CandidateID || entry.SourceCandidateID == a.CandidateID {
			if len(entry.Indexers) > 0 {
				indexer = entry.Indexers[0]
			}
			return entry.Title, indexer, nil
		}
	}
	return "", "", nil
}
