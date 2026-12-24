package configload

import (
	"errors"
	"sync"
	"testing"

	"github.com/spf13/pflag"
)

// reset puts the package back as it starts, so tests do not see each other.
func reset(t *testing.T) {
	t.Helper()
	Record(nil)
	BindBaseFlags(nil)
	t.Cleanup(func() {
		Record(nil)
		BindBaseFlags(nil)
	})
}

func TestErr_NothingRecordedIsNil(t *testing.T) {
	reset(t)
	if err := Err(); err != nil {
		t.Fatalf("Err() = %v, want nil before anything is recorded", err)
	}
}

// Record replaces the earlier outcome, so a config that loaded after one that
// failed clears the failure, and a later failure replaces an earlier one.
func TestRecord_ReplacesTheEarlierOutcome(t *testing.T) {
	reset(t)
	first := errors.New("yaml: line 3: did not find expected node content")
	second := errors.New("open /etc/pvtr.yml: permission denied")

	Record(first)
	if got := Err(); !errors.Is(got, first) {
		t.Fatalf("Err() = %v, want %v", got, first)
	}
	Record(second)
	if got := Err(); !errors.Is(got, second) || errors.Is(got, first) {
		t.Fatalf("Err() = %v, want only %v", got, second)
	}
	Record(nil)
	if got := Err(); got != nil {
		t.Fatalf("Err() = %v, want nil after a successful load", got)
	}
}

func newBaseFlags(t *testing.T) *pflag.FlagSet {
	t.Helper()
	fs := pflag.NewFlagSet("base", pflag.ContinueOnError)
	fs.String("loglevel", "info", "log level")
	fs.String("config", "", "config file")
	return fs
}

// A flag left at its default was not passed, so it must not be forwarded as if
// the user had chosen it.
func TestChangedFlagValue_DefaultIsNotChanged(t *testing.T) {
	reset(t)
	BindBaseFlags(newBaseFlags(t))

	if v, ok := ChangedFlagValue("loglevel"); ok || v != "" {
		t.Errorf("ChangedFlagValue(loglevel) = %q, %v; want no value for a default", v, ok)
	}
}

func TestChangedFlagValue_ExplicitFlagIsReturned(t *testing.T) {
	reset(t)
	fs := newBaseFlags(t)
	BindBaseFlags(fs)
	if err := fs.Parse([]string{"--loglevel", "trace"}); err != nil {
		t.Fatal(err)
	}

	if v, ok := ChangedFlagValue("loglevel"); !ok || v != "trace" {
		t.Errorf("ChangedFlagValue(loglevel) = %q, %v; want trace, true", v, ok)
	}
	if v, ok := ChangedFlagValue("config"); ok || v != "" {
		t.Errorf("ChangedFlagValue(config) = %q, %v; want no value for a flag that was not passed", v, ok)
	}
}

// Passing the default value explicitly is still a choice the user made.
func TestChangedFlagValue_ExplicitDefaultCounts(t *testing.T) {
	reset(t)
	fs := newBaseFlags(t)
	BindBaseFlags(fs)
	if err := fs.Parse([]string{"--loglevel=info"}); err != nil {
		t.Fatal(err)
	}

	if v, ok := ChangedFlagValue("loglevel"); !ok || v != "info" {
		t.Errorf("ChangedFlagValue(loglevel) = %q, %v; want info, true", v, ok)
	}
}

func TestChangedFlagValue_UnknownFlagAndNoFlagSet(t *testing.T) {
	reset(t)
	if v, ok := ChangedFlagValue("loglevel"); ok || v != "" {
		t.Errorf("with no flag set bound, ChangedFlagValue = %q, %v; want no value", v, ok)
	}

	BindBaseFlags(newBaseFlags(t))
	if v, ok := ChangedFlagValue("no-such-flag"); ok || v != "" {
		t.Errorf("ChangedFlagValue(no-such-flag) = %q, %v; want no value", v, ok)
	}
}

// Binding again replaces the flag set, as a second command's setup does.
func TestBindBaseFlags_ReplacesThePreviousSet(t *testing.T) {
	reset(t)
	first := newBaseFlags(t)
	BindBaseFlags(first)
	if err := first.Parse([]string{"--loglevel", "debug"}); err != nil {
		t.Fatal(err)
	}
	BindBaseFlags(newBaseFlags(t))

	if v, ok := ChangedFlagValue("loglevel"); ok {
		t.Errorf("ChangedFlagValue(loglevel) = %q, true; want the new set's default, not the old set's value", v)
	}
}

// The state is read from plugin goroutines while the command records it.
func TestRecordAndRead_AreSafeConcurrently(t *testing.T) {
	reset(t)
	fs := newBaseFlags(t)
	BindBaseFlags(fs)
	if err := fs.Parse([]string{"--loglevel", "warn"}); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				Record(errors.New("load failed"))
				Record(nil)
			}
		}()
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				_ = Err()
				if v, ok := ChangedFlagValue("loglevel"); !ok || v != "warn" {
					t.Errorf("ChangedFlagValue(loglevel) = %q, %v; want warn, true", v, ok)
					return
				}
			}
		}()
	}
	wg.Wait()
}
