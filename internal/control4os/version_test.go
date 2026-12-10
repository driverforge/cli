package control4os

import "testing"

func TestOldestIsNumericAndChecksAllVersions(t *testing.T) {
	oldest, err := Oldest([]string{"4.3.2", "3.10.0", "3.4.2"})
	if err != nil || oldest != "3.4.2" {
		t.Fatalf("oldest = %q, %v", oldest, err)
	}
	if oldest, err := Oldest(nil); err != nil || oldest != "" {
		t.Fatalf("missing range = %q, %v", oldest, err)
	}
	for _, invalid := range []string{"3.4", "3.4.2.1", "3.4.99999999999999", "three.4.2"} {
		if _, err := Oldest([]string{"3.4.2", invalid}); err == nil {
			t.Errorf("accepted %q", invalid)
		}
	}
}

func TestControllerVersionsIncludeBuildSuffix(t *testing.T) {
	v, err := ParseController("3.3.1.640622-res")
	if err != nil || v.String() != "3.3.1" {
		t.Fatalf("controller = %s, %v", v, err)
	}
	if _, err := ParseController("unknown"); err == nil {
		t.Fatal("accepted an unknown controller release")
	}
}
