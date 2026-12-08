package store

import (
	"slices"
	"testing"
)

func TestServesResolvesAliasesAndRealModels(t *testing.T) {
	u := &Upstream{
		Models:         []string{"claude-opus-4.5", "gpt-5", "hidden"},
		DisabledModels: []string{"hidden"},
		ModelMap:       map[string]string{"claude-opus-4-5": "claude-opus-4.5", "dead": "gone", "hidden-alias": "hidden"},
	}
	for model, want := range map[string]string{"claude-opus-4-5": "claude-opus-4.5", "claude-opus-4.5": "claude-opus-4.5", "gpt-5": "gpt-5"} {
		if got, ok := u.Serves(model); !ok || got != want {
			t.Errorf("%s: got %q %v, want %q", model, got, ok, want)
		}
	}
	for _, model := range []string{"hidden", "dead", "hidden-alias", "other"} {
		if got, ok := u.Serves(model); ok {
			t.Errorf("%s must not be served, got %q", model, got)
		}
	}
}

func TestServesPrefersAliasOverSameNameModel(t *testing.T) {
	u := &Upstream{Models: []string{"a", "b"}, ModelMap: map[string]string{"a": "b"}}
	if got, _ := u.Serves("a"); got != "b" {
		t.Fatalf("explicit alias wins, got %q", got)
	}
}

func TestServesWithoutProbedModelsAcceptsAnything(t *testing.T) {
	u := &Upstream{ModelMap: map[string]string{"x": "y"}}
	if got, ok := u.Serves("x"); !ok || got != "y" {
		t.Fatalf("alias still maps, got %q %v", got, ok)
	}
	if got, ok := u.Serves("whatever"); !ok || got != "whatever" {
		t.Fatalf("got %q %v", got, ok)
	}
}

func TestModelNamesListAliasesWhoseTargetIsAvailable(t *testing.T) {
	u := &Upstream{
		Models:         []string{"m1", "m2"},
		DisabledModels: []string{"m2"},
		ModelMap:       map[string]string{"alias1": "m1", "alias2": "m2", "m1": "m1"},
	}
	got := u.ModelNames()
	slices.Sort(got)
	if !slices.Equal(got, []string{"alias1", "m1"}) {
		t.Fatalf("got %v", got)
	}
}
