package arrcompat

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/theoneandonlyenx/arrgo/internal/indexer"
	"github.com/theoneandonlyenx/arrgo/internal/quality"
)

// Profile is the Radarr (and Sonarr v4) quality profile shape.
type Profile struct {
	ID                int                  `json:"id"`
	Name              string               `json:"name"`
	UpgradeAllowed    bool                 `json:"upgradeAllowed"`
	Cutoff            int                  `json:"cutoff"`
	Items             []ProfileItem        `json:"items"`
	MinFormatScore    int                  `json:"minFormatScore"`
	CutoffFormatScore int                  `json:"cutoffFormatScore"`
	FormatItems       []quality.FormatItem `json:"formatItems"`
}

// ProfileItem is a quality (Quality set) or a group (ID, Name and Items set).
type ProfileItem struct {
	ID      int           `json:"id,omitempty"`
	Name    string        `json:"name,omitempty"`
	Quality *QualityRef   `json:"quality,omitempty"`
	Items   []ProfileItem `json:"items"`
	Allowed bool          `json:"allowed"`
}

type QualityRef struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

// UnmarshalJSON also accepts a bare quality id, the flat shape ArrGo's Sonarr GET serves.
func (q *QualityRef) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] != '{' && b[0] != 'n' {
		return json.Unmarshal(b, &q.ID)
	}
	type plain QualityRef
	return json.Unmarshal(b, (*plain)(q))
}

// profileInput is a PUT/POST body; absent fields keep their stored value.
type profileInput struct {
	Name              string               `json:"name"`
	UpgradeAllowed    *bool                `json:"upgradeAllowed"`
	UpgradesAllowed   *bool                `json:"upgradesAllowed"`
	Cutoff            *int                 `json:"cutoff"`
	Items             []ProfileItem        `json:"items"`
	MinFormatScore    *int                 `json:"minFormatScore"`
	CutoffFormatScore *int                 `json:"cutoffFormatScore"`
	FormatItems       []quality.FormatItem `json:"formatItems"`
}

// ToProfile renders a stored profile in the Radarr shape; ArrGo has no quality groups.
func ToProfile(p quality.QualityProfile) Profile {
	out := Profile{ID: p.ID, Name: p.Name, UpgradeAllowed: p.UpgradeAllowed, Cutoff: p.Cutoff,
		Items: make([]ProfileItem, len(p.Items)), MinFormatScore: p.MinFormatScore,
		CutoffFormatScore: p.CutoffFormatScore, FormatItems: p.FormatItems}
	for i, item := range p.Items {
		q, _ := quality.GetQualityByID(item.QualityID)
		out.Items[i] = ProfileItem{Quality: &QualityRef{ID: item.QualityID, Name: q.Name}, Items: []ProfileItem{}, Allowed: item.Allowed}
	}
	if out.FormatItems == nil {
		out.FormatItems = []quality.FormatItem{}
	}
	return out
}

// resolveQuality prefers the name because tools may carry Radarr's own ids, which differ from ArrGo's.
func resolveQuality(ref *QualityRef) (quality.Quality, bool) {
	if ref == nil {
		return quality.Quality{}, false
	}
	if ref.Name != "" {
		for _, q := range quality.Qualities {
			if strings.EqualFold(q.Name, ref.Name) {
				return q, true
			}
		}
		return quality.Quality{}, false // a named quality ArrGo lacks must not fall through to a foreign id
	}
	return quality.GetQualityByID(ref.ID)
}

// flatten turns Radarr items, possibly grouped, into ArrGo's flat list. A group's allowed applies to its
// members, unknown qualities are dropped, and groupBest maps each group id to its highest-ranked member.
func flatten(items []ProfileItem, groupAllowed *bool, out *[]quality.QualityProfileItem, groupBest map[int]quality.Quality) (best quality.Quality, found bool) {
	for _, item := range items {
		if item.Quality == nil {
			if len(item.Items) == 0 {
				continue
			}
			allowed := item.Allowed
			if groupAllowed != nil {
				allowed = *groupAllowed
			}
			if b, ok := flatten(item.Items, &allowed, out, groupBest); ok {
				groupBest[item.ID] = b
				if !found || b.Rank > best.Rank {
					best, found = b, true
				}
			}
			continue
		}
		q, ok := resolveQuality(item.Quality)
		if !ok || containsQuality(*out, q.ID) {
			continue
		}
		allowed := item.Allowed
		if groupAllowed != nil {
			allowed = *groupAllowed
		}
		*out = append(*out, quality.QualityProfileItem{QualityID: q.ID, Allowed: allowed})
		if !found || q.Rank > best.Rank {
			best, found = q, true
		}
	}
	return best, found
}

func containsQuality(items []quality.QualityProfileItem, id int) bool {
	for _, item := range items {
		if item.QualityID == id {
			return true
		}
	}
	return false
}

