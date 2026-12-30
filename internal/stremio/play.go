package stremio

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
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

// A keyless Prowlarr setup still needs an unpredictable signing key.
var fallbackPlayKey = rand.Text()

// A numeric source can suppress future searches. Bind it to the release,
// content and installation so a caller cannot supply their own attribution.
// The same signature keys the .torrent cache: equal hashes on two trackers
// need not have the same announce URLs.
func (s Settings) playSignature(hash string, values url.Values) string {
	key := s.Prowlarr.APIKey
	if key == "" {
		key = fallbackPlayKey
	}
	mac := hmac.New(sha256.New, []byte(key))
	fmt.Fprintf(mac, "seedstrem/play/%s/%s?%s", s.profile.ID, hash, values.Encode())
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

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
		v.Set("ixid", strconv.Itoa(indexerID))
		sig := s.playSignature(hash, v)
		v.Set("sig", sig)
		if len(raw) > 0 {
			h.torrentFiles.put(sig, raw)
		}
	}
	return base + "/play/" + hash + "?" + v.Encode()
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

	// Legacy URLs on the original route have no source ID.
	var indexerID int
	var torrentFile []byte
	if s.profile.ID != "" || values.Has("ixid") {
		sig := values.Get("sig")
		values.Del("sig")
		indexerID, _ = strconv.Atoi(values.Get("ixid"))
		if indexerID <= 0 || !hmac.Equal([]byte(sig), []byte(s.playSignature(infohash, values))) ||
			(s.profile.ID != "" && !slices.Contains(s.profile.IndexerIDs, indexerID)) {
			http.Error(w, "invalid or expired stream source", http.StatusForbidden)
			return
		}
		torrentFile = h.torrentFiles.get(sig)
	}

	sel := torrents.Selector{
		IndexerID: indexerID,
		// Content identity (empty when the stream URL predates it) — used
		// only to persist what this torrent was added for, so later stream
		// requests can surface it as already-owned.
		Source:     values.Get("src"),
		ContentRef: values.Get("cid"),
		// Prowlarr indexer this release came from (empty for stream URLs
		// that predate it) — persisted so cleanup can apply the indexer's
		// own seed time.
		Indexer:   values.Get("ix"),
		UserAgent: r.UserAgent(),
	}
	if values.Get("series") == "1" {
		sel.IsSeries = true
		sel.Season, _ = strconv.Atoi(values.Get("s"))
		sel.Episode, _ = strconv.Atoi(values.Get("e"))
	}
	h.logger.Debug("stremio: play resolve",
		"infohash", infohash, "series", sel.IsSeries, "season", sel.Season, "episode", sel.Episode)

	link, err := h.svc.Resolve(ctx, magnet, torrentFile, sel)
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
