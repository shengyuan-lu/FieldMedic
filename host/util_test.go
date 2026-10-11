package host

import "testing"

func TestHumanBytes(t *testing.T) {
	for n, want := range map[int64]string{5: "5 B", 2048: "2.0 KiB", 37365116109: "34.8 GiB"} {
		if got := HumanBytes(n); got != want {
			t.Errorf("%d: %s, want %s", n, got, want)
		}
	}
}
