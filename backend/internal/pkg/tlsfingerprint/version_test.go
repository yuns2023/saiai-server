package tlsfingerprint

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

func TestVersionedClientHelloMatchesNativeCaptures(t *testing.T) {
	base := DefaultProfile()
	for _, version := range []string{"2.1.301", "2.1.302", "2.1.347", "2.1.302", "2.1.301"} {
		t.Run(version, func(t *testing.T) {
			data, err := os.ReadFile("testdata/claude-" + version + "-linux-model-hello.json")
			if err != nil {
				t.Fatal(err)
			}
			var want helloShape
			if err := json.Unmarshal(data, &want); err != nil {
				t.Fatal(err)
			}
			got := captureHello(t, ProfileForUserAgent(base, "claude-cli/"+version+" (external, cli)"))
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("wire shape differs: got %+v; want %+v", got, want)
			}
		})
	}
	if base.TransportVariant() != "" {
		t.Fatal("mutated shared profile")
	}
}

func TestVersionProfileSelection(t *testing.T) {
	for _, tc := range []struct {
		ua      string
		variant string
	}{
		{"claude-cli/2.1.301", ""}, {"claude-cli/2.1.302 (external, cli)", ":claude-2.1.302"},
		{"claude-cli/2.1.303", ":claude-2.1.302"}, {"claude-cli/2.1.346 (external, cli)", ":claude-2.1.302"},
		{"claude-cli/2.1.347 (external, cli)", ":claude-2.1.347"}, {"claude-cli/2.1.1000", ":claude-2.1.347"},
		{"claude-cli/2.2.0", ":claude-2.1.347"}, {"claude-cli/3.0.0", ":claude-2.1.347"},
		{"claude-cli/2.0.999", ""}, {"claude-cli/1.9.999", ""},
		{"claude-cli/2.1.30", ""}, {"claude-cli/2.1.34", ""}, {"claude-cli/2.1.302garbage", ""},
		{"claude-cli/2.1.347garbage", ""}, {"claude-cli/2.1.347.1", ""},
		{"claude-cli/2.1.302.1", ""}, {"", ""}, {"other/2.1.347", ""},
		{"claude-cli/999999999999999999999999999.1.302", ""},
	} {
		t.Run(tc.ua, func(t *testing.T) {
			p := ProfileForUserAgent(DefaultProfile(), tc.ua)
			if got := p.TransportVariant(); got != tc.variant {
				t.Fatalf("variant for %q = %q, want %q", tc.ua, got, tc.variant)
			}
		})
	}
	if ProfileForUserAgent(nil, "claude-cli/2.1.347") != nil {
		t.Fatal("changed nil profile")
	}
	// A profile already selected for another client must not leak its variant.
	for _, tc := range []struct{ from, to, variant string }{
		{"claude-cli/2.1.347", "claude-cli/2.1.301", ""},
		{"claude-cli/2.1.347", "claude-cli/2.1.346", ":claude-2.1.302"},
		{"claude-cli/2.1.347", "claude-cli/2.1.347garbage", ""},
		{"claude-cli/2.1.347", "", ""},
		{"claude-cli/2.1.302", "claude-cli/2.1.347", ":claude-2.1.347"},
	} {
		prev := ProfileForUserAgent(DefaultProfile(), tc.from)
		if got := ProfileForUserAgent(prev, tc.to).TransportVariant(); got != tc.variant {
			t.Fatalf("%s -> %q: variant %q, want %q", tc.from, tc.to, got, tc.variant)
		}
	}
}
