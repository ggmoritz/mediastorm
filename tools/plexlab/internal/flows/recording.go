package flows

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"plexlab/internal/plex"
	"plexlab/internal/tree"
)

func init() {
	register("recording", "plan, change and cancel recordings the way Plezy does", recording)
}

// recording follows what Plezy (open source) sends: template, save, the lists
// of its recordings tab, change, cancel. It undoes what it plans.
//
// No answer of a real server is behind these checks. Without Plex Pass that
// has no guide and refuses to record, so there the flow is skipped. The forms
// are those of Plex's API document and of what Plezy reads.
func recording(t *T) {
	dvr := t.Tree("REC-dvrs", "/livetv/dvrs").First("Dvr")
	if dvr == nil {
		t.Skip("the server has no tuner")
	}
	epg := "/" + dvr.Str("epgIdentifier")
	channels := t.Tree("REC-guide", epg+"/lineups/dvr/channels").Children["Channel"]
	if len(channels) == 0 {
		t.Skip("the server keeps its guide to itself (no Plex Pass)")
	}
	now := time.Now().Unix()
	at := func(from, to int64) []*tree.Node {
		return grid(t, epg, url.Values{"endsAt>": {strconv.FormatInt(from, 10)}, "beginsAt<": {strconv.FormatInt(to, 10)}})
	}
	var later, film *tree.Node
	for _, p := range at(now+3600, now+8*3600) {
		if planned(p) != "" || int64(p.First("Media").Int("beginsAt")) < now+3600 {
			continue
		}
		if p.Str("type") == "movie" && film == nil {
			film = p
		}
		if p.Str("type") == "episode" && later == nil {
			later = p
		}
	}
	t.Need("REC-guide", later != nil && film != nil, "the guide has an episode and a film that nobody records yet")
	recordOne(t, epg, later)
	recordShow(t, epg, later)
	tpl := template(t, film)
	t.Check("REC-film", len(tpl) == 1 && tpl[0].Str("type") == "1", "a film can be recorded once (%d templates)", len(tpl))
	for _, p := range at(now, now+1) {
		if planned(p) == "" && int64(p.First("Media").Int("endsAt")) > now+90 {
			recordNow(t, p)
			return
		}
	}
	t.Check("REC-now", false, "something is on that nobody records yet")
}

// planned is the rule the guide says records a programme. Plezy asks the
// show's first.
func planned(p *tree.Node) string {
	if v := p.Str("grandparentSubscriptionID"); v != "" {
		return v
	}
	return p.Str("subscriptionID")
}

func template(t *T, p *tree.Node) []*tree.Node {
	a := t.Tree("REC-template", "/media/subscriptions/template", "guid", p.Str("guid")).First("SubscriptionTemplate")
	if a == nil {
		return nil
	}
	return a.Children["MediaSubscription"]
}

func send(t *T, method, path string, q url.Values) *plex.Response {
	r, err := t.C.Do(t, method, path, q, nil)
	t.Need("REC-send", err == nil, "%s %s answers (%v)", method, path, err)
	return r
}

// answered is the rule in the answer to a change.
func answered(t *T, id string, r *plex.Response) *tree.Node {
	t.Need(id, r.Status == http.StatusOK, "the answer is 200 (got %d: %.200s)", r.Status, r.Body)
	a, err := tree.Parse(r.Body)
	t.Need(id, err == nil && a.First("MediaSubscription") != nil && a.First("MediaSubscription").Str("key") != "", "the answer has the rule (%v)", err)
	return a.First("MediaSubscription")
}

// save posts a template: its parameters unchanged, all its settings.
func save(t *T, tpl *tree.Node, change ...string) *plex.Response {
	q := url.Values{"type": {tpl.Str("type")}, "targetLibrarySectionID": {tpl.Str("targetLibrarySectionID")}, "targetSectionLocationID": {tpl.Str("targetSectionLocationID")}}
	for _, o := range tpl.Children["Setting"] {
		q.Set("prefs["+o.Str("id")+"]", o.Str("value"))
	}
	for i := 0; i < len(change); i += 2 {
		q.Set("prefs["+change[i]+"]", change[i+1])
	}
	return send(t, http.MethodPost, "/media/subscriptions?"+tpl.Str("parameters"), q)
}

