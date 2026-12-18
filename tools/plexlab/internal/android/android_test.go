package android

import "testing"

func TestParse(t *testing.T) {
	els, err := parse([]byte(`<?xml version='1.0'?><hierarchy rotation="0"><node text="" class="a" clickable="false" focused="false" bounds="[0,0][1080,2400]"><node text="Play &amp; go" content-desc="" resource-id="x:id/play" class="b" clickable="true" focused="true" bounds="[10,20][110,220]"/></node></hierarchy>`))
	if err != nil || len(els) != 2 {
		t.Fatalf("%v %v", els, err)
	}
	if e := els[1]; e.Text != "Play & go" || !e.Clickable || e.Bounds.Max.Y != 220 {
		t.Fatalf("%+v", e)
	}
}
