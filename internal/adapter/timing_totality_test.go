package adapter

// timing_totality_test.go — AC5: THE ADD-A-KIND SWEEP, FOR SPEED TIMING.
//
// Modelled on adapter_totality_test.go. Adding an adapter kind to the builtin catalog without saying
// what it can time is the same class of accident as the one that file guards: the kind works, the rows
// write, and the new speed columns are NULL forever with nobody able to say whether that is a bug or a
// property of the CLI. This test makes that a build failure.
//
// It asserts FOUR things:
//
//  1. every catalog kind has a timing declaration            (a new kind with none → FAIL)
//  2. every declaration that is not "all observable" states a Reason (an unexplained NULL → FAIL)
//  3. there is no STALE declaration for a kind that left the catalog (dead code → FAIL)
//  4. the four kinds the platform ships today are pinned by name, so a rename shows up here too

import (
	"sort"
	"strings"
	"testing"
)

// TestAdapterKindTotalityTimingSupport is the sweep itself.
func TestAdapterKindTotalityTimingSupport(t *testing.T) {
	kinds := catalogKindsSorted(t) // the LIVE builtin catalog, sorted, with an anti-vacuity guard

	for _, kind := range kinds {
		t.Run(kind, func(t *testing.T) {
			support, ok := TimingSupportFor(kind)
			if !ok {
				t.Errorf("adapter kind %q declares NO timing support — add an entry to the timingSupport map in "+
					"internal/adapter/timing.go saying whether its first-token time and decode window are "+
					"observable, and why not if they are not. Without the declaration, every speed column on "+
					"this adapter's usage rows is NULL and nobody can tell a property of the CLI from a bug.", kind)
				return
			}
			assertDeclarationSaysWhy(t, kind, support)
		})
	}

	// The reverse direction: a declaration for a kind that is no longer in the catalog is dead weight
	// that will outlive the adapter and mislead the next reader.
	t.Run("no stale declarations", func(t *testing.T) {
		inCatalog := make(map[string]struct{}, len(kinds))
		for _, k := range kinds {
			inCatalog[k] = struct{}{}
		}
		stale := make([]string, 0)
		for k := range timingSupport {
			if _, ok := inCatalog[k]; !ok {
				stale = append(stale, k)
			}
		}
		if len(stale) > 0 {
			sort.Strings(stale)
			t.Errorf("timing support is declared for %v, which the builtin adapter catalog (%v) does not "+
				"contain — remove the stale entry or restore the kind", stale, kinds)
		}
	})
}

// TestAdapterKindTimingSupportPinnedKinds names the four kinds explicitly. This is the AC5 evidence
// that the sweep covers the real set: if one of these four ever loses its declaration, the failure
// names THAT kind rather than iterating into a vacuous pass.
func TestAdapterKindTimingSupportPinnedKinds(t *testing.T) {
	want := []string{KindOpencode, KindOrchicon, KindClaude, KindAntigravity}
	for _, kind := range want {
		if _, inCatalog := BuiltinAdapterKinds()[kind]; !inCatalog {
			t.Errorf("kind %q is pinned by this test but is no longer in the builtin catalog — update the "+
				"pin and the timing declaration together", kind)
		}
		support, ok := TimingSupportFor(kind)
		if !ok {
			t.Errorf("kind %q lost its timing declaration", kind)
			continue
		}
		assertDeclarationSaysWhy(t, kind, support)
	}

	// Every pinned kind must be able to say something about speed, or the feature has nothing to
	// measure for the adapters this platform actually ships.
	for _, kind := range want {
		support, _ := TimingSupportFor(kind)
		if !support.TTFT && !support.Decode {
			t.Errorf("kind %q observes neither a first-token time nor a decode window — if that is true, "+
				"say so in Reason; if it is not, this declaration is wrong and every speed column for this "+
				"adapter will be NULL", kind)
		}
	}
}

// assertDeclarationSaysWhy requires a Reason whenever the declaration is not "everything observable".
func assertDeclarationSaysWhy(t *testing.T, kind string, support TimingSupport) {
	t.Helper()
	if support.TTFT && support.Decode && support.PerRequest {
		return // fully observable: nothing to explain
	}
	if strings.TrimSpace(support.Reason) == "" {
		t.Errorf("adapter kind %q declares a NULL (TTFT=%v Decode=%v PerRequest=%v) with an EMPTY Reason — "+
			"every NULL must be explainable; say in words what the CLI does or does not expose",
			kind, support.TTFT, support.Decode, support.PerRequest)
		return
	}
	if !support.TTFT && !support.Decode {
		// A kind that observes neither still deserves the explanation, but it is worth checking that
		// the reason mentions timing at all rather than being a placeholder.
		if len(support.Reason) < 20 {
			t.Errorf("adapter kind %q Reason is %q — too short to explain why speed cannot be measured", kind, support.Reason)
		}
	}
}
