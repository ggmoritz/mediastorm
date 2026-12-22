package fakeplextv

import (
	"encoding/json"
	"net/http/httptest"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
)

// Servers of several accounts beside each other: everyone sees and may use
// only those meant for them, with a token that no other server knows.
func TestServersOfSeveralAccounts(t *testing.T) {
	s, err := New()
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s)
	defer srv.Close()
	claim := func(user, machine string) (string, int) {
		c := caller{t, srv.URL, map[string]string{"X-Plex-Client-Identifier": machine, "X-Plex-Product": "Plex Media Server", "X-Plex-Provides": "server", "X-Plex-Device-Name": machine}}
		_, b := c.do("GET", "/api/claim/token.json", s.find(user).Token, nil)
		var got struct{ Token string }
		json.Unmarshal([]byte(b), &got)
		code, b := c.do("POST", "/api/claim/exchange?token="+got.Token, "", nil)
		m := regexp.MustCompile(`<authentication-token>([^<]+)`).FindStringSubmatch(b)
		if m == nil {
			return "", code
		}
		c.do("PUT", "/devices/"+machine+"?Connection[][uri]=http://192.168.1.5:32400", m[1], nil)
		c.do("POST", "/servers.xml", m[1], strings.NewReader(`<MediaContainer><Server port="32400" machineIdentifier="`+machine+`"/></MediaContainer>`))
		return m[1], code
	}
	tokens := map[string]string{}
	for machine, user := range map[string]string{"main": "labowner", "mums": "labmum", "loners": "labloner", "second": "labloner"} {
		tokens[machine], _ = claim(user, machine)
	}
	if _, code := claim("labdad", "mums"); code != 401 {
		t.Errorf("claiming someone else's server: %d", code)
	}

	c := caller{t, srv.URL, nil}
	access := map[string]map[string]string{} // machine, user
	for user, want := range map[string]string{"labowner": "main mums", "labchild": "main", "labfriend": "main", "labmum": "mums", "labdad": "mums", "labloner": "loners second"} {
		_, b := c.do("GET", "/api/v2/resources", s.find(user).Token, nil)
		var list []struct{ ClientIdentifier, AccessToken string }
		if err := json.Unmarshal([]byte(b), &list); err != nil {
			t.Fatal(err)
		}
		names := []string{}
		for _, d := range list {
			names = append(names, d.ClientIdentifier)
			if access[d.ClientIdentifier] == nil {
				access[d.ClientIdentifier] = map[string]string{}
			}
			access[d.ClientIdentifier][user] = d.AccessToken
		}
		sort.Strings(names)
		if got := strings.Join(names, " "); got != want {
			t.Errorf("%s sees %q, want %q", user, got, want)
		}
	}
	seen := map[string]string{}
	for machine, users := range access {
		_, b := c.do("GET", "/api/v2/server/access_tokens", tokens[machine], nil)
		if n := strings.Count(b, "<access_token "); n != len(users) {
			t.Errorf("%s: %d tokens for %d users: %s", machine, n, len(users), b)
		}
		for user, tok := range users {
			if !strings.Contains(b, tok) && s.find(user) != s.devices[machine].owner {
				t.Errorf("%s does not know the token of %s", machine, user)
			}
			if was := seen[tok]; was != "" {
				t.Errorf("%s and %s share a token", was, machine)
			}
			seen[tok] = machine
		}
	}

	home := func(user string) []string {
		_, b := c.do("GET", "/api/v2/home/users", s.find(user).Token, nil)
		var h struct{ Users []struct{ Title string } }
		json.Unmarshal([]byte(b), &h)
		names := []string{}
		for _, u := range h.Users {
			names = append(names, u.Title)
		}
		return names
	}
	if got := home("labdad"); !slices.Equal(got, []string{"labmum", "labdad"}) {
		t.Errorf("home of labdad: %v", got)
	}
	if got := home("labloner"); !slices.Equal(got, []string{"labloner"}) {
		t.Errorf("home of labloner: %v", got)
	}
	if code, _ := c.do("POST", "/api/v2/home/users/1002/switch", s.find("labmum").Token, nil); code != 404 {
		t.Errorf("switching to someone of another home: %d", code)
	}
}
