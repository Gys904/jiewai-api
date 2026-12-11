package ratio

import "testing"

func TestGroupRatioRejectsInvalidJSON(t *testing.T) {
	preserveGroupRatios(t)
	const valid = `{"existing":2.5}`
	if err := UpdateGroupRatioByJSONString(valid); err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{
		``, `null`, `[]`, `1`, `{"existing":`, `{} {}`,
		`{"existing":null}`, `{"existing":"2"}`, `{"existing":false}`, `{"existing":{}}`, `{"existing":[]}`,
		`{"existing":-1}`, `{"existing":-1e-400}`, `{"existing":1e400}`, `{"existing":NaN}`,
		`{"existing":null,"existing":2}`, `{"existing":-1,"existing":2}`,
	} {
		if err := UpdateGroupRatioByJSONString(value); err == nil {
			t.Errorf("accepted invalid group ratios %q", value)
		}
		if got := GroupRatio2JSONString(); got != valid {
			t.Fatalf("invalid update %q changed group ratios to %s", value, got)
		}
	}
}

func TestGroupRatioPublishesOnlyPreparedMap(t *testing.T) {
	previous := preserveGroupRatios(t)
	publish, err := PrepareGroupRatioUpdate(`{"free":0}`)
	if err != nil {
		t.Fatal(err)
	}
	if got := GroupRatio2JSONString(); got != previous {
		t.Fatalf("preparing ratios changed live state to %s", got)
	}
	publish()
	if got := GetGroupRatio("free"); got != 0 {
		t.Fatalf("explicit zero group ratio = %g, want 0", got)
	}
	names := GroupNames()
	if len(names) != 1 || names[0] != "free" {
		t.Fatalf("group names = %v, want [free]", names)
	}
	names[0] = "changed"
	if got := GroupNames(); len(got) != 1 || got[0] != "free" {
		t.Fatalf("changing returned names affected live names: %v", got)
	}
	if err := UpdateGroupRatioByJSONString(`{}`); err != nil {
		t.Fatal(err)
	}
	if got := GroupRatio2JSONString(); got != `{}` {
		t.Errorf("empty ratios encoded as %s, want {}", got)
	}
	if got := GroupNames(); got == nil || len(got) != 0 {
		t.Errorf("expected a non-nil empty slice of group names, got %#v", got)
	}
}

func preserveGroupRatios(t *testing.T) string {
	t.Helper()
	previous := GroupRatio2JSONString()
	t.Cleanup(func() {
		if err := UpdateGroupRatioByJSONString(previous); err != nil {
			t.Error(err)
		}
	})
	return previous
}
