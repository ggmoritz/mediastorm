package config

import (
	"slices"
	"testing"
)

func TestParsePorts(t *testing.T) {
	for in, want := range map[string][]int{
		"":                        nil,
		"32420":                   {32420},
		" 32420 - 32422 , 32421 ": {32420, 32421, 32422},
		"5,3-4,":                  {5, 3, 4},
	} {
		if got, err := ParsePorts(in); err != nil || !slices.Equal(got, want) {
			t.Errorf("%q: %v, %v", in, got, err)
		}
	}
	for _, in := range []string{"x", "0", "65536", "9-3", "-5", "1-", "1-65535", "1-100,200-201"} {
		if got, err := ParsePorts(in); err == nil {
			t.Errorf("%q was taken as %v", in, got)
		}
	}
}

func TestOwnPortsLeaveOutTheMainServer(t *testing.T) {
	s := PlexBridgeSettings{OwnAccountPorts: "32399-32401"}
	if got, err := s.OwnPorts(); err != nil || !slices.Equal(got, []int{32399, 32401}) {
		t.Errorf("%v, %v", got, err)
	}
	if got, _ := (PlexBridgeSettings{Port: 32421}).OwnPorts(); len(got) != 9 || slices.Contains(got, 32421) {
		t.Errorf("by default %v", got)
	}
}
