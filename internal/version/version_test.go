package version

import "testing"

func TestOnlyAPlainReleaseGivesANumber(t *testing.T) {
	for in, want := range map[string]string{
		"v1.2.3":                             "1.2.3",
		"(devel)":                            "dev",
		"":                                   "dev",
		"v0.0.0-20261126160406-e34038a02b99": "dev",
		"v1.2.3-rc.1":                        "dev",
		"v1.2.4-0.20261126160406-abcdef":     "dev",
	} {
		if got := fromModule(in); got != want {
			t.Errorf("fromModule(%q) = %q, want %q", in, got, want)
		}
	}
}
