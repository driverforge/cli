package driverxml

import (
	"reflect"
	"strings"
	"testing"
)

func TestMinimumOSReplacesOnlyRootElement(t *testing.T) {
	src := []byte(`<devicedata>
  <!-- <minimum_os_version>1.0.0</minimum_os_version> -->
  <config><minimum_os_version>2.0.0</minimum_os_version></config>
  <minimum_os_version >4.0.0</minimum_os_version>
  <proxies qty="2"><proxy name="Friendly">light_v2</proxy><proxy> receiver </proxy></proxies>
</devicedata>`)
	got, err := WriteMinimumOS(src, "3.4.0")
	want := strings.Replace(string(src), "<minimum_os_version >4.0.0", "<minimum_os_version>3.4.0", 1)
	if err != nil || string(got) != want {
		t.Fatalf("updated XML = %s, %v", got, err)
	}
	compat, err := ReadCompatibility(got)
	if err != nil || compat.MinimumOS != "3.4.0" || !reflect.DeepEqual(compat.Proxies, []string{"light_v2", "receiver"}) {
		t.Fatalf("compatibility = %+v, %v", compat, err)
	}
}

func TestMinimumOSInsertsUsingSourceLineEndings(t *testing.T) {
	src := []byte("<devicedata>\r\n  <name>Driver</name>\r\n</devicedata>")
	got, err := WriteMinimumOS(src, "4.2.0")
	if err != nil || !strings.Contains(string(got), "\r\n  <minimum_os_version>4.2.0</minimum_os_version>\r\n") {
		t.Fatalf("updated XML = %q, %v", got, err)
	}
	if _, err := WriteMinimumOS([]byte("<devicedata/>"), "4.2.0"); err == nil {
		t.Fatal("stamped a self-closing root")
	}
	if _, err := ReadCompatibility([]byte("<different/>")); err == nil {
		t.Fatal("read compatibility from a different root")
	}
}
