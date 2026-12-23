package im

import "testing"

func TestNormalizeSeedAddress(t *testing.T) {
	valid := map[string]string{
		"192.168.1.21:17946": "192.168.1.21:17946",
		" im-1:7946 ":        "im-1:7946",
		"[::1]:7946":         "[::1]:7946",
	}
	for input, want := range valid {
		got, err := normalizeSeedAddress(input)
		if err != nil {
			t.Fatalf("normalizeSeedAddress(%q) error = %v", input, err)
		}
		if got != want {
			t.Fatalf("normalizeSeedAddress(%q) = %q, want %q", input, got, want)
		}
	}
	invalid := []string{
		"",
		"im-1",
		"http://192.168.1.21:17946",
		"192.168.1.21",
		"192.168.1.21:0",
		"192.168.1.21:70000",
		"192.168.1.21:abc",
		"192.168.1.21:17946/path",
	}
	for _, input := range invalid {
		if got, err := normalizeSeedAddress(input); err == nil {
			t.Fatalf("normalizeSeedAddress(%q) = %q, want error", input, got)
		}
	}
}
