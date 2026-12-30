// Package stremio implements seedstrem's Stremio addon: a stream-only
// manifest plus a stream handler (Prowlarr search) and a resolve-on-play
// handler that adds the chosen torrent to qBittorrent and redirects to
// the /dl streaming endpoint.
package stremio

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/kipsilabs/seedstrem/internal/config"
	"github.com/kipsilabs/seedstrem/internal/diskusage"
	"github.com/kipsilabs/seedstrem/internal/meta"
	"github.com/kipsilabs/seedstrem/internal/prowlarr"
	"github.com/kipsilabs/seedstrem/internal/torrents"
)

// indexerCacheTTL bounds how often the (id-search) capability split
// re-fetches Prowlarr's indexer list. A stream request otherwise pays
// an extra Prowlarr round trip on every single lookup.
const indexerCacheTTL = 5 * time.Minute

// ProwlarrSettings is the live Prowlarr configuration.
type ProwlarrSettings struct {
	URL             string
	APIKey          string
	MovieCategories []int
	TVCategories    []int
	AnimeCategories []int
	IndexerIDs      []int
	// SearchTimeout is the global budget for a discovery search across
	// indexers; 0 waits for every indexer. See prowlarr.Client.SearchEach.
	SearchTimeout time.Duration
	// SearchCacheTTL is how long search results are served from memory
	// before Prowlarr is queried again for the same search. 0 disables
	// caching (every request searches live).
	SearchCacheTTL time.Duration
	// QuickTimeout makes uncached discovery searches progressive; see
	// config.Prowlarr.QuickTimeout. 0 disables it.
	QuickTimeout time.Duration
}

// AddonSettings includes the shared content toggles and any named profiles.
type AddonSettings = config.Addon

// DiskSettings configures the disk-usage gate that withholds new streams
// once the download disk is too full. A zero MaxUsagePercent or empty Path
// disables it.
type DiskSettings struct {
	// MaxUsagePercent is the used-disk percentage (0..100) at/above which
	// no new streams are offered. 0 disables the gate.
	MaxUsagePercent int
	// Path is the local directory whose filesystem usage is measured.
	Path string
}

// Settings is the live configuration slice the handlers need, fetched per
// request so config hot-reload takes effect without restart.
type Settings struct {
	ExternalURL string
	Prowlarr    ProwlarrSettings
	Addon       AddonSettings
	Filters     prowlarr.Filters
	MaxResults  int
	Disk        DiskSettings
	profile     config.AddonProfile // zero for the original, unscoped installation
}

type metadataResolver interface {
	Meta(context.Context, string, string) (meta.Info, error)
	ResolveTMDbID(context.Context, string, string) (int, error)
	AnimeTitle(context.Context, string, string) (string, error)
}

// Handler serves the Stremio addon endpoints.
type Handler struct {
	svc      *torrents.Service
	meta     metadataResolver
	settings func() Settings
	version  string
	logger   *slog.Logger

	indexerCacheMu sync.Mutex
	indexerCache   []prowlarr.IndexerInfo
	indexerCacheAt time.Time

	torrentFiles *torrentFileCache
	searchCache  *searchCache

	// flights are the progressive discovery searches still running,
	// keyed like searchCache; see progressiveSearch.
	flightsMu sync.Mutex
	flights   map[string]*discoveryFlight

	// diskUsage reports (used, total) bytes for a local path. Injectable
	// for tests; defaults to diskusage.Stat.
	diskUsage func(path string) (used, total int64, err error)
}

// New creates the addon handler. meta is shared (its cache persists);
// the Prowlarr client is built per request from live settings.
func New(svc *torrents.Service, m *meta.Client, settings func() Settings, version string, logger *slog.Logger) *Handler {
	if logger == nil {
		logger = slog.Default()
	}
	return &Handler{svc: svc, meta: m, settings: settings, version: version, logger: logger, torrentFiles: newTorrentFileCache(), searchCache: newSearchCache(), diskUsage: diskusage.Stat}
}

// Router returns the chi router for mounting at /stremio.
func (h *Handler) Router() http.Handler {
	r := chi.NewRouter()
	r.Use(cors)
	for _, prefix := range []string{"", "/{profile}"} {
		r.Get(prefix+"/manifest.json", h.withSettings(h.manifest))
		r.Get(prefix+"/stream/{type}/{id}", h.withSettings(h.stream))
		r.Get(prefix+"/play/{infohash}", h.withSettings(h.play))
		r.Head(prefix+"/play/{infohash}", h.withSettings(h.play))
	}
	return r
}

