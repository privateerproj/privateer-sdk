package config

import (
	"strings"
	"testing"
	"time"

	"github.com/spf13/viper"
)

func TestGetServiceTimeout(t *testing.T) {
	for _, tc := range []struct {
		name, doc, env string
		want           time.Duration
		err            string
	}{
		{name: "none set", doc: "targets:\n  svc: {plugin: p}\n"},
		{name: "top level", doc: "timeout: 30m\ntargets:\n  svc: {plugin: p}\n", want: 30 * time.Minute},
		{name: "target", doc: "targets:\n  svc: {plugin: p, timeout: 1h30m}\n", want: 90 * time.Minute},
		{name: "target over top level", doc: "timeout: 30m\ntargets:\n  svc: {plugin: p, timeout: 2m}\n", want: 2 * time.Minute},
		{name: "target 0 lifts the top level", doc: "timeout: 30m\ntargets:\n  svc: {plugin: p, timeout: 0}\n"},
		{name: "target \"0\" lifts the top level", doc: "timeout: 30m\ntargets:\n  svc: {plugin: p, timeout: \"0\"}\n"},
		{name: "blank target falls back", doc: "timeout: 30m\ntargets:\n  svc:\n    plugin: p\n    timeout:\n", want: 30 * time.Minute},
		{name: "empty string is no limit", doc: "timeout: \"\"\ntargets:\n  svc: {plugin: p}\n"},
		{name: "spaces around", doc: "timeout: \" 45s \"\ntargets:\n  svc: {plugin: p}\n", want: 45 * time.Second},
		{name: "legacy services", doc: "services:\n  svc: {plugin: p, timeout: 5s}\n", want: 5 * time.Second},
		{name: "environment", doc: "targets:\n  svc: {plugin: p}\n", env: "90s", want: 90 * time.Second},
		{name: "environment under a target's own", doc: "targets:\n  svc: {plugin: p, timeout: 10s}\n", env: "90s", want: 10 * time.Second},
		{name: "a number with no unit", doc: "timeout: 30\ntargets:\n  svc: {plugin: p}\n", err: `timeout is 30, which has no unit; use a duration such as "30m" or "30s"`},
		{name: "a fraction with no unit", doc: "timeout: 1.5\ntargets:\n  svc: {plugin: p}\n", err: "timeout is 1.5, which has no unit"},
		{name: "a word", doc: "targets:\n  svc: {plugin: p, timeout: soon}\n", err: `targets.svc.timeout is "soon", not a duration such as "30m" or "1h30m"`},
		{name: "a negative duration", doc: "timeout: -5m\ntargets:\n  svc: {plugin: p}\n", err: `timeout is "-5m"; it must not be negative (0 means no limit)`},
		{name: "a list", doc: "timeout: [5m]\ntargets:\n  svc: {plugin: p}\n", err: `timeout is [5m], not a duration such as "30m"`},
		{name: "a bool", doc: "targets:\n  svc: {plugin: p, timeout: true}\n", err: "targets.svc.timeout is true, not a duration"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			viper.Reset()
			t.Cleanup(viper.Reset)
			if tc.env != "" {
				t.Setenv("PVTR_TIMEOUT", tc.env)
				viper.SetEnvPrefix("PVTR")
				viper.AutomaticEnv()
			}
			viper.SetConfigType("yaml")
			if err := viper.ReadConfig(strings.NewReader(tc.doc)); err != nil {
				t.Fatal(err)
			}
			got, err := GetServiceTimeout("svc")
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Errorf("err = %v, want it to contain %q", err, tc.err)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Errorf("GetServiceTimeout = %s, %v; want %s", got, err, tc.want)
			}
		})
	}
}

// A timeout accepts what time.ParseDuration accepts and is not negative.
func TestParseTimeout_FollowsParseDuration(t *testing.T) {
	for _, s := range []string{"0", "1ns", "1.5s", "2h45m", "300ms", "1µs", "+1s", "-1s", "-0", "1", "1x", "", "1h-1m"} {
		want, perr := time.ParseDuration(s)
		got, err := parseTimeout("timeout", s)
		switch {
		case s == "":
			if got != 0 || err != nil {
				t.Errorf("%q: %s, %v; want no limit", s, got, err)
			}
		case perr != nil:
			if err == nil {
				t.Errorf("%q: accepted, but time.ParseDuration rejects it", s)
			}
		case want < 0:
			if err == nil {
				t.Errorf("%q: a negative duration was accepted", s)
			}
		default:
			if got != want || err != nil {
				t.Errorf("%q: %s, %v; want %s", s, got, err, want)
			}
		}
	}
}
