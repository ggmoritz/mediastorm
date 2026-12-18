package record

import (
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"sync"
)

// Scrubber replaces secrets and personal data by stable placeholders, so a
// recording still shows which requests used the same token.
type Scrubber struct {
	mu   sync.Mutex
	seen map[string]string
	n    map[string]int
}

// NewScrubber returns an empty one.
func NewScrubber() *Scrubber {
	return &Scrubber{seen: map[string]string{}, n: map[string]int{}}
}

var (
	// Fields whose value is always secret or personal, in XML attributes,
	// JSON members and query strings. "key" is the AES key of an HLS segment
	// only in plex.tv answers, never a token, so it stays.
	secretNames = `(?:X-Plex-Token|authToken|authenticationToken|auth_token|accessToken|access_token|refreshToken|transientToken|claimToken|claim_token|token|jwt|nonce|password|pin|csr|certificate|privateKey)`
	personal    = `(?:myPlexUsername|username|email|publicAddress|publicAddressVersion|birthday|location_city|city|postal_code|subdivisions|coordinates|latitude|longitude)`

	reQuery = regexp.MustCompile(`(?i)\b(` + secretNames + `|` + personal + `)=([^&\s"'<>]+)`)
	reAttr  = regexp.MustCompile(`(?i)\b(` + secretNames + `|` + personal + `)="([^"]+)"`)
	reJSON  = regexp.MustCompile(`(?i)"(` + secretNames + `|` + personal + `)"\s*:\s*"([^"]+)"`)
	reMail  = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}`)
	reJWT   = regexp.MustCompile(`eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}`)
	reIPv4  = regexp.MustCompile(`\b\d{1,3}([.-])\d{1,3}([.-])\d{1,3}([.-])\d{1,3}\b`)
	// The hash in a plex.direct host name identifies the server's certificate.
	reDirect = regexp.MustCompile(`\b[0-9a-f]{32}\.plex\.direct`)
)

func (s *Scrubber) alias(kind, v string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if a, ok := s.seen[v]; ok {
		return a
	}
	s.n[kind]++
	a := fmt.Sprintf("%s-%d", kind, s.n[kind])
	s.seen[v] = a
	return a
}

// kindOf names the placeholder for a field.
func kindOf(field string) string {
	f := strings.ToLower(field)
	if strings.Contains(f, "token") || f == "jwt" {
		return "TOKEN"
	}
	return "REDACTED"
}

// Text scrubs a body, a path or a websocket message.
func (s *Scrubber) Text(t string) string {
	if t == "" {
		return t
	}
	sub := func(re *regexp.Regexp, format string) {
		t = re.ReplaceAllStringFunc(t, func(m string) string {
			p := re.FindStringSubmatch(m)
			if strings.HasPrefix(p[2], "TOKEN-") || strings.HasPrefix(p[2], "REDACTED-") {
				return m
			}
			return fmt.Sprintf(format, p[1], s.alias(kindOf(p[1]), p[2]))
		})
	}
	sub(reAttr, `%s="%s"`)
	sub(reJSON, `"%s":"%s"`)
	sub(reQuery, `%s=%s`)
	t = reJWT.ReplaceAllStringFunc(t, func(m string) string { return s.alias("TOKEN", m) })
	t = reMail.ReplaceAllStringFunc(t, func(m string) string { return s.alias("REDACTED", m) + "@example.com" })
	t = reDirect.ReplaceAllString(t, "00000000000000000000000000000000.plex.direct")
	// A token seen once is replaced wherever else it appears.
	s.mu.Lock()
	for v, a := range s.seen {
		if strings.HasPrefix(a, "TOKEN-") && len(v) >= 12 {
			t = strings.ReplaceAll(t, v, a)
		}
	}
	s.mu.Unlock()
	return reIPv4.ReplaceAllStringFunc(t, func(m string) string {
		ip, err := netip.ParseAddr(strings.ReplaceAll(m, "-", "."))
		if err != nil || ip.IsPrivate() || ip.IsLoopback() || ip.IsUnspecified() || !strings.Contains(m, ".") && !strings.Contains(m, "-") {
			return m
		}
		// Four-part version numbers look like addresses; those start low.
		if strings.Contains(m, ".") && ip.As4()[0] < 5 {
			return m
		}
		return "203.0.113.1"
	})
}

// Query scrubs a raw query string.
func (s *Scrubber) Query(raw string) string {
	if raw == "" {
		return ""
	}
	if u, err := url.QueryUnescape(raw); err == nil && strings.Contains(u, "@") {
		raw = reMail.ReplaceAllString(raw, "REDACTED@example.com")
	}
	return s.Text(raw)
}

// Headers flattens and scrubs a header set.
func (s *Scrubber) Headers(h http.Header) map[string]string {
	out := map[string]string{}
	for k, v := range h {
		val := strings.Join(v, ", ")
		switch k {
		case "X-Plex-Token", "Authorization", "Cookie", "Set-Cookie":
			val = s.alias("TOKEN", val)
		case "X-Plex-Username", "X-Real-Ip", "X-Forwarded-For", "X-Plex-Advertising-Identifier":
			val = "REDACTED"
		case "X-Plex-Device-Notification-Token": // the phone's push address
			val = s.alias("TOKEN", val)
		default:
			val = s.Text(val)
		}
		out[k] = val
	}
	return out
}
