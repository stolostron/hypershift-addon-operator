package manager

import (
	"errors"
	"testing"

	clientfeatures "k8s.io/client-go/features"
)

type fakeWatchListGate struct {
	err error
}

func (f fakeWatchListGate) Set(clientfeatures.Feature, bool) error {
	return f.err
}

func TestDisableWatchListClient(t *testing.T) {
	origGates := watchListFeatureGates
	origSetenv := watchListSetenv
	t.Cleanup(func() {
		watchListFeatureGates = origGates
		watchListSetenv = origSetenv
	})

	t.Run("feature gate set succeeds", func(t *testing.T) {
		watchListFeatureGates = func() any { return fakeWatchListGate{} }
		if err := disableWatchListClient(); err != nil {
			t.Fatalf("expected nil error, got %v", err)
		}
	})

	t.Run("feature gate set fails", func(t *testing.T) {
		watchListFeatureGates = func() any { return fakeWatchListGate{err: errors.New("boom")} }
		if err := disableWatchListClient(); err == nil {
			t.Fatal("expected error")
		}
	})

	t.Run("env fallback succeeds", func(t *testing.T) {
		watchListFeatureGates = func() any { return struct{}{} }
		called := false
		watchListSetenv = func(key, value string) error {
			called = true
			if key != "KUBE_FEATURE_WatchListClient" || value != "false" {
				t.Fatalf("unexpected setenv args: %s=%s", key, value)
			}
			return nil
		}
		if err := disableWatchListClient(); err != nil {
			t.Fatalf("expected nil error, got %v", err)
		}
		if !called {
			t.Fatal("expected setenv fallback to be called")
		}
	})

	t.Run("env fallback fails", func(t *testing.T) {
		watchListFeatureGates = func() any { return struct{}{} }
		watchListSetenv = func(string, string) error { return errors.New("setenv failed") }
		if err := disableWatchListClient(); err == nil {
			t.Fatal("expected error")
		}
	})

	t.Run("real feature gates", func(t *testing.T) {
		watchListFeatureGates = origGates
		watchListSetenv = origSetenv
		if err := disableWatchListClient(); err != nil {
			t.Fatalf("expected nil error with real feature gates, got %v", err)
		}
	})
}
