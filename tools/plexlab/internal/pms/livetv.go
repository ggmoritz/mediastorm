package pms

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"

	"plexlab/internal/plex"
	"plexlab/internal/tree"
)

// AddTuner gives the reference server the lab's tuner and its guide. Without
// Plex Pass the server tunes and plays, but its guide stays empty.
func AddTuner(ctx context.Context, c *plex.Client, tuner string) error {
	do := func(method, path string, q url.Values) (*tree.Node, error) {
		r, err := c.Do(ctx, method, path, q, nil)
		if err != nil {
			return nil, err
		}
		if r.Status/100 != 2 {
			return nil, fmt.Errorf("%s %s: status %d: %.200s", method, path, r.Status, r.Body)
		}
		if len(r.Body) == 0 {
			return &tree.Node{}, nil
		}
		return tree.Parse(r.Body)
	}
	have, err := do(http.MethodGet, "/livetv/dvrs", nil)
	if err != nil {
		return err
	}
	if have.First("Dvr") != nil {
		// A server that started before the tuner keeps it as dead until it is
		// told to look; adding the device again does not help.
		_, err := do(http.MethodPost, "/media/grabbers/devices/discover", nil)
		return err
	}
	added, err := do(http.MethodPost, "/media/grabbers/devices", url.Values{"uri": {tuner}})
	if err != nil {
		return err
	}
	dev := added.First("Device")
	if dev == nil {
		return fmt.Errorf("the server found no tuner at %s", tuner)
	}
	lineup := "lineup://tv.plex.providers.epg.xmltv/" + url.QueryEscape(tuner+"/epg.xml") + "#plexlab"
	if _, err := do(http.MethodPost, "/livetv/dvrs", url.Values{"language": {"de"}, "device": {dev.Str("uuid")}, "lineup": {lineup}}); err != nil {
		return err
	}
	chans, err := do(http.MethodGet, "/livetv/epg/channels", url.Values{"lineup": {lineup}})
	if err != nil {
		return err
	}
	q, enabled := url.Values{}, ""
	for i, ch := range chans.Children["Channel"] {
		n := strconv.Itoa(i + 1)
		q.Set("channelMapping["+n+"]", ch.Str("key"))
		q.Set("channelMappingByKey["+n+"]", ch.Str("key"))
		if i > 0 {
			enabled += ","
		}
		enabled += n
	}
	q.Set("channelsEnabled", enabled)
	_, err = do(http.MethodPut, "/media/grabbers/devices/"+dev.Str("key")+"/channelmap", q)
	return err
}
