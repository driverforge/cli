package scenario

import (
	"encoding/json"
	"testing"

	"go.yaml.in/yaml/v3"
)

func matcher(t *testing.T, src string) Matcher {
	t.Helper()
	var m Matcher
	if err := yaml.Unmarshal([]byte(src), &m); err != nil {
		t.Fatal(err)
	}
	if err := m.Validate(); err != nil {
		t.Fatalf("%s: %v", src, err)
	}
	return m
}

func jsonValue(t *testing.T, src string) any {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(src), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestMatchers(t *testing.T) {
	for _, tc := range []struct {
		matcher, actual string
		want            bool
	}{
		{`Playing`, `"Playing"`, true},
		{`Playing`, `"Paused"`, false},
		{`30`, `"30"`, true},
		{`"30"`, `30`, true},
		{`true`, `true`, true},
		{`0`, `null`, false},
		{`{equals: {a: 1, b: [x]}}`, `{"a": 1, "b": ["x"]}`, true},
		{`{equals: {a: 1}}`, `{"a": 1, "b": 2}`, false},
		{`{contains: "Up Next"}`, `"<list>Up Next</list>"`, true},
		{`{contains: '"id":7'}`, `{"id": 7}`, true},
		{`{matches: '^e-\d+$'}`, `"e-42"`, true},
		{`{matches: '^e-\d+$'}`, `"x-42"`, false},
		{`{between: [85, 95]}`, `88.5`, true},
		{`{between: [85, 95]}`, `"90"`, true},
		{`{between: [85, 95]}`, `96`, false},
		{`{between: [85, 95]}`, `"soon"`, false},
		{`{contains: ok, matches: '^o'}`, `"okay"`, true},
		{`{player: {position: {between: [85, 95]}}}`, `{"player": {"position": 90, "status": "paused"}}`, true},
		{`{player.position: 90}`, `{"player": {"position": 90}}`, true},
		{`{a.b: 1}`, `{"a.b": 1}`, true},
		{`{player: {status: playing}}`, `{"player": {"status": "paused"}}`, false},
		{`{id: 7}`, `"{\"id\": 7}"`, true},
		{`{id: 7}`, `"not json"`, false},
		{`{token: {exists: false}}`, `{"id": 1}`, true},
		{`{token: {exists: false}}`, `{"token": "x"}`, false},
		{`{token: {exists: true}}`, `{"token": "x"}`, true},
		{`{token: {exists: true}}`, `{}`, false},
		{`{token: secret}`, `{}`, false},
		{`[1, 2]`, `[1, 2]`, true},
	} {
		m := matcher(t, tc.matcher)
		got, why := m.Match(jsonValue(t, tc.actual))
		if got != tc.want {
			t.Errorf("%s against %s = %v (%s), want %v", tc.matcher, tc.actual, got, why, tc.want)
		}
		if !got && why == "" {
			t.Errorf("%s against %s failed without saying why", tc.matcher, tc.actual)
		}
	}
}

func TestUnsetMatcherPasses(t *testing.T) {
	if ok, _ := (Matcher{}).Match(nil); !ok {
		t.Fatal("an absent matcher failed")
	}
}

func TestMatcherReportsAsWritten(t *testing.T) {
	b, err := json.Marshal(matcher(t, `{between: [85, 95]}`))
	if err != nil || string(b) != `{"between":[85,95]}` {
		t.Fatalf("marshal = %s, %v", b, err)
	}
}
