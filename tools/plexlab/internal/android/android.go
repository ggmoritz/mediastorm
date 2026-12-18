// Package android drives an emulator of the lab: screenshots, taps, text and
// the tree of visible elements, all through adb inside the container.
package android

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"image"
	"image/png"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Device is a running emulator ("phone" or "tv").
type Device struct{ Container string }

// Open names a device of the compose project.
func Open(name string) Device { return Device{"plexlab-" + name + "-1"} }

// ADB runs adb with args and returns its output.
func (d Device) ADB(ctx context.Context, args ...string) ([]byte, error) {
	c := exec.CommandContext(ctx, "docker", append([]string{"exec", d.Container, "adb"}, args...)...)
	var out, errb bytes.Buffer
	c.Stdout, c.Stderr = &out, &errb
	if err := c.Run(); err != nil {
		// The arguments may hold what a person typed: never repeat them.
		return out.Bytes(), fmt.Errorf("adb: %w: %s", err, strings.TrimSpace(errb.String()))
	}
	return out.Bytes(), nil
}

// Shell runs a command line on the device.
func (d Device) Shell(ctx context.Context, line string) (string, error) {
	b, err := d.ADB(ctx, "shell", line)
	return strings.TrimSpace(string(b)), err
}

// PNG is a screenshot as a file.
func (d Device) PNG(ctx context.Context) ([]byte, error) {
	return d.ADB(ctx, "exec-out", "screencap", "-p")
}

// Screen is a screenshot.
func (d Device) Screen(ctx context.Context) (image.Image, error) {
	b, err := d.PNG(ctx)
	if err != nil {
		return nil, err
	}
	return png.Decode(bytes.NewReader(b))
}

// Tap touches a point.
func (d Device) Tap(ctx context.Context, x, y int) error {
	_, err := d.Shell(ctx, fmt.Sprintf("input tap %d %d", x, y))
	return err
}

// Swipe drags from one point to another.
func (d Device) Swipe(ctx context.Context, x1, y1, x2, y2 int) error {
	_, err := d.Shell(ctx, fmt.Sprintf("input swipe %d %d %d %d 200", x1, y1, x2, y2))
	return err
}

var keyName = regexp.MustCompile(`^[A-Z0-9_]+$`)

// Key presses a key such as BACK, HOME, ENTER or DPAD_DOWN.
func (d Device) Key(ctx context.Context, name string) error {
	if !keyName.MatchString(name) {
		return fmt.Errorf("no such key")
	}
	_, err := d.Shell(ctx, "input keyevent KEYCODE_"+name)
	return err
}

// Type enters text into the focused field.
func (d Device) Type(ctx context.Context, text string) error {
	// "input" turns %s into a space, so a real "%s" goes in two halves.
	parts := strings.Split(text, "%s")
	for i, p := range parts {
		if i > 0 {
			p = "s" + p
		}
		if i < len(parts)-1 {
			p += "%"
		}
		// The device's shell sees one quoted word.
		q := "'" + strings.ReplaceAll(strings.ReplaceAll(p, " ", "%s"), "'", `'\''`) + "'"
		if _, err := d.Shell(ctx, "input text "+q); err != nil {
			return err
		}
	}
	return nil
}

// Element is a visible element.
type Element struct {
	Text, Desc, ID, Class string
	Clickable, Focused    bool
	Bounds                image.Rectangle
}

type node struct {
	Text      string `xml:"text,attr"`
	Desc      string `xml:"content-desc,attr"`
	ID        string `xml:"resource-id,attr"`
	Class     string `xml:"class,attr"`
	Clickable bool   `xml:"clickable,attr"`
	Focused   bool   `xml:"focused,attr"`
	Bounds    string `xml:"bounds,attr"`
	Nodes     []node `xml:"node"`
}

var reBounds = regexp.MustCompile(`\[(-?\d+),(-?\d+)\]\[(-?\d+),(-?\d+)\]`)

func parse(b []byte) ([]Element, error) {
	i := bytes.Index(b, []byte("<hierarchy"))
	if i < 0 {
		return nil, fmt.Errorf("no element tree: %.120s", b)
	}
	var root node
	if err := xml.Unmarshal(b[i:bytes.LastIndexByte(b, '>')+1], &root); err != nil {
		return nil, err
	}
	var out []Element
	var walk func(n node)
	walk = func(n node) {
		if m := reBounds.FindStringSubmatch(n.Bounds); m != nil {
			v := [4]int{}
			for i := range v {
				v[i], _ = strconv.Atoi(m[i+1])
			}
			out = append(out, Element{n.Text, n.Desc, n.ID, n.Class, n.Clickable, n.Focused, image.Rect(v[0], v[1], v[2], v[3])})
		}
		for _, c := range n.Nodes {
			walk(c)
		}
	}
	walk(root)
	return out, nil
}

// Elements lists what is on the screen.
func (d Device) Elements(ctx context.Context) ([]Element, error) {
	b, err := d.ADB(ctx, "exec-out", "uiautomator dump /dev/tty")
	if err != nil {
		return nil, err
	}
	i := bytes.LastIndex(b, []byte("</hierarchy>"))
	if i < 0 {
		return nil, fmt.Errorf("no element tree: %.120s", b)
	}
	return parse(b[:i+len("</hierarchy>")])
}

// Find waits for an element whose text, description or id matches.
func (d Device) Find(ctx context.Context, pattern string, wait time.Duration) (Element, error) {
	re, err := regexp.Compile("(?i)" + pattern)
	if err != nil {
		return Element{}, err
	}
	for end := time.Now().Add(wait); ; {
		els, err := d.Elements(ctx)
		for _, e := range els {
			if e.Text != "" && re.MatchString(e.Text) || e.Desc != "" && re.MatchString(e.Desc) || e.ID != "" && re.MatchString(e.ID) {
				return e, nil
			}
		}
		if time.Now().After(end) || ctx.Err() != nil {
			return Element{}, fmt.Errorf("%q is not on the screen (last: %v)", pattern, err)
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// TapOn waits for an element and touches its centre.
func (d Device) TapOn(ctx context.Context, pattern string, wait time.Duration) error {
	e, err := d.Find(ctx, pattern, wait)
	if err != nil {
		return err
	}
	c := e.Bounds.Min.Add(e.Bounds.Max).Div(2)
	return d.Tap(ctx, c.X, c.Y)
}
