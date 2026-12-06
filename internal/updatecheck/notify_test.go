package updatecheck

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/driverforge/cli/internal/background"
)

// manifestServing stands up a manifest endpoint returning version, records the
// User-Agent of each request, and points the package at it.
func manifestServing(t *testing.T, version string) (hits func() int, agents func() []string) {
	t.Helper()
	var mu sync.Mutex
	var uas []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		uas = append(uas, r.Header.Get("User-Agent"))
		mu.Unlock()
		w.Write([]byte(`{"version":"` + version + `"}`))
	}))
	t.Cleanup(srv.Close)
	t.Setenv("DRIVERFORGE_UPDATE_MANIFEST_URL", srv.URL)
	return func() int { mu.Lock(); defer mu.Unlock(); return len(uas) },
		func() []string { mu.Lock(); defer mu.Unlock(); return append([]string(nil), uas...) }
}

// clearOptOuts unsets every variable that suppresses the banner or the fetch, so
// a test starts from "would notify" — CI in particular is set in our own CI.
func clearOptOuts(t *testing.T) {
	t.Helper()
	for _, k := range []string{"NO_UPDATE_NOTIFIER", "DO_NOT_TRACK", "CI"} {
		t.Setenv(k, "")
	}
}

func seedCache(t *testing.T, latest string) {
	t.Helper()
	writeCache(cacheData{LatestVersion: latest, CheckedAt: time.Now()})
}

// The banner reads the cache a previous run wrote: it names both versions and
// the upgrade command, and makes no network call.
func TestNotifyPrintsNoticeFromCacheWithoutNetwork(t *testing.T) {
	clearOptOuts(t)
	t.Setenv("TERM", "xterm-256color")
	isolateCache(t)
	seedCache(t, "v1.5.0")
	hits, _ := manifestServing(t, "9.9.9")

	var buf bytes.Buffer
	Notify("1.4.0", &buf)

	out := buf.String()
	if !strings.Contains(out, "1.5.0") || !strings.Contains(out, "1.4.0") {
		t.Errorf("notice should name both versions, got %q", out)
	}
	if !strings.Contains(out, "Upgrade: driverforge upgrade") {
		t.Errorf("notice should point at `driverforge upgrade`, got %q", out)
	}
	const changeURL = "https://github.com/driverforge/cli/compare/v1.4.0...v1.5.0?diff=unified&w"
	if !strings.Contains(out, "\x1b]8;;"+changeURL+"\x1b\\What's new since 1.4.0") {
		t.Errorf("notice should link to changes between the two versions, got %q", out)
	}
	t.Setenv("TERM", "dumb")
	if plain := formatNotice("1.4.0", "v1.5.0"); !strings.Contains(plain, "What's new since 1.4.0: "+changeURL) {
		t.Errorf("notice should show the URL on a dumb terminal, got %q", plain)
	}
	if hits() != 0 {
		t.Errorf("Notify touched the network (%d hits)", hits())
	}
}

// With nothing cached yet (first run, or the fetch never succeeded) the banner
// stays silent rather than waiting for the network.
func TestNotifySilentWithEmptyCache(t *testing.T) {
	clearOptOuts(t)
	isolateCache(t)
	hits, _ := manifestServing(t, "1.5.0")

	var buf bytes.Buffer
	Notify("1.4.0", &buf)

	if buf.Len() != 0 || hits() != 0 {
		t.Errorf("empty cache: output %q, %d hits", buf.String(), hits())
	}
}

// Each banner opt-out suppresses the notice on its own.
func TestNotifyRespectsOptOuts(t *testing.T) {
	for _, envVar := range []string{"NO_UPDATE_NOTIFIER", "CI"} {
		t.Run(envVar, func(t *testing.T) {
			clearOptOuts(t)
			isolateCache(t)
			seedCache(t, "1.5.0")
			t.Setenv(envVar, "1")

			var buf bytes.Buffer
			Notify("1.4.0", &buf)

			if buf.Len() != 0 {
				t.Errorf("%s set but notice printed: %q", envVar, buf.String())
			}
		})
	}
}

// A non-release build has nothing meaningful to compare against.
func TestNotifySilentForNonReleaseBuild(t *testing.T) {
	for _, current := range []string{"dev", "", "1.4", "abc1234"} {
		t.Run("current="+current, func(t *testing.T) {
			clearOptOuts(t)
			isolateCache(t)
			seedCache(t, "1.5.0")

			var buf bytes.Buffer
			Notify(current, &buf)

			if buf.Len() != 0 {
				t.Errorf("non-release build %q printed a notice: %q", current, buf.String())
			}
		})
	}
}

// Writing to a pipe (or any redirected file) means the output is being consumed
// by something other than a human — the notice would corrupt it.
func TestNotifySilentWhenNotATerminal(t *testing.T) {
	clearOptOuts(t)
	isolateCache(t)
	seedCache(t, "1.5.0")

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()

	Notify("1.4.0", w)
	w.Close()

	var buf bytes.Buffer
	if _, err := buf.ReadFrom(r); err != nil {
		t.Fatal(err)
	}
	if buf.Len() != 0 {
		t.Errorf("notice written to a non-terminal file: %q", buf.String())
	}
}

