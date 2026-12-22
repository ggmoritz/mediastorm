package config

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// DefaultPlexOwnPorts are the ports for people's own Plex accounts unless the
// admin sets others: clear of those a Plex server on the same host uses.
const DefaultPlexOwnPorts = "32420-32429"

// maxPlexOwnPorts bounds how many servers for own accounts there can be.
const maxPlexOwnPorts = 100

// ParsePorts reads ports and ranges of them such as "32420-32429, 32440", in
// the order written.
func ParsePorts(s string) ([]int, error) {
	var out []int
	for _, part := range strings.Split(s, ",") {
		if part = strings.TrimSpace(part); part == "" {
			continue
		}
		first, last, isRange := strings.Cut(part, "-")
		if !isRange {
			last = first
		}
		a, errA := strconv.Atoi(strings.TrimSpace(first))
		b, errB := strconv.Atoi(strings.TrimSpace(last))
		if errA != nil || errB != nil || a < 1 || b > 65535 || a > b {
			return nil, fmt.Errorf("not a port or a range of ports: %s", part)
		}
		if b-a >= maxPlexOwnPorts {
			return nil, fmt.Errorf("more than %d ports", maxPlexOwnPorts)
		}
		for p := a; p <= b; p++ {
			if !slices.Contains(out, p) {
				out = append(out, p)
			}
		}
		if len(out) > maxPlexOwnPorts {
			return nil, fmt.Errorf("more than %d ports", maxPlexOwnPorts)
		}
	}
	return out, nil
}

// OwnPorts are the ports the servers for own accounts may use, without the
// main server's.
func (s PlexBridgeSettings) OwnPorts() ([]int, error) {
	list := s.OwnAccountPorts
	if strings.TrimSpace(list) == "" {
		list = DefaultPlexOwnPorts
	}
	ports, err := ParsePorts(list)
	main := s.Port
	if main == 0 {
		main = DefaultPlexBridgePort
	}
	return slices.DeleteFunc(ports, func(p int) bool { return p == main }), err
}
