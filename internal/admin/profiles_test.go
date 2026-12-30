package admin

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kipsilabs/seedstrem/internal/config"
)

func TestConfigProfiles(t *testing.T) {
	e := newEnv(t)
	path := filepath.Join(t.TempDir(), "config.yaml")
	cfg := e.config.Get()
	cfg.Server.ExternalURL = "https://example.test/seed/"
	cfg.Prowlarr.APIKey = "private-key"
	cfg.Prowlarr.IndexerIDs = []int{9}
	cfg.Prowlarr.QuickTimeout = time.Second
	cfg.RSS.Enabled = true
	e.config = config.NewManager(cfg, path)
	e.h.config = e.config
	if w := e.do(t, http.MethodPut, "/config", "{}"); w.Code != 401 {
		t.Fatalf("unauthenticated PUT = %d", w.Code)
	}
	e.login(t)
	get := func() configDTO {
		t.Helper()
		w := e.do(t, http.MethodGet, "/config", "")
		var dto configDTO
		if err := json.Unmarshal(w.Body.Bytes(), &dto); err != nil || w.Code != 200 || strings.Contains(w.Body.String(), cfg.Prowlarr.APIKey) {
			t.Fatalf("GET config: %d, %v", w.Code, err)
		}
		return dto
	}
	put := func(payload any, status int) {
		t.Helper()
		body, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		w := e.do(t, http.MethodPut, "/config", string(body))
		if w.Code != status || strings.Contains(w.Body.String(), "restart_required") || strings.Contains(w.Body.String(), cfg.Prowlarr.APIKey) {
			t.Fatalf("PUT config: %d %s", w.Code, w.Body.String())
		}
	}
	dto := get()
	if dto.Addon.Profiles == nil || len(dto.Addon.Profiles) != 0 {
		t.Fatalf("expected [] for legacy config")
	}
	profiles := []config.AddonProfile{
		{ID: "es", Name: "Seedstrem ES", IndexerIDs: []int{1, 2}},
		{ID: "fr", Name: "Seedstrem FR", IndexerIDs: []int{3, 4}},
	}
	dto.Addon.Profiles = profiles
	put(dto, 200)
	if !reflect.DeepEqual(get().Addon.Profiles, profiles) {
		t.Fatal("profiles did not round-trip")
	}
	status := e.do(t, http.MethodGet, "/status", "")
	if !strings.Contains(status.Body.String(), `"manifest_url":"https://example.test/seed/stremio/fr/manifest.json"`) || !strings.Contains(status.Body.String(), `"manifest_url":"https://example.test/seed/stremio/manifest.json"`) {
		t.Fatalf("status: %s", status.Body.String())
	}
	dto.Addon.Profiles = slices.Clone(profiles)
	dto.Addon.Profiles[1].ID = "es"
	put(dto, 400)
	dto.Addon.Profiles[1].ID = "fr"
	dto.Addon.Profiles[1].IndexerIDs = nil
	put(dto, 400)
	dto.Addon.Profiles[1].IndexerIDs = []int{-1}
	put(dto, 400)

	// Simulate an older settings page saving an unrelated change.
	var legacy map[string]any
	res := e.do(t, http.MethodGet, "/config", "")
	if err := json.Unmarshal(res.Body.Bytes(), &legacy); err != nil {
		t.Fatal(err)
	}
	delete(legacy["addon"].(map[string]any), "profiles")
	legacy["filters"].(map[string]any)["min_seeders"] = 6
	put(legacy, 200)
	saved, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(saved.Addon.Profiles, profiles) || saved.Filters.MinSeeders != 6 ||
		saved.Server.AdminPassword != adminPassword || saved.Prowlarr.APIKey != cfg.Prowlarr.APIKey ||
		saved.Prowlarr.QuickTimeout != time.Second || !slices.Equal(saved.Prowlarr.IndexerIDs, []int{9}) || !saved.RSS.Enabled {
		t.Fatal("profiles, secrets or unrelated settings lost after reload")
	}
	dto = get()
	dto.Addon.Profiles = []config.AddonProfile{}
	put(dto, 200)
	saved, err = config.Load(path)
	if err != nil || len(saved.Addon.Profiles) != 0 || len(get().Addon.Profiles) != 0 {
		t.Fatalf("removing all profiles: %v", err)
	}
}