// Same version, and an older "latest" than the running build: neither is an upgrade.
func TestNotifySilentWhenNotNewer(t *testing.T) {
	cases := []struct{ name, latest, current string }{
		{"same version", "1.4.0", "1.4.0"},
		{"latest is older", "1.3.0", "1.4.0"},
		{"pre-release of the same version", "1.4.0", "1.4.0-rc1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clearOptOuts(t)
			isolateCache(t)
			seedCache(t, tc.latest)

			var buf bytes.Buffer
			Notify(tc.current, &buf)

			if buf.Len() != 0 {
				t.Errorf("latest=%s current=%s printed a notice: %q", tc.latest, tc.current, buf.String())
			}
		})
	}
}

// StartBackground fetches on every call (no daily throttle: each command is a
// data point), sends the versioned User-Agent, and refreshes the cache the next
// run's banner reads.
func TestStartBackgroundRefreshesCacheWithUserAgent(t *testing.T) {
	clearOptOuts(t)
	isolateCache(t)
	seedCache(t, "1.4.1") // fresh cache: must still fetch
	hits, agents := manifestServing(t, "1.6.0")

	StartBackground(t.Context(), "1.4.0", false)
	StartBackground(t.Context(), "1.4.0", false)
	if !background.Wait(5 * time.Second) {
		t.Fatal("background fetch did not finish")
	}

	if hits() != 2 {
		t.Errorf("expected a fetch per call, got %d", hits())
	}
	for _, ua := range agents() {
		if !strings.HasPrefix(ua, "driverforge-cli/") || !strings.Contains(ua, "(") {
			t.Errorf("manifest request User-Agent = %q", ua)
		}
	}
	if c, _ := readCache(); c.LatestVersion != "1.6.0" {
		t.Errorf("cache = %q, want 1.6.0", c.LatestVersion)
	}
}

// The fetch is skipped under NO_UPDATE_NOTIFIER, for dev builds and when the caller
// passes --no-update-check — an opted-out user never sends the request.
func TestStartBackgroundSkips(t *testing.T) {
	cases := []struct {
		name     string
		env      string
		current  string
		disabled bool
	}{
		{"NO_UPDATE_NOTIFIER", "NO_UPDATE_NOTIFIER", "1.4.0", false},
		{"dev build", "", "dev", false},
		{"--no-update-check", "", "1.4.0", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clearOptOuts(t)
			isolateCache(t)
			hits, _ := manifestServing(t, "1.6.0")
			if tc.env != "" {
				t.Setenv(tc.env, "1")
			}

			StartBackground(t.Context(), tc.current, tc.disabled)
			background.Wait(time.Second)

			if hits() != 0 {
				t.Errorf("fetched despite %s (%d hits)", tc.name, hits())
			}
		})
	}
}

// CI and non-TTY runs still fetch — that is where much of the version signal
// comes from; only the banner is suppressed there.
func TestStartBackgroundRunsInCI(t *testing.T) {
	clearOptOuts(t)
	isolateCache(t)
	t.Setenv("CI", "1")
	hits, _ := manifestServing(t, "1.6.0")

	StartBackground(t.Context(), "1.4.0", false)
	background.Wait(5 * time.Second)

	if hits() != 1 {
		t.Errorf("CI run fetched %d times, want 1", hits())
	}
}

// A failed fetch keeps the last known version, so the banner still works.
func TestStartBackgroundFailureKeepsCachedVersion(t *testing.T) {
	clearOptOuts(t)
	isolateCache(t)
	seedCache(t, "2.0.0")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()
	t.Setenv("DRIVERFORGE_UPDATE_MANIFEST_URL", srv.URL)

	StartBackground(t.Context(), "1.4.0", false)
	background.Wait(5 * time.Second)

	if c, _ := readCache(); c.LatestVersion != "2.0.0" {
		t.Errorf("failed fetch clobbered the cache: %+v", c)
	}
}

// A manifest host that accepts the connection and never answers must not hold
// the process: exit waits the grace period at most, and the fetch itself is
// bounded by its own timeout.
func TestStartBackgroundHungServerDoesNotBlockExit(t *testing.T) {
	clearOptOuts(t)
	isolateCache(t)
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	defer srv.Close()
	defer close(release)
	t.Setenv("DRIVERFORGE_UPDATE_MANIFEST_URL", srv.URL)

	StartBackground(t.Context(), "1.4.0", false)

	start := time.Now()
	if background.Wait(background.Grace) {
		t.Fatal("Wait claimed a hung fetch finished")
	}
	if d := time.Since(start); d > 500*time.Millisecond {
		t.Fatalf("exit waited %v on a hung server, want about %v", d, background.Grace)
	}
	// Let the 2s fetch timeout expire so it doesn't leak into later tests.
	background.Wait(backgroundTimeout + time.Second)
}

// DO_NOT_TRACK governs telemetry, not the update check: the fetch still runs
// and the banner still prints.
func TestDoNotTrackDoesNotStopUpdateCheck(t *testing.T) {
	clearOptOuts(t)
	isolateCache(t)
	t.Setenv("DO_NOT_TRACK", "1")
	hits, _ := manifestServing(t, "1.6.0")

	StartBackground(t.Context(), "1.4.0", false)
	background.Wait(5 * time.Second)
	if hits() != 1 {
		t.Errorf("DO_NOT_TRACK stopped the update check (%d fetches)", hits())
	}

	var buf bytes.Buffer
	Notify("1.4.0", &buf)
	if !strings.Contains(buf.String(), "1.6.0") {
		t.Errorf("DO_NOT_TRACK suppressed the banner: %q", buf.String())
	}
}
