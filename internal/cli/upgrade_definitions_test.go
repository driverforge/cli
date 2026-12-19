package cli

import (
	"context"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/driverforge/cli/internal/definitions"
	"github.com/driverforge/cli/internal/driverforgeconfig"
)

func publishedDefinitions(t *testing.T, version string, err error) {
	t.Helper()
	previous := resolveDefinitions
	resolveDefinitions = func(context.Context, string, string) (definitions.Release, error) {
		return definitions.Release{Version: version, ReleasedAt: time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)}, err
	}
	t.Cleanup(func() { resolveDefinitions = previous })
}

func definitionsProject(t *testing.T, pin string) string {
	t.Helper()
	dir := writeBuildableProject(t)
	writeCompatibilityFixture(t, dir, "3.3.0", nil)
	cfg, err := driverforgeconfig.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	cfg.DefinitionsVersion = pin
	cfg.SDKVersion = "1.2.3"
	data, err := driverforgeconfig.Marshal(*cfg)
	if err != nil {
		t.Fatal(err)
	}
	writeTemplateFixture(t, dir, ".driverforge/config.json", string(data))
	previous := flagProjectDir
	flagProjectDir = dir
	t.Cleanup(func() { flagProjectDir = previous })
	return dir
}

func TestDefinitionsRowOffersTheLatestAndPinsIt(t *testing.T) {
	publishedDefinitions(t, "2026121501", nil)
	dir := definitionsProject(t, "2026120101")
	row := definitionsRow(context.Background(), io.Discard)
	if row.state != stateUpdate || row.current != "2026120101" || row.latest != "2026121501 (15 Dec 2026)" {
		t.Fatalf("row = %+v", row)
	}
	if row.detail != "covers every Control4 OS" {
		t.Errorf("detail = %q", row.detail)
	}
	changes, err := row.apply(context.Background(), upgradeApplyOptions{})
	if err != nil || len(changes.Files) != 1 || changes.Files[0] != ".driverforge/config.json" {
		t.Fatalf("apply = %v, %v", changes.Files, err)
	}
	cfg, err := driverforgeconfig.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	// Only the pin changes.
	if cfg.DefinitionsVersion != "2026121501" || cfg.SDKVersion != "1.2.3" || cfg.Org != "acme" {
		t.Errorf("config = %+v", cfg)
	}
	if again := definitionsRow(context.Background(), io.Discard); again.state != stateUpToDate {
		t.Errorf("after pinning: %+v", again)
	}
}

func TestDefinitionsRowOffersAPinToAnUnpinnedProject(t *testing.T) {
	publishedDefinitions(t, "2026121501", nil)
	definitionsProject(t, "")
	if row := definitionsRow(context.Background(), io.Discard); row.state != stateUpdate || row.current != "latest, unpinned" {
		t.Errorf("row = %+v", row)
	}
}

func TestDefinitionsRowWithNothingPublished(t *testing.T) {
	publishedDefinitions(t, "", definitions.ErrNotPublished{Platform: definitions.Control4})
	definitionsProject(t, "")
	if row := definitionsRow(context.Background(), io.Discard); row.state != stateNA || row.note != "none published yet" {
		t.Errorf("row = %+v", row)
	}
}

func TestInitKeepsAPinAndOtherwisePinsTheLatest(t *testing.T) {
	publishedDefinitions(t, "2026121501", nil)
	if got := initDefinitions(context.Background(), &driverforgeconfig.Config{DefinitionsVersion: "2026120101"}); got != "2026120101" {
		t.Errorf("kept pin = %q", got)
	}
	if got := initDefinitions(context.Background(), nil); got != "2026121501" {
		t.Errorf("new pin = %q", got)
	}
	publishedDefinitions(t, "", definitions.ErrNotPublished{Platform: definitions.Control4})
	if got := initDefinitions(context.Background(), nil); got != "" {
		t.Errorf("nothing published = %q", got)
	}
}

func TestAnInvalidPinIsAConfigError(t *testing.T) {
	dir := definitionsProject(t, "2026120101")
	raw, err := os.ReadFile(driverforgeconfig.Path(dir))
	if err != nil {
		t.Fatal(err)
	}
	writeTemplateFixture(t, dir, ".driverforge/config.json", strings.Replace(string(raw), "2026120101", "1.0.0", 1))
	if _, err := driverforgeconfig.Load(dir); err == nil || !strings.Contains(err.Error(), "definitionsVersion") {
		t.Errorf("err = %v", err)
	}
}
