package proxyrules

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/driverforge/cli/internal/driverforgeapi"
)

func lockRules() Rules {
	return Rules{
		Format: Format, Proxy: "lock", Title: "Lock",
		Commands: []Message{
			{Name: "LOCK", Required: true, URL: "https://docs.example/#lock"},
			{Name: "UNLOCK", Required: true},
			{Name: "SET_VOLUME"},
		},
		Notifications: []Message{
			{Name: "LOCK_STATUS_CHANGED", Aliases: []string{"LOCK_STAUS_CHANGED"}, URL: "https://docs.example/#status", Params: []Param{
				{Name: "LOCK STATUS", Required: true}, {Name: "MANUAL"},
			}},
			{Name: "SETTINGS"},
		},
	}
}

func codes(findings []Finding) []string {
	var got []string
	for _, f := range findings {
		got = append(got, f.Code+":"+f.Name)
	}
	return got
}

func TestCheck(t *testing.T) {
	driver := Driver{
		Handles: func(name string) bool { return name == "LOCK" },
		Sends: []Send{
			{File: "driver.lua", Line: 3, Name: "LOCK_STATUS_CHANGED", Params: []string{"lock_status", "MANUAL"}, ParamsKnown: true},
			{File: "driver.lua", Line: 4, Name: "LOCK_STAUS_CHANGED", Params: []string{"MANUAL", "COLOUR"}, ParamsKnown: true},
			{File: "driver.lua", Line: 5, Name: "LOCK_STATUS_CHANGED", ParamsKnown: false},
			{File: "driver.lua", Line: 6, Name: "SETTINGS", Params: []string{"ANYTHING"}, ParamsKnown: true},
			{File: "driver.lua", Line: 7, Name: "JAMMED", ParamsKnown: true},
		},
	}
	findings, coverage := Check([]Rules{lockRules()}, driver)
	want := []string{
		CodeCommandUnhandled + ":UNLOCK",
		CodeParamMissing + ":LOCK_STAUS_CHANGED",
		CodeParamUndocumented + ":LOCK_STAUS_CHANGED",
		CodeNotificationUndocumented + ":JAMMED",
	}
	if got := codes(findings); !slices.Equal(got, want) {
		t.Fatalf("findings = %v, want %v", got, want)
	}
	if !findings[0].Issue || !findings[1].Issue || findings[2].Issue || findings[3].Issue {
		t.Errorf("severity = %+v", findings)
	}
	if findings[1].URL != "https://docs.example/#status" || findings[1].Line != 4 {
		t.Errorf("location = %+v", findings[1])
	}
	if c := coverage[0]; c.Commands != 3 || c.Handled != 1 || !slices.Equal(c.Unhandled, []string{"UNLOCK", "SET_VOLUME"}) {
		t.Errorf("coverage = %+v", c)
	}
}

type fakeFetcher struct {
	calls    int
	response driverforgeapi.ProxyValidationRules
	err      error
}

func (f *fakeFetcher) ProxyValidationRules(context.Context, string, []string, []string) (driverforgeapi.ProxyValidationRules, error) {
	f.calls++
	return f.response, f.err
}

func TestLoadCachesBriefly(t *testing.T) {
	dir := t.TempDir()
	cacheDir = func() string { return dir }
	clock := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	now = func() time.Time { return clock }
	t.Cleanup(func() { now = time.Now })

	raw, _ := json.Marshal(lockRules())
	fetcher := &fakeFetcher{response: driverforgeapi.ProxyValidationRules{
		Format: Format, MaxAgeSeconds: 3600, Rules: []json.RawMessage{raw}, UnknownProxies: []string{"media_service"},
	}}
	load := func() Result {
		t.Helper()
		result, err := Load(context.Background(), fetcher, "CONTROL4", []string{"media_service", "lock"}, []string{"3.3.0"})
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	first := load()
	if first.Cached || len(first.Rules) != 1 || first.Rules[0].Proxy != "lock" || !slices.Equal(first.Unknown, []string{"media_service"}) {
		t.Fatalf("first = %+v", first)
	}
	// The same proxies in another order, offline: served from the cache.
	fetcher.err = errors.New("offline")
	if _, err := Load(context.Background(), fetcher, "CONTROL4", []string{"lock", "media_service"}, []string{"3.3.0"}); err != nil || fetcher.calls != 1 {
		t.Fatalf("cached load: err %v, calls %d", err, fetcher.calls)
	}
	clock = clock.Add(time.Hour)
	if _, err := Load(context.Background(), fetcher, "CONTROL4", []string{"lock", "media_service"}, []string{"3.3.0"}); err == nil || fetcher.calls != 2 {
		t.Fatalf("expired cache: err %v, calls %d", err, fetcher.calls)
	}
}

func TestLoadRejectsNewerFormat(t *testing.T) {
	cacheDir = func() string { return "" }
	fetcher := &fakeFetcher{response: driverforgeapi.ProxyValidationRules{Format: Format + 1}}
	_, err := Load(context.Background(), fetcher, "CONTROL4", []string{"lock"}, nil)
	var unsupported ErrUnsupportedFormat
	if !errors.As(err, &unsupported) {
		t.Fatalf("err = %v", err)
	}
}
