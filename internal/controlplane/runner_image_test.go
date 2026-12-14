package controlplane

import "testing"

func TestRunnerImageMatchesTheControlPlanesVersion(t *testing.T) {
	for _, test := range []struct{ image, version, want string }{
		{"", "0.1.18", ""},
		{"registry.example/machinist/runner", "0.1.18", "registry.example/machinist/runner:0.1.18"},
		{"registry.example/machinist/runner", "v1.2.3", "registry.example/machinist/runner:v1.2.3"},
		{"registry.example/machinist/runner", "dev", "registry.example/machinist/runner"},
		{"registry.example:5000/machinist/runner", "0.1.18", "registry.example:5000/machinist/runner:0.1.18"},
		{"registry.example/machinist/runner:edge", "0.1.18", "registry.example/machinist/runner:edge"},
		{"registry.example/machinist/runner@sha256:abc", "0.1.18", "registry.example/machinist/runner@sha256:abc"},
	} {
		if got := runnerImage(test.image, test.version); got != test.want {
			t.Fatalf("runnerImage(%q, %q) = %q, want %q", test.image, test.version, got, test.want)
		}
	}
}
