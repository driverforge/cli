package definitions

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/driverforge/cli/internal/releaseverify"
)

const document = `{"format":1,"platform":"control4",
"proxies":[{"proxy":"lock","aliases":["lock_v2"],"title":"Lock","source":{"url":"https://docs.example/lock","revision":"abc"},
  "commands":[{"name":"LOCK","url":"https://docs.example/lock#lock","params":[],"required":true}],"notifications":[]}],
"api":{"source":"https://docs.example/api","revision":"def","versions":{"C4:GetUptime":"2.10.0"},"no_stated_version":[]}}`

// store is a stub release store publishing definitions versions.
type store struct {
	mux      *http.ServeMux
	server   *httptest.Server
	sign     func([]byte) []byte
	requests atomic.Int32
}

func newStore(t *testing.T) *store {
	t.Helper()
	s := &store{mux: http.NewServeMux()}
	sign, restore := releaseverify.SigningFixtureForTesting("test-key")
	t.Cleanup(restore)
	s.sign = sign
	s.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.requests.Add(1)
		s.mux.ServeHTTP(w, r)
	}))
	t.Cleanup(s.server.Close)
	t.Setenv("DRIVERFORGE_RELEASES_BASE_URL", s.server.URL)
	dir := t.TempDir()
	cacheRoot = func() string { return dir }
	t.Cleanup(func() { cacheRoot = func() string { return "" } })
	return s
}

// publish serves version, and as latest when latest is set.
func (s *store) publish(t *testing.T, version, body string, format int, latest bool) {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	f, _ := zw.Create("definitions.json")
	_, _ = f.Write([]byte(body))
	_ = zw.Close()
	sum := sha256.Sum256(buf.Bytes())
	zipPath := "/control4-definitions/" + version + "/control4-definitions-" + version + ".zip"
	s.mux.HandleFunc(zipPath, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(buf.Bytes()) })
	manifest, _ := json.Marshal(map[string]any{
		"version": version, "platform": "control4", "format": format, "releasedAt": "2026-12-16T00:00:00Z",
		"artifacts": []map[string]any{{"name": "x.zip", "url": s.server.URL + zipPath, "sha256": hex.EncodeToString(sum[:])}},
	})
	releaseverify.ServeSignedManifestForTesting(s.mux, "/control4-definitions/"+version+"/manifest.json", manifest, s.sign)
	if latest {
		releaseverify.ServeSignedManifestForTesting(s.mux, "/control4-definitions/latest/manifest.json", manifest, s.sign)
	}
}

func TestLoadPinnedDownloadsOnceThenNeedsNoNetwork(t *testing.T) {
	s := newStore(t)
	s.publish(t, "2026121601", document, 1, false)
	loaded, err := Load(context.Background(), Control4, "2026121601")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Version != "2026121601" || loaded.API.Since("C4:GetUptime") != "2.10.0" {
		t.Fatalf("loaded = %+v", loaded)
	}
	before := s.requests.Load()
	s.server.Close()
	if _, err := Load(context.Background(), Control4, "2026121601"); err != nil {
		t.Fatalf("cached pin needed the network: %v", err)
	}
	if s.requests.Load() != before {
		t.Errorf("requests after caching = %d, want %d", s.requests.Load(), before)
	}
}

func TestLoadLatestRemembersItsVersionForAnHour(t *testing.T) {
	s := newStore(t)
	s.publish(t, "2026121601", document, 1, true)
	clock := time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC)
	now = func() time.Time { return clock }
	t.Cleanup(func() { now = time.Now })

	if loaded, err := Load(context.Background(), Control4, ""); err != nil || loaded.Version != "2026121601" {
		t.Fatalf("latest = %+v, %v", loaded, err)
	}
	before := s.requests.Load()
	if _, err := Load(context.Background(), Control4, ""); err != nil || s.requests.Load() != before {
		t.Fatalf("a second load asked again: %v, requests %d → %d", err, before, s.requests.Load())
	}
	// An hour on and offline: the newest cached version stands in.
	clock = clock.Add(time.Hour)
	s.server.Close()
	loaded, err := Load(context.Background(), Control4, "")
	if err != nil || !loaded.Stale || loaded.Version != "2026121601" {
		t.Fatalf("offline latest = %+v, %v", loaded, err)
	}
}

func TestLoadReportsWhatIsntPublished(t *testing.T) {
	newStore(t)
	var notPublished ErrNotPublished
	if _, err := Load(context.Background(), Control4, ""); !errors.As(err, &notPublished) || notPublished.Version != "" {
		t.Errorf("latest err = %v", err)
	}
	if _, err := Load(context.Background(), Control4, "2026121609"); !errors.As(err, &notPublished) || notPublished.Version != "2026121609" {
		t.Errorf("pinned err = %v", err)
	}
	var invalid ErrInvalidVersion
	if _, err := Load(context.Background(), Control4, "1.0.0"); !errors.As(err, &invalid) {
		t.Errorf("invalid pin err = %v", err)
	}
}

func TestLoadRefusesANewerFormat(t *testing.T) {
	s := newStore(t)
	s.publish(t, "2026121601", document, Format+1, false)
	var unsupported ErrUnsupportedFormat
	if _, err := Load(context.Background(), Control4, "2026121601"); !errors.As(err, &unsupported) {
		t.Errorf("err = %v", err)
	}
}

func TestLoadRefusesATamperedRelease(t *testing.T) {
	s := newStore(t)
	s.publish(t, "2026121601", document, 1, false)
	// The signed manifest, but a different zip.
	published := s.mux
	s.mux = http.NewServeMux()
	s.mux.HandleFunc("/control4-definitions/2026121601/control4-definitions-2026121601.zip",
		func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("not the zip")) })
	s.mux.Handle("/", published)
	if _, err := Load(context.Background(), Control4, "2026121601"); err == nil {
		t.Fatal("a release that doesn't match its manifest loaded")
	}
}

func TestRulesFindsProxiesByNameOrAlias(t *testing.T) {
	d, err := decode([]byte(document), Control4)
	if err != nil {
		t.Fatal(err)
	}
	found, unknown := d.Rules([]string{"lock_v2", "relay"})
	if len(found) != 1 || found[0].Proxy != "lock_v2" || len(unknown) != 1 || unknown[0] != "relay" {
		t.Errorf("found %+v, unknown %v", found, unknown)
	}
}