func setting(rule *tree.Node, id string) string {
	for _, o := range rule.Children["Setting"] {
		if o.Str("id") == id {
			return o.Str("value")
		}
	}
	return ""
}

// grabs lists the operations of a rule, of one of the two lists.
func grabs(t *T, path, rule string) (out []*tree.Node) {
	for _, op := range t.Tree("REC-grabs", path).Children["MediaGrabOperation"] {
		if op.Str("mediaSubscriptionID") == rule {
			out = append(out, op)
		}
	}
	return out
}

func mark(t *T, p *tree.Node) *tree.Node {
	items := t.Tree("REC-mark", p.Str("key")).Items()
	t.Need("REC-mark", len(items) == 1, "the programme can be opened")
	return items[0]
}

const scheduled, active = "/media/subscriptions/scheduled", "/media/grabbers/operations"

// drop deletes a rule, also when the flow ends early.
func drop(t *T, key string) {
	_, _ = t.C.Do(t, http.MethodDelete, "/media/subscriptions/"+key, nil, nil)
}

func recordOne(t *T, epg string, p *tree.Node) {
	tpl := template(t, p)
	t.Need("REC-template", len(tpl) == 2 && tpl[0].Str("type") == "4" && tpl[1].Str("type") == "2" && tpl[0].Str("parameters") != "", "an episode can be recorded alone or with its show (%d templates)", len(tpl))
	t.Check("REC-template", tpl[0].Str("selected") != tpl[1].Str("selected"), "one of the two is chosen")
	rule := answered(t, "REC-create", save(t, tpl[0], "endOffsetMinutes", "7"))
	key := rule.Str("key")
	defer drop(t, key)
	t.Check("REC-create", setting(rule, "endOffsetMinutes") == "7" && rule.Str("type") == "4", "the rule has the settings asked for")
	t.Check("REC-create", save(t, tpl[0]).Status == http.StatusConflict, "the same again is a conflict")

	ops := grabs(t, scheduled, key)
	t.Need("REC-scheduled", len(ops) == 1 && ops[0].Str("status") == "scheduled", "it is scheduled (%d)", len(ops))
	items := ops[0].Items()
	t.Check("REC-scheduled", len(items) == 1 && items[0].Str("title") == p.Str("title") && items[0].First("Media").Str("beginsAt") == p.First("Media").Str("beginsAt"), "the list says what and when")
	t.Check("REC-mark", mark(t, p).Str("subscriptionID") == key, "the guide marks the programme")
	provider := ""
	for _, m := range t.Tree("REC-mapping", "/media/providers").Children["MediaProvider"] {
		if "/"+m.Str("identifier") == epg {
			provider = m.Str("id")
		}
	}
	rows := t.Tree("REC-mapping", "/media/providers/"+provider+"/media/subscriptions/mapping/"+p.Str("ratingKey"), "includeStorage", "1").Children["MediaSubscription"]
	t.Check("REC-mapping", len(rows) == 1 && rows[0].Str("id") == key, "the programme's rule is found (%d)", len(rows))

	changed := answered(t, "REC-edit", send(t, http.MethodPut, "/media/subscriptions/"+key, url.Values{"prefs[startOffsetMinutes]": {"3"}}))
	t.Check("REC-edit", changed.Str("key") == key && setting(changed, "startOffsetMinutes") == "3" && setting(changed, "endOffsetMinutes") == "7", "only what was changed is changed, and the rule is the same")
	again := grabs(t, scheduled, key)
	t.Check("REC-edit", len(again) == 1 && again[0].Str("key") == ops[0].Str("key"), "so is what is scheduled")

	t.Check("REC-cancel", send(t, http.MethodDelete, ops[0].Str("key"), nil).Status == http.StatusOK, "it can be cancelled")
	t.Check("REC-cancel", len(grabs(t, scheduled, key)) == 0 && planned(mark(t, p)) == "", "then it is gone, also from the guide")
	t.Check("REC-cancel", send(t, http.MethodGet, "/media/subscriptions/"+key, nil).Status == http.StatusNotFound, "and so is its rule")
}