// cors adds the permissive CORS headers Stremio clients require.
func cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Headers", "*")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// Resolve the installation from the path on every request. Override only
// the request's settings copy, leaving global searches and RSS untouched.
func (h *Handler) withSettings(next func(http.ResponseWriter, *http.Request, Settings)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s := h.settings()
		id := chi.URLParam(r, "profile")
		if id != "" {
			for _, p := range s.Addon.Profiles {
				if p.ID == id && len(p.IndexerIDs) > 0 {
					s.profile = p
					s.Prowlarr.IndexerIDs = p.IndexerIDs
					break
				}
			}
			if s.profile.ID == "" {
				http.NotFound(w, r)
				return
			}
		}
		next(w, r, s)
	}
}

func (h *Handler) manifest(w http.ResponseWriter, _ *http.Request, s Settings) {
	m := BuildManifest(h.version, s.Addon)
	if s.profile.ID != "" {
		m.ID += "." + s.profile.ID
		m.Name = s.profile.Name
	}
	writeJSON(w, http.StatusOK, m)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (h *Handler) prowlarr(s Settings) *prowlarr.Client {
	return prowlarr.New(s.Prowlarr.URL, s.Prowlarr.APIKey)
}

// searchEach wraps prowlarr.Client.SearchEach with the search-result
// cache: a repeated search within Prowlarr.SearchCacheTTL is answered
// from memory, and concurrent identical searches share one underlying
// Prowlarr call. A TTL of 0 disables the cache (live behavior).
func (h *Handler) searchEach(ctx context.Context, pc *prowlarr.Client, s Settings, query, searchType string, categories, indexerIDs []int) ([]prowlarr.Result, error) {
	key := searchCacheKey(s.Prowlarr.URL, query, searchType, categories, indexerIDs)
	results, hit, err := h.searchCache.do(key, s.Prowlarr.SearchCacheTTL, func() ([]prowlarr.Result, error) {
		return pc.SearchEach(ctx, query, searchType, categories, indexerIDs, s.Prowlarr.SearchTimeout)
	})
	if hit {
		h.logger.Debug("stremio: prowlarr search cache hit",
			"query", query, "type", searchType, "results", len(results))
	}
	return results, err
}

// cachedIndexers returns the Prowlarr indexer list (with capabilities),
// refreshing at most once per indexerCacheTTL. Best-effort: a config
// change to the Prowlarr URL/key is picked up within the TTL window
// rather than instantly, which is an acceptable tradeoff against hitting
// Prowlarr on every stream request.
func (h *Handler) cachedIndexers(ctx context.Context, pc *prowlarr.Client) ([]prowlarr.IndexerInfo, error) {
	h.indexerCacheMu.Lock()
	if h.indexerCache != nil && time.Since(h.indexerCacheAt) < indexerCacheTTL {
		cached := h.indexerCache
		h.indexerCacheMu.Unlock()
		return cached, nil
	}
	h.indexerCacheMu.Unlock()

	indexers, err := pc.Indexers(ctx)
	if err != nil {
		return nil, err
	}

	h.indexerCacheMu.Lock()
	h.indexerCache = indexers
	h.indexerCacheAt = time.Now()
	h.indexerCacheMu.Unlock()
	return indexers, nil
}

// resolveIndexerIDs returns the configured indexer scope, or — when none is
// configured — the enabled torrent indexers from the cached list. Passing
// concrete ids to prowlarr.Client.SearchEach lets the per-indexer fan-out
// reuse this shared cache instead of re-enumerating Prowlarr on every
// request. Returns nil when the scope is unconfigured and the cache lookup
// fails, in which case SearchEach self-enumerates as a last resort.
func (h *Handler) resolveIndexerIDs(ctx context.Context, pc *prowlarr.Client, s Settings) []int {
	if len(s.Prowlarr.IndexerIDs) > 0 {
		return s.Prowlarr.IndexerIDs
	}
	indexers, err := h.cachedIndexers(ctx, pc)
	if err != nil {
		return nil
	}
	return enabledTorrentIDs(indexers)
}
