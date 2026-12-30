package stremio

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/kipsilabs/seedstrem/internal/meta"
	"github.com/kipsilabs/seedstrem/internal/metainfo"
	"github.com/kipsilabs/seedstrem/internal/torrents"
)

func (h *Handler) playURL(s Settings, q meta.Query, hash, magnet, indexer string, indexerID int, raw []byte) string {
	base := strings.TrimSuffix(s.ExternalURL, "/") + "/stremio"
	if s.profile.ID != "" {
		base += "/" + s.profile.ID
	}
	v := url.Values{}
	v.Set("magnet", magnet)
	setContentIdentity(v, q)
	if indexer != "" {
		v.Set("ix", indexer)
	}
	if indexerID > 0 {
		// Trackers can share an infohash but supply different magnets and
		// .torrent files. Remember the source alongside the exact release.
		h.torrentFiles.put(s.profile.ID+"/"+v.Encode(), indexerID, raw)
		v.Set("ixid", strconv.Itoa(indexerID))
	}
	return base + "/play/" + hash + "?" + v.Encode()
}

// A first play after a restart or cache eviction can need the original
// .torrent again. Only refresh new downloads. Existing ones already have
// their first source in the store and never need another search here.
func (h *Handler) refreshRelease(ctx context.Context, s Settings, sel torrents.Selector, hash, magnet string, id int) torrentFileEntry {
	if _, ok := h.svc.StoredByHashes(ctx, []string{hash})[hash]; ok {
		return torrentFileEntry{}
	}
	q := meta.Query{Source: sel.Source, ID: sel.ContentRef, Season: sel.Season, Episode: sel.Episode}
	if sel.IsSeries {
		q.Kind = meta.KindSeries
	}
	if q.ID == "" || !h.contentEnabled(s.Addon, q) {
		return torrentFileEntry{}
	}
	// A named profile has already checked this ID against its selection.
	// Only the tracker that returned this release can supply its file.
	if s.profile.ID != "" {
		s.Prowlarr.IndexerIDs = []int{id}
		s.profile.IndexerIDs = s.Prowlarr.IndexerIDs
	}
	results, _ := h.discoverySearch(ctx, q, s)
	for _, res := range results {
		if res.IndexerID == id && res.MagnetURL == magnet {
			return torrentFileEntry{indexerID: id, raw: res.TorrentFile}
		}
	}
	return torrentFileEntry{}
}

// play handles GET|HEAD /play/{infohash} — the resolve half. It adds the
// magnet to qBittorrent, waits for metadata, selects the matching file,
// and 302-redirects to the /dl streaming endpoint.
func (h *Handler) play(w http.ResponseWriter, r *http.Request, s Settings) {
	ctx := r.Context()
	infohash := strings.ToLower(chi.URLParam(r, "infohash"))
	values := r.URL.Query()
	magnet := values.Get("magnet")

	if magnet == "" {
		http.Error(w, "missing magnet", http.StatusBadRequest)
		return
	}
	// Guard: the magnet must match the path infohash.
	if hash, _, err := metainfo.FromMagnet(magnet); err != nil || hash != infohash {
		http.Error(w, "magnet does not match infohash", http.StatusBadRequest)
		return
	}

	sel := torrents.Selector{
		// Legacy URLs may omit the content identity or tracker name.
		Source:     values.Get("src"),
		ContentRef: values.Get("cid"),
		Indexer:    values.Get("ix"),
		UserAgent:  r.UserAgent(),
	}
	if values.Get("series") == "1" {
		sel.IsSeries = true
		sel.Season, _ = strconv.Atoi(values.Get("s"))
		sel.Episode, _ = strconv.Atoi(values.Get("e"))
	}

	// Original play URLs predate numeric indexer IDs.
	var release torrentFileEntry
	if s.profile.ID != "" || values.Has("ixid") {
		id, err := strconv.Atoi(values.Get("ixid"))
		if err != nil || id <= 0 || len(values["ixid"]) != 1 ||
			(s.profile.ID != "" && !slices.Contains(s.profile.IndexerIDs, id)) {
			http.Error(w, "invalid stream source", http.StatusForbidden)
			return
		}
		values.Del("ixid")
		release = h.torrentFiles.get(s.profile.ID + "/" + values.Encode())
		if release.indexerID == 0 {
			release = h.refreshRelease(ctx, s, sel, infohash, magnet, id)
		}
		if release.indexerID != 0 && release.indexerID != id {
			http.Error(w, "indexer does not match release", http.StatusForbidden)
			return
		}
	}

	sel.IndexerID = release.indexerID
	h.logger.Debug("stremio: play resolve",
		"infohash", infohash, "series", sel.IsSeries, "season", sel.Season, "episode", sel.Episode)

	link, err := h.svc.Resolve(ctx, magnet, release.raw, sel)
	if err != nil {
		switch {
		case errors.Is(err, torrents.ErrMetadataTimeout):
			w.Header().Set("Retry-After", "5")
			http.Error(w, "torrent metadata not ready yet", http.StatusServiceUnavailable)
		case errors.Is(err, torrents.ErrNoFileMatch):
			http.Error(w, "no matching file in torrent", http.StatusNotFound)
		default:
			h.logger.Error("stremio: resolve failed", "infohash", infohash, "error", err)
			http.Error(w, "failed to resolve stream", http.StatusBadGateway)
		}
		return
	}

	target := strings.TrimSuffix(s.ExternalURL, "/") + "/dl/" + link.Token
	h.logger.Debug("stremio: play resolved",
		"infohash", infohash, "file", link.Path, "token", link.Token)
	http.Redirect(w, r, target, http.StatusFound)
}