func recordShow(t *T, epg string, p *tree.Node) {
	tpl := template(t, p)
	t.Need("REC-show", len(tpl) == 2, "the show can still be recorded")
	rule := answered(t, "REC-show", save(t, tpl[1], "autoDeletionItemPolicyUnwatchedLibrary", "3"))
	key := rule.Str("key")
	defer drop(t, key)
	t.Check("REC-show", rule.Str("type") == "2" && setting(rule, "autoDeletionItemPolicyUnwatchedLibrary") == "3" && rule.Str("title") == p.Str("grandparentTitle"), "the show has a rule (%s)", rule.Str("title"))
	t.Check("REC-show", save(t, tpl[1]).Status == http.StatusConflict, "a second one is a conflict")
	t.Check("REC-process", send(t, http.MethodPost, "/media/subscriptions/process", nil).Status == http.StatusOK, "the server looks for airings when asked")
	var ops []*tree.Node
	for i := 0; i < 20 && len(ops) < 2; i++ {
		time.Sleep(500 * time.Millisecond)
		ops = grabs(t, scheduled, key)
	}
	t.Need("REC-show", len(ops) >= 2, "its airings are scheduled (%d)", len(ops))
	for _, op := range ops {
		t.Check("REC-show", op.Items()[0].Str("grandparentTitle") == p.Str("grandparentTitle"), "only that show's")
	}
	t.Check("REC-mark", planned(mark(t, p)) == key && mark(t, p).Str("subscriptionID") == "", "the guide marks the show")
	listed := false
	for _, m := range t.Tree("REC-rules", "/media/subscriptions", "includeGrabs", "1").Children["MediaSubscription"] {
		listed = listed || m.Str("key") == key && len(m.Children["MediaGrabOperation"]) >= len(ops)
	}
	t.Check("REC-rules", listed, "the rule is listed with its airings")
	changed := answered(t, "REC-edit", send(t, http.MethodPut, "/media/subscriptions/"+key, url.Values{"prefs[onlyNewAirings]": {"1"}}))
	t.Check("REC-edit", changed.Str("airingsType") == "New Airings Only" && changed.Str("key") == key, "it can be limited to new airings")
	t.Check("REC-delete", send(t, http.MethodDelete, "/media/subscriptions/"+key, nil).Status == http.StatusOK, "it can be deleted")
	t.Check("REC-delete", len(grabs(t, scheduled, key)) == 0 && planned(mark(t, p)) == "", "with everything it had scheduled")
}

// recordNow records what is on, stops it and looks for it in the library.
func recordNow(t *T, p *tree.Node) {
	rule := answered(t, "REC-now", save(t, template(t, p)[0]))
	key := rule.Str("key")
	defer drop(t, key)
	var ops []*tree.Node
	for i := 0; i < 20 && len(ops) == 0; i++ {
		time.Sleep(500 * time.Millisecond)
		ops = grabs(t, active, key)
	}
	t.Need("REC-now", len(ops) == 1 && ops[0].Str("status") == "inprogress", "what is on is being recorded")
	t.Check("REC-now", len(grabs(t, scheduled, key)) == 0, "and no longer only planned")
	time.Sleep(6 * time.Second) // something to keep
	t.Check("REC-stop", send(t, http.MethodDelete, ops[0].Str("key"), nil).Status == http.StatusOK, "it can be stopped")
	t.Check("REC-stop", len(grabs(t, active, key)) == 0, "then it does not run any more")
	name := p.Str("grandparentTitle")
	if name == "" {
		name = p.Str("title")
	}
	var found *tree.Node
	for i := 0; i < 20 && found == nil; i++ {
		time.Sleep(500 * time.Millisecond)
		for _, it := range t.Tree("REC-library", "/library/sections/"+rule.Str("targetLibrarySectionID")+"/all", "sort", "addedAt:desc").Items() {
			if found == nil && strings.Contains(it.Str("title"), name) && time.Now().Unix()-int64(it.Int("addedAt")) < 120 {
				found = it
			}
		}
	}
	t.Check("REC-library", found != nil, "what was recorded is in the library (%s)", name)
}
