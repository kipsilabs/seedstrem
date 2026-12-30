package stremio

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kipsilabs/seedstrem/internal/config"
	"github.com/kipsilabs/seedstrem/internal/downloader/fake"
	"github.com/kipsilabs/seedstrem/internal/meta"
	"github.com/kipsilabs/seedstrem/internal/metainfo"
	"github.com/kipsilabs/seedstrem/internal/store"
)

func profileSettings(h *harness) Settings {
	s := h.handler.settings()
	s.Prowlarr.IndexerIDs = []int{5}
	s.Addon.Profiles = []config.AddonProfile{
		{ID: "es", Name: "Seedstrem ES", IndexerIDs: []int{1, 2}},
		{ID: "fr", Name: "Seedstrem FR", IndexerIDs: []int{3, 4}},
	}
	return s
}

// Indexers 1–5 serve movies. Only #1 supports series ID searches.
func profileProwlarr(t *testing.T, search http.HandlerFunc) string {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/indexer", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[
  {"id":1,"name":"Renamed","enable":true,"capabilities":{"movieSearchParams":["ImdbId"],"tvSearchParams":["ImdbId"]}},
  {"id":2,"name":"ES2","enable":true,"capabilities":{"movieSearchParams":["ImdbId"]}},
  {"id":3,"name":"FR3","enable":true,"capabilities":{"movieSearchParams":["ImdbId"]}},
  {"id":4,"name":"FR4","enable":true,"capabilities":{"movieSearchParams":["ImdbId"]}},
  {"id":5,"name":"Global","enable":true,"capabilities":{"movieSearchParams":["ImdbId"]}},
  {"id":6,"name":"Disabled","enable":false}]`)
	})
	mux.HandleFunc("/api/v1/search", search)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv.URL
}

func profileStreams(t *testing.T, h *harness, path string) []streamItem {
	t.Helper()
	resp, err := http.Get(h.server.URL + "/stremio/" + path)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || resp.Header.Get("Access-Control-Allow-Origin") != "*" || resp.Header.Get("Content-Type") != "application/json" {
		t.Fatalf("%s: %s %v", path, resp.Status, resp.Header)
	}
	var body streamResponse
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	return body.Streams
}

func streamTitles(items []streamItem) []string {
	var titles []string
	for _, item := range items {
		title, _, _ := strings.Cut(item.Description, "\n")
		titles = append(titles, title)
	}
	return titles
}

func TestProfileOwnedBeforeSearch(t *testing.T) {
	for _, tc := range []struct {
		name     string
		owned    []int
		es, fr   []string
		searches []int
	}{
		{"ES owned", []int{1}, []string{"owned1"}, []string{"hit3", "hit4"}, []int{3, 4}},
		{"FR owned", []int{3}, []string{"hit1", "hit2"}, []string{"owned3"}, []int{1, 2}},
		{"both owned", []int{1, 3}, []string{"owned1"}, []string{"owned3"}, nil},
		{"neither", nil, []string{"hit1", "hit2"}, []string{"hit3", "hit4"}, []int{1, 2, 3, 4}},
		{"legacy name only", []int{0}, []string{"hit1", "hit2"}, []string{"hit3", "hit4"}, []int{1, 2, 3, 4}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			s := profileSettings(h)
			var mu sync.Mutex
			var searched []int
			s.Prowlarr.URL = profileProwlarr(t, func(w http.ResponseWriter, r *http.Request) {
				q := r.URL.Query()
				id, err := strconv.Atoi(q.Get("indexerIds"))
				if err != nil || len(q["indexerIds"]) != 1 || q.Get("query") != "{ImdbId:tt1375666}" {
					t.Errorf("unexpected search %v", q)
				}
				mu.Lock()
				searched = append(searched, id)
				mu.Unlock()
				fmt.Fprintf(w, `[{"title":"hit%d","indexerId":%d,"indexer":"tracker%d","infoHash":"%040x","seeders":%d}]`, id, id, id, id, 10-id)
			})
			h.handler.settings = func() Settings { return s }
			for _, id := range tc.owned {
				hash := fmt.Sprintf("%040x", 100+id)
				err := h.db.InsertTorrent(t.Context(), store.Torrent{
					ID: hash, Hash: hash, Magnet: "magnet:?xt=urn:btih:" + hash, Name: fmt.Sprintf("owned%d", id),
					ContentSource: "tt", ContentRef: "tt1375666", Indexer: "FR3", IndexerID: id,
				})
				if err != nil {
					t.Fatal(err)
				}
			}
			for _, p := range []struct {
				id   string
				want []string
			}{{"es", tc.es}, {"fr", tc.fr}} {
				got := profileStreams(t, h, p.id+"/stream/movie/tt1375666.json?indexerIds=5&profile=other")
				if !slices.Equal(streamTitles(got), p.want) {
					t.Errorf("%s streams = %v, want %v", p.id, streamTitles(got), p.want)
				}
			}
			mu.Lock()
			defer mu.Unlock()
			slices.Sort(searched)
			if !slices.Equal(searched, tc.searches) {
				t.Errorf("searched %v, want %v", searched, tc.searches)
			}
		})
	}
}

func TestProfileManifestsAndLiveEdits(t *testing.T) {
	h := newHarness(t)
	s := profileSettings(h)
	s.Prowlarr.SearchCacheTTL = time.Hour
	var hits atomic.Int32
	s.Prowlarr.URL = profileProwlarr(t, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		id, _ := strconv.Atoi(r.URL.Query().Get("indexerIds"))
		fmt.Fprintf(w, `[{"title":"hit%d","infoHash":"%040x","seeders":%d}]`, id, id, 10-id)
	})
	cfg := config.Default()
	cfg.Addon = s.Addon
	manager := config.NewManager(cfg, t.TempDir()+"/config.yaml")
	h.handler.settings = func() Settings { copy := s; copy.Addon = manager.Get().Addon; return copy }
	manifest := func(prefix string) Manifest {
		t.Helper()
		resp, err := http.Get(h.server.URL + "/stremio/" + prefix + "manifest.json")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var m Manifest
		if err = json.NewDecoder(resp.Body).Decode(&m); err != nil || resp.Header.Get("Content-Type") != "application/json" || resp.Header.Get("Access-Control-Allow-Origin") != "*" {
			t.Fatalf("manifest %s: %v %v", prefix, err, resp.Header)
		}
		return m
	}
	orig, es, fr := manifest(""), manifest("es/"), manifest("fr/")
	if orig.ID != "com.seedstrem.stremio" || es.ID != orig.ID+".es" || fr.ID != orig.ID+".fr" || es.Name != "Seedstrem ES" || fr.Name != "Seedstrem FR" || !slices.Equal(es.Types, orig.Types) {
		t.Fatalf("identities: %+v %+v %+v", orig, es, fr)
	}
	const path = "stream/movie/tt1375666.json"
	before := profileStreams(t, h, "es/"+path)
	if !slices.Equal(streamTitles(before), []string{"hit1", "hit2"}) || !slices.Equal(streamTitles(profileStreams(t, h, "es/"+path)), streamTitles(before)) || hits.Load() != 2 {
		t.Fatal("expected a warm ES cache")
	}
	cfg.Addon.Profiles = slices.Clone(cfg.Addon.Profiles)
	cfg.Addon.Profiles[0].Name = "Renamed"
	cfg.Addon.Profiles[0].IndexerIDs = []int{3, 4}
	if err := manager.Update(cfg); err != nil {
		t.Fatal(err)
	}
	if m := manifest("es/"); m.ID != es.ID || m.Name != "Renamed" {
		t.Fatalf("renamed manifest = %+v", m)
	}
	for _, prefix := range []string{"es/", "fr/"} {
		if got := streamTitles(profileStreams(t, h, prefix+path)); !slices.Equal(got, []string{"hit3", "hit4"}) {
			t.Fatalf("changed scope: %v", got)
		}
	}
	if hits.Load() != 4 {
		t.Fatalf("equal scopes did not share the cache: %d", hits.Load())
	}
	if resp, err := http.Get(before[0].URL); err != nil {
		t.Fatal(err)
	} else {
		resp.Body.Close()
		if resp.StatusCode != 403 {
			t.Errorf("play outside edited profile: %s", resp.Status)
		}
	}
	cfg.Addon.Profiles = cfg.Addon.Profiles[1:]
	if err := manager.Update(cfg); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{h.server.URL + "/stremio/es/manifest.json", h.server.URL + "/stremio/es/" + path, before[0].URL, h.server.URL + "/stremio/unknown/" + path} {
		resp, err := http.Get(target)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 404 {
			t.Errorf("%s returned %s", target, resp.Status)
		}
	}
	if got := streamTitles(profileStreams(t, h, path)); !slices.Equal(got, []string{"hit5"}) || manifest("fr/").ID != fr.ID {
		t.Fatalf("remaining scopes changed: %v", got)
	}
}

func TestPlayLinksIndependentOfProwlarrKey(t *testing.T) {
	for _, tc := range []struct {
		prefix string
		cold   bool
	}{{"", false}, {"es/", false}, {"es/", true}} {
		t.Run(fmt.Sprintf("%splay/cold=%t", tc.prefix, tc.cold), func(t *testing.T) {
			h := newHarness(t)
			s := profileSettings(h)
			s.Prowlarr.IndexerIDs = []int{1}
			var hits atomic.Int32
			s.Prowlarr.URL = profileProwlarr(t, func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				if r.URL.Query().Get("indexerIds") == "1" {
					fmt.Fprintf(w, `[{"title":"ES","indexer":"idx1","magnetUrl":"%s","seeders":5}]`, testMagnet())
				} else {
					fmt.Fprint(w, "[]")
				}
			})
			h.handler.settings = func() Settings { return s }
			link := profileStreams(t, h, tc.prefix+"stream/movie/tt1375666.json")[0].URL
			hits.Store(0)
			if strings.Contains(link, "sig=") || !strings.Contains(link, "ixid=1") {
				t.Error("expected a plain play link with indexer ID 1")
			}
			// A new handler simulates a restart between browsing and playback.
			s.Prowlarr.APIKey = "second"
			handler := h.handler
			if tc.cold {
				handler = New(handler.svc, meta.New(h.cinemeta.URL, ""), handler.settings, "test", nil)
			}
			req := httptest.NewRequest(http.MethodGet, link, nil)
			w := httptest.NewRecorder()
			http.StripPrefix("/stremio", handler.Router()).ServeHTTP(w, req)
			if w.Code != http.StatusFound {
				t.Fatalf("play after key change: %d", w.Code)
			}
			if (!tc.cold && hits.Load() != 0) || (tc.cold && hits.Load() != 1) {
				t.Fatalf("unexpected searches at play: %d", hits.Load())
			}
			stored, err := h.db.TorrentByHash(t.Context(), testHash)
			if err != nil || stored.IndexerID != 1 || stored.Indexer != "idx1" {
				t.Fatalf("source = %s #%d, %v", stored.Indexer, stored.IndexerID, err)
			}
		})
	}
}

func TestProfileSharedHashPlayback(t *testing.T) {
	h := newHarness(t)
	s := profileSettings(h)
	s.ExternalURL = h.server.URL + "/"
	s.Prowlarr.SearchCacheTTL = time.Hour
	raw := func(id string) string { return "d8:announce16:https://t" + id + ".test/4:infod4:name4:testee" }
	hash, _, _, err := metainfo.FromTorrent([]byte(raw("1")))
	if err != nil {
		t.Fatal(err)
	}
	files := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, raw(r.URL.Path[1:])) }))
	t.Cleanup(files.Close)
	s.Prowlarr.URL = profileProwlarr(t, func(w http.ResponseWriter, r *http.Request) {
		id := r.URL.Query().Get("indexerIds")
		if id != "1" && id != "3" {
			fmt.Fprint(w, "[]")
			return
		}
		// No indexerId in these releases. The single-indexer request supplies it.
		fmt.Fprintf(w, `[{"title":"hit%s","indexer":"tracker%s","downloadUrl":"%s/%s","seeders":5}]`, id, id, files.URL, id)
	})
	h.handler.settings = func() Settings { return s }
	h.fakeDC.Put(&fake.Torrent{Hash: hash, Progress: 1, Files: []fake.File{{Name: "movie.mkv", Size: 100}}})
	get := func(profile string) streamItem {
		t.Helper()
		items := profileStreams(t, h, profile+"/stream/movie/tt1375666.json")
		if len(items) != 1 {
			t.Fatalf("%s got %v", profile, items)
		}
		return items[0]
	}
	play := func(target string, status int) string {
		t.Helper()
		client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		res, err := client.Get(target)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != status {
			t.Fatalf("play = %s want %d", res.Status, status)
		}
		return res.Header.Get("Location")
	}
	es, fr := get("es"), get("fr")
	if !strings.HasPrefix(es.URL, h.server.URL+"/stremio/es/play/"+hash+"?") {
		t.Fatalf("play URL = %q", es.URL)
	}
	play(strings.Replace(es.URL, "ixid=1", "ixid=2", 1), 403)
	// FR browsed last. ES must still get its own passkeyed .torrent.
	target := play(es.URL, 302)
	if !strings.HasPrefix(target, h.server.URL+"/dl/") {
		t.Fatal(target)
	}
	if got := get("es"); !strings.Contains(got.Description, "downloaded") || play(got.URL, 302) != target {
		t.Fatalf("owned ES: %+v", got)
	}
	got := get("fr")
	if got.URL != fr.URL || !strings.HasPrefix(got.Description, "hit3\n") || strings.Contains(got.Description, "ready") || !strings.Contains(got.Name, "tracker3") {
		t.Fatalf("wrong FR metadata: %+v", got)
	}
	if play(got.URL, 302) != target {
		t.Fatal("shared hash created a second link")
	}
	stored, err := h.db.TorrentByHash(t.Context(), hash)
	if err != nil || stored.IndexerID != 1 || stored.Indexer != "tracker1" || !strings.Contains(stored.Magnet, "t1.test") {
		t.Fatalf("first source lost: %+v %v", stored, err)
	}
	if saved, err := h.db.TorrentFile(t.Context(), hash); err != nil || string(saved) != raw("1") {
		t.Fatalf("wrong torrent file: %q, %v", saved, err)
	}
	if calls := strings.Join(h.fakeDC.Calls(), "\n"); strings.Count(calls, "add ") != 1 {
		t.Fatalf("expected one add: %s", calls)
	}
}

func TestProfileRSSHashMatch(t *testing.T) {
	h := newHarness(t)
	s := profileSettings(h)
	s.Addon.Profiles = append(s.Addon.Profiles, config.AddonProfile{ID: "overlap", Name: "Shared", IndexerIDs: []int{1}})
	s.Prowlarr.URL = profileProwlarr(t, func(w http.ResponseWriter, r *http.Request) {
		id := r.URL.Query().Get("indexerIds")
		if id == "1" || id == "3" {
			fmt.Fprintf(w, `[{"title":"hit%s","infoHash":"%s","seeders":5}]`, id, testHash)
		} else {
			fmt.Fprint(w, "[]")
		}
	})
	h.handler.settings = func() Settings { return s }
	if err := h.db.InsertTorrent(t.Context(), store.Torrent{ID: "rss", Name: "RSS download", Hash: testHash, Magnet: testMagnet(), IndexerID: 1}); err != nil {
		t.Fatal(err)
	}
	h.fakeDC.Update(testHash, func(tor *fake.Torrent) { tor.Progress = 0.5 })
	for _, prefix := range []string{"es/", "overlap/"} {
		got := profileStreams(t, h, prefix+"stream/movie/tt1375666.json")
		if len(got) != 1 || !strings.Contains(got[0].Description, "RSS download") || !strings.Contains(got[0].Description, "50%") {
			t.Fatalf("%s: %+v", prefix, got)
		}
	}
	got := profileStreams(t, h, "fr/stream/movie/tt1375666.json")
	if len(got) != 1 || streamTitles(got)[0] != "hit3" || strings.Contains(got[0].Description, "50%") {
		t.Fatalf("FR inherited another tracker's metadata or progress: %+v", got)
	}
}

func TestProfileConcurrentProgressiveSearch(t *testing.T) {
	h := newHarness(t)
	s := profileSettings(h)
	s.Prowlarr.QuickTimeout = 300 * time.Millisecond
	s.Prowlarr.SearchCacheTTL = time.Minute
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	var hits atomic.Int32
	s.Prowlarr.URL = profileProwlarr(t, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		id, _ := strconv.Atoi(r.URL.Query().Get("indexerIds"))
		if id%2 == 0 {
			<-release
		}
		// A conflicting, higher-ranked result must never reach even the
		// progressive response. The expected hit omits its numeric ID.
		fmt.Fprintf(w, `[{"title":"hit%d","infoHash":"%040x","seeders":%d},{"title":"wrong","indexerId":5,"infoHash":"%040x","seeders":99}]`, id, id, 10-id, id)
	})
	h.handler.settings = func() Settings { return s }
	check := func(t *testing.T, profile string, want ...string) {
		t.Helper()
		got := streamTitles(profileStreams(t, h, profile+"/stream/movie/tt1375666.json"))
		if !slices.Equal(got, want) {
			t.Fatalf("%s: got %v want %v", profile, got, want)
		}
	}
	t.Run("concurrent", func(t *testing.T) {
		for _, profile := range []string{"es", "fr", "es", "fr"} {
			t.Run(profile, func(t *testing.T) {
				t.Parallel()
				if profile == "es" {
					check(t, profile, "hit1")
				} else {
					check(t, profile, "hit3")
				}
			})
		}
	})
	unblock()
	h.handler.flightsMu.Lock()
	pending := make([]*discoveryFlight, 0, len(h.handler.flights))
	for _, f := range h.handler.flights {
		pending = append(pending, f)
	}
	h.handler.flightsMu.Unlock()
	for _, f := range pending {
		select {
		case <-f.done:
		case <-time.After(3 * time.Second):
			t.Fatal("flight did not finish")
		}
	}
	check(t, "es", "hit1", "hit2")
	check(t, "fr", "hit3", "hit4")
	if hits.Load() != 4 || !slices.Equal(s.Prowlarr.IndexerIDs, []int{5}) {
		t.Fatalf("scope leaked or cache missed, hits=%d", hits.Load())
	}
}

type profileMeta struct{ metadataResolver }

func (profileMeta) AnimeTitle(context.Context, string, string) (string, error) { return "Anime", nil }
func (profileMeta) Meta(context.Context, string, string) (meta.Info, error) {
	return meta.Info{Name: "Show"}, nil
}

func TestProfileSearchBranches(t *testing.T) {
	h := newHarness(t)
	h.handler.meta = profileMeta{h.handler.meta}
	s := profileSettings(h)
	s.Addon.EnableAnime = true
	s.ExternalURL = "https://example.test/seed/"
	s.Addon.Profiles = append(s.Addon.Profiles, config.AddonProfile{ID: "gone", Name: "Stale", IndexerIDs: []int{6, 99}})
	var mu sync.Mutex
	var got []string
	s.Prowlarr.URL = profileProwlarr(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		mu.Lock()
		defer mu.Unlock()
		got = append(got, q.Get("indexerIds")+" "+q.Get("query"))
		fmt.Fprintf(w, `[{"title":"Show S01","infoHash":"%040x","seeders":5}]`, len(got))
	})
	h.handler.settings = func() Settings { return s }
	if results := profileStreams(t, h, "gone/stream/movie/tt1375666.json"); len(results) > 0 {
		t.Fatal("stale profile widened")
	}
	items := profileStreams(t, h, "es/stream/series/tt1375666%3A1%3A2.json")
	if len(items) != 4 {
		t.Fatalf("episode + pack: %+v", items)
	}
	for _, item := range items {
		u, err := url.Parse(item.URL)
		if err != nil || !strings.HasPrefix(item.URL, s.ExternalURL+"stremio/es/play/") || u.Query().Get("s") != "1" || u.Query().Get("e") != "2" {
			t.Fatalf("bad episode link: %s", item.URL)
		}
	}
	if items := profileStreams(t, h, "fr/stream/anime/kitsu%3A12%3A5.json"); len(items) != 2 {
		t.Fatalf("anime: %+v", items)
	}
	mu.Lock()
	defer mu.Unlock()
	slices.Sort(got)
	want := []string{"1 {ImdbId:tt1375666}{Season:01}", "1 {ImdbId:tt1375666}{Season:01}{Episode:02}", "2 Show S01", "2 Show S01E02", "3 Anime 05", "4 Anime 05"}
	if !slices.Equal(got, want) {
		t.Fatalf("searches: %v, want %v", got, want)
	}
}

// Global searches can fall back to explicitly configured IDs missing from
// the capability list. Even a warm result there must not bypass the profile's
// enabled-indexer check.
func TestProfileStaleSelectionWithWarmGlobalCache(t *testing.T) {
	h := newHarness(t)
	s := profileSettings(h)
	s.Prowlarr.IndexerIDs = []int{99}
	s.Addon.Profiles[0].IndexerIDs = []int{99}
	s.Prowlarr.SearchCacheTTL = time.Hour
	var hits atomic.Int32
	s.Prowlarr.URL = profileProwlarr(t, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		fmt.Fprintf(w, `[{"title":"global","infoHash":"%s","seeders":5}]`, testHash)
	})
	h.handler.settings = func() Settings { return s }
	const path = "stream/movie/tt1375666.json"
	if got := profileStreams(t, h, path); len(got) != 1 {
		t.Fatalf("global fallback changed: %v", got)
	}
	if got := profileStreams(t, h, "es/"+path); len(got) != 0 || hits.Load() != 1 {
		t.Fatalf("stale profile got %v after %d searches", got, hits.Load())
	}
}
