package android

import (
	"context"
	"os"
	"testing"
	"time"

	"plexlab/internal/frame"
)

// With PLEXLAB_VIDEO set to the address of a lab film (as the emulator sees
// it) this plays it in the emulator's browser and reads the second from the
// screen. It shows that the pictures of any app can be checked this way.
func TestReadsVideoFromScreen(t *testing.T) {
	url := os.Getenv("PLEXLAB_VIDEO")
	if url == "" {
		t.Skip("PLEXLAB_VIDEO is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	d := Open("phone")
	if _, err := d.Shell(ctx, "am start -a android.intent.action.VIEW -d '"+url+"' com.android.chrome"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 4; i++ { // Chrome's first start
		d.TapOn(ctx, `^(use without an account|no thanks|got it|accept.*continue)$`, 4*time.Second)
	}
	d.TapOn(ctx, `^play$`, 4*time.Second)
	var got []int
	for i := 0; i < 20 && len(got) < 2; i++ {
		img, err := d.Screen(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if s, err := frame.Find(img); err == nil && (len(got) == 0 || s > got[len(got)-1]) {
			got = append(got, s)
		}
		time.Sleep(2 * time.Second)
	}
	if len(got) < 2 || got[0] > 180 {
		t.Fatalf("read the seconds %v", got)
	}
	t.Logf("read the seconds %v", got)
}