// apply merges in into p. A cutoff naming a group becomes the group's best member.
func (in profileInput) apply(p *quality.QualityProfile) error {
	if name := strings.TrimSpace(in.Name); name != "" {
		p.Name = name
	}
	if in.UpgradeAllowed != nil {
		p.UpgradeAllowed = *in.UpgradeAllowed
	} else if in.UpgradesAllowed != nil {
		p.UpgradeAllowed = *in.UpgradesAllowed
	}
	groupBest := map[int]quality.Quality{}
	if in.Items != nil {
		items := []quality.QualityProfileItem{}
		flatten(in.Items, nil, &items, groupBest)
		p.Items = items
	}
	if in.Cutoff != nil {
		if b, ok := groupBest[*in.Cutoff]; ok {
			p.Cutoff = b.ID
		} else if _, ok := quality.GetQualityByID(*in.Cutoff); ok || *in.Cutoff == 0 {
			p.Cutoff = *in.Cutoff
		} else {
			return fmt.Errorf("unknown cutoff %d", *in.Cutoff)
		}
	}
	if in.MinFormatScore != nil {
		p.MinFormatScore = *in.MinFormatScore
	}
	if in.CutoffFormatScore != nil {
		p.CutoffFormatScore = *in.CutoffFormatScore
	}
	if in.FormatItems != nil {
		p.FormatItems = in.FormatItems
	}
	return nil
}

// sameProfile reports whether saving b over a would store nothing new; the repository bumps
// policy_version on every update, which re-ranks every reservoir, so tools that resend an unchanged
// profile on each sync must not reach it.
func sameProfile(a, b quality.QualityProfile) bool {
	if a.Name != b.Name || a.UpgradeAllowed != b.UpgradeAllowed || a.Cutoff != b.Cutoff ||
		a.MinFormatScore != b.MinFormatScore || a.CutoffFormatScore != b.CutoffFormatScore || len(a.Items) != len(b.Items) {
		return false
	}
	for i := range a.Items {
		if a.Items[i].QualityID != b.Items[i].QualityID || a.Items[i].Allowed != b.Items[i].Allowed {
			return false
		}
	}
	scores := func(items []quality.FormatItem) map[int]int {
		m := map[int]int{}
		for _, f := range items {
			if f.Score != 0 {
				m[f.Format] = f.Score
			}
		}
		return m
	}
	sa, sb := scores(a.FormatItems), scores(b.FormatItems)
	if len(sa) != len(sb) {
		return false
	}
	for id, score := range sa {
		if sb[id] != score {
			return false
		}
	}
	return true
}

func (h *handler) getProfile(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	p, err := h.svc.Get(id)
	if err != nil {
		serverError(w, err)
		return
	}
	if p == nil {
		http.NotFound(w, r)
		return
	}
	writeJSON(w, http.StatusOK, ToProfile(*p))
}

func (h *handler) profileSchema(w http.ResponseWriter, r *http.Request) {
	formats, err := h.svc.ListFormats()
	if err != nil {
		serverError(w, err)
		return
	}
	p := quality.QualityProfile{FormatItems: make([]quality.FormatItem, len(formats))}
	for _, q := range quality.Qualities {
		p.Items = append(p.Items, quality.QualityProfileItem{QualityID: q.ID})
	}
	for i, f := range formats {
		p.FormatItems[i] = quality.FormatItem{Format: f.ID, Name: f.Name}
	}
	writeJSON(w, http.StatusOK, ToProfile(p))
}

func (h *handler) createProfile(w http.ResponseWriter, r *http.Request) {
	var in profileInput
	if !decode(w, r, &in) {
		return
	}
	p := quality.QualityProfile{Policy: indexer.DefaultPolicy()}
	if err := in.apply(&p); err != nil {
		badRequest(w, err)
		return
	}
	if err := h.svc.Create(&p); err != nil {
		badRequest(w, err)
		return
	}
	h.writeProfile(w, http.StatusCreated, p.ID)
}

func (h *handler) updateProfile(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var in profileInput
	if !decode(w, r, &in) {
		return
	}
	current, err := h.svc.Get(id)
	if err != nil {
		serverError(w, err)
		return
	}
	if current == nil {
		http.NotFound(w, r)
		return
	}
	next := *current
	if err := in.apply(&next); err != nil {
		badRequest(w, err)
		return
	}
	if !sameProfile(*current, next) {
		if err := h.svc.Update(&next); err != nil {
			switch {
			case errors.Is(err, quality.ErrNotFound):
				http.NotFound(w, r)
			case errors.Is(err, quality.ErrStalePolicyVersion):
				http.Error(w, "quality profile was updated by another request", http.StatusConflict)
			default:
				badRequest(w, err)
			}
			return
		}
	}
	h.writeProfile(w, http.StatusAccepted, id)
}

// writeProfile re-reads the profile so the response lists every format, as GET does.
func (h *handler) writeProfile(w http.ResponseWriter, status, id int) {
	p, err := h.svc.Get(id)
	if err != nil || p == nil {
		serverError(w, fmt.Errorf("reload quality profile %d: %v", id, err))
		return
	}
	writeJSON(w, status, ToProfile(*p))
}
