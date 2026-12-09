package harness

import (
	"testing"

	"github.com/privateerproj/privateer-sdk/internal/oci"
	"github.com/spf13/viper"
)

func TestHubURL(t *testing.T) {
	cases := []struct {
		name   string
		config string // "hub-url" config key; empty leaves it unset
		env    string // PVTR_HUB_URL; empty leaves it unset
		want   string
	}{
		{"default", "", "", DefaultHubURL},
		{"config key", "https://hub.preview.grc.store", "", "https://hub.preview.grc.store"},
		{"env fallback", "", "http://localhost:8088", "http://localhost:8088"},
		{"config wins over env", "https://config.example", "https://env.example", "https://config.example"},
		{"trailing slashes trimmed", "https://hub.example//", "", "https://hub.example"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			viper.Reset()
			t.Cleanup(viper.Reset)
			t.Setenv("PVTR_HUB_URL", c.env)
			if c.config != "" {
				viper.Set("hub-url", c.config)
			}
			if got := HubURL(); got != c.want {
				t.Errorf("HubURL() = %q, want %q", got, c.want)
			}
			if got, internal := HubURL(), oci.HubURL(); got != internal {
				t.Errorf("HubURL() = %q, but the installer resolves %q", got, internal)
			}
		})
	}
}

func TestDefaultHubURLIsFlagDefault(t *testing.T) {
	if DefaultHubURL != oci.DefaultHubURL {
		t.Fatalf("DefaultHubURL = %q, installer default is %q", DefaultHubURL, oci.DefaultHubURL)
	}
	if DefaultHubURL != "https://hub.grc.store" {
		t.Fatalf("DefaultHubURL = %q, want https://hub.grc.store", DefaultHubURL)
	}
}
