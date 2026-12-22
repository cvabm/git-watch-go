package config

import "testing"

func TestNormalizeInterval(t *testing.T) {
	cases := []struct {
		in, want int
	}{
		{0, 300},
		{-1, 300},
		{60, 300},
		{300, 300},
		{600, 600},
		{900, 900},
		{1800, 1800},
		{3600, 3600},
		{1200, 900},
		{7200, 3600},
	}
	for _, item := range cases {
		if got := NormalizeInterval(item.in); got != item.want {
			t.Fatalf("NormalizeInterval(%d)=%d, want %d", item.in, got, item.want)
		}
	}
}
