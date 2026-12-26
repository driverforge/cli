package c4z

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestConfigReferencesListsEachMockPlaceholderOnce(t *testing.T) {
	src := []byte(`return { api = "http://${mock.tv.host}:8080", ws = "ws://${mock.tv.host}:9000",
  cloud = "${mock.cloud_api.host}", other = "${env.HOME}", bad = "${mock.tv.port}" }`)
	if got, want := ConfigReferences(src), []string{"mock.tv.host", "mock.cloud_api.host"}; !reflect.DeepEqual(got, want) {
		t.Errorf("refs = %v, want %v", got, want)
	}
}

func TestBuildFillsConfigPlaceholders(t *testing.T) {
	_, srcDir, distDir := writeTestProject(t, false)
	override := "return { api = 'http://${mock.tv.host}:8080', raw = '${other}' }\n"
	if err := os.WriteFile(filepath.Join(srcDir, "config.mock.lua"), []byte(override), 0o644); err != nil {
		t.Fatal(err)
	}

	_, err := Build(context.Background(), Options{Configuration: "mock", SrcDir: srcDir, DistDir: distDir})
	var missing *ConfigValueMissingError
	if !errors.As(err, &missing) || missing.Name != "mock.tv.host" || missing.Configuration != "mock" {
		t.Fatalf("err = %v, want a missing mock.tv.host", err)
	}

	res, err := Build(context.Background(), Options{Configuration: "mock", SrcDir: srcDir, DistDir: distDir,
		ConfigValues: map[string]string{"mock.tv.host": "192.168.1.50"}})
	if err != nil {
		t.Fatal(err)
	}
	lua := string(readZip(t, res.C4zPath)["driver.lua"])
	if !strings.Contains(lua, "api = 'http://192.168.1.50:8080', raw = '${other}'") {
		t.Errorf("placeholder not filled:\n%s", lua)
	}
	src, _ := os.ReadFile(filepath.Join(srcDir, "config.mock.lua"))
	if string(src) != override {
		t.Error("the build changed the source override")
	}
}
