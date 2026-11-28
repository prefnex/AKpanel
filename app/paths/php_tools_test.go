package paths

import (
	"reflect"
	"testing"
)

func TestPanelToolsCandidates(t *testing.T) {
	usable := map[string]bool{"8.5": true, "8.4": true, "8.3": true, "8.6": true, "7.4": false}
	u := func(v string) bool { return usable[v] }
	got := panelToolsCandidates([]string{"8.6", "8.5", "8.4", "8.3", "7.4"}, u, "")
	want := []string{"8.4", "8.3", "8.5", "8.6", "7.4"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
	got = panelToolsCandidates([]string{"8.5", "8.4"}, u, "8.4")
	if !reflect.DeepEqual(got, []string{"8.5"}) {
		t.Fatalf("exclude: got %v", got)
	}
	got = panelToolsCandidates([]string{"8.5"}, func(string) bool { return false }, "")
	if !reflect.DeepEqual(got, []string{"8.5"}) {
		t.Fatalf("partial fallback: got %v", got)
	}
}
