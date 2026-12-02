package camera

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/llehouerou/oiko/bridge"
	"github.com/llehouerou/oiko/internal/camera/cameratest"
	"github.com/llehouerou/oiko/internal/history"
	"github.com/llehouerou/oiko/internal/home"
)

// plain is a Bridge without cameras.
type plain struct{}

func (plain) Send(context.Context, string, string, map[string]any, time.Duration) error { return nil }

// recorder keeps what Cameras record in their History.
type recorder struct {
	liveViews chan history.LiveView
	pictures  chan history.TakenPicture
}

func (r recorder) LiveView(v history.LiveView)         { r.liveViews <- v }
func (r recorder) TakenPicture(p history.TakenPicture) { r.pictures <- p }

// cameras are the cameras of a Home without Devices, and what they
// recorded.
func cameras(t *testing.T) (*home.Home, *Cameras, recorder) {
	t.Helper()
	h := home.New(nil)
	rec := recorder{make(chan history.LiveView, 10), make(chan history.TakenPicture, 10)}
	return h, New(h, rec), rec
}

func TestALiveViewIsRecordedWithWhoWatchedOnceItEnds(t *testing.T) {
	h, c, rec := cameras(t)
	recorded := rec.liveViews
	cam, _ := cameratest.Attach(t, h, "arlo", &cameratest.Bridge{URL: cameratest.New(t).URL()})
	alice := home.Origin{Person: "alice"}
	before := time.Now()

	l, err := c.Watch(context.Background(), cam, alice)
	if err != nil {
		t.Fatal(err)
	}
	if l.ContentType != `video/mp4; codecs="avc1.42001F"` || !l.Until.IsZero() {
		t.Errorf("content type %q, until %v; want H.264 without a time limit", l.ContentType, l.Until)
	}
	watching(t, l.v)
	select {
	case v := <-recorded:
		t.Fatalf("recorded while watched: %+v", v)
	default:
	}
	l.Close()
	l.Close()

	v := <-recorded
	if v.Target != cam || v.Origin != alice || v.Start.Before(before) || v.End.Before(v.Start) {
		t.Errorf("recorded %+v, want the camera's, by Alice, after %v", v, before)
	}
	if len(recorded) != 0 {
		t.Error("recorded more than once")
	}
}

func TestALiveViewOfACameraOnBatteryEndsInTime(t *testing.T) {
	liveViewFor = 300 * time.Millisecond
	t.Cleanup(func() { liveViewFor = 5 * time.Minute })
	h, c, _ := cameras(t)
	cam, _ := cameratest.Attach(t, h, "arlo", &cameratest.Bridge{URL: cameratest.New(t).URL()}, cameratest.Battery)

	l, err := c.Watch(context.Background(), cam, home.Origin{})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if time.Until(l.Until) > liveViewFor {
		t.Errorf("until %v, want within %v", l.Until, liveViewFor)
	}
	done := make(chan struct{})
	go func() { l.WriteTo(newSink()); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the Live view went on past its time")
	}
}

func TestALiveViewIsRefusedWhenThereIsNone(t *testing.T) {
	h, c, _ := cameras(t)
	cam, _ := cameratest.Attach(t, h, "arlo", &cameratest.Bridge{URL: cameratest.New(t).URL()})
	other, _ := cameratest.Attach(t, h, "z2m", plain{})
	asleep, _ := cameratest.Attach(t, h, "cloud", &cameratest.Bridge{Err: errors.New(`Get "https://media.example/secret": timeout`)})
	away, port := cameratest.Attach(t, h, "away", &cameratest.Bridge{URL: cameratest.New(t).URL()})
	port.SetOnline(false)

	for target, want := range map[home.Target]error{
		home.TargetDevice(cam.Device(), "occupancy"): home.ErrNotFound,
		home.TargetDevice("unknown", "camera"):       home.ErrNotFound,
		other:                                        home.ErrNotFound,
		away:                                         home.ErrBridgeOffline,
		asleep:                                       ErrNoAnswer,
	} {
		_, err := c.Watch(context.Background(), target, home.Origin{})
		if !errors.Is(err, want) {
			t.Errorf("%s: %v, want %v", target, err, want)
		}
		if err != nil && strings.Contains(err.Error(), "secret") {
			t.Errorf("%s: tells what the Bridge said: %v", target, err)
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.Watch(ctx, cam, home.Origin{}); !errors.Is(err, context.Canceled) {
		t.Errorf("for whoever left: %v, want context.Canceled", err)
	}
}

func TestAPictureIsKeptAMinute(t *testing.T) {
	h, c, _ := cameras(t)
	b := &cameratest.Bridge{}
	cam, _ := cameratest.Attach(t, h, "arlo", b)

	for range 2 {
		pic, err := c.Picture(context.Background(), cam)
		if err != nil || string(pic.Data) != "jpeg of cam1/camera" || pic.ContentType != "image/jpeg" || !pic.Taken.Equal(cameratest.Taken) {
			t.Fatalf("Picture: %+v, %v", pic, err)
		}
	}
	if n := b.Pictures.Load(); n != 1 {
		t.Errorf("the Bridge was asked %d times, want once", n)
	}

	// Kept for no time, a Picture is asked of the Bridge each time.
	pictureFor = 0
	t.Cleanup(func() { pictureFor = time.Minute })
	other := &cameratest.Bridge{}
	cam, _ = cameratest.Attach(t, h, "other", other)
	c.Picture(context.Background(), cam)
	c.Picture(context.Background(), cam)
	if n := other.Pictures.Load(); n != 2 {
		t.Errorf("kept for no time, the Bridge was asked %d times, want twice", n)
	}
}

func TestAPictureIsRefusedWhenThereIsNone(t *testing.T) {
	h, c, _ := cameras(t)
	cam, _ := cameratest.Attach(t, h, "arlo", &cameratest.Bridge{})
	other, _ := cameratest.Attach(t, h, "z2m", plain{})
	failing := &cameratest.Bridge{Err: errors.New(`Get "https://media.example/secret": timeout`)}
	asleep, _ := cameratest.Attach(t, h, "cloud", failing)
	away, port := cameratest.Attach(t, h, "away", &cameratest.Bridge{})
	port.SetOnline(false)

	for target, want := range map[home.Target]error{
		home.TargetDevice(cam.Device(), "occupancy"): home.ErrNotFound,
		home.TargetDevice(cam.Device(), ""):          home.ErrNotFound,
		home.TargetDevice("unknown", "camera"):       home.ErrNotFound,
		other:                                        home.ErrNotFound,
		away:                                         home.ErrBridgeOffline,
		asleep:                                       ErrNoAnswer,
	} {
		_, err := c.Picture(context.Background(), target)
		if !errors.Is(err, want) {
			t.Errorf("%s: %v, want %v", target, err, want)
		}
		if err != nil && strings.Contains(err.Error(), "secret") {
			t.Errorf("%s: tells what the Bridge said: %v", target, err)
		}
	}
	c.Picture(context.Background(), asleep)
	if n := failing.Pictures.Load(); n != 2 {
		t.Errorf("a failure was kept: the Bridge was asked %d times, want twice", n)
	}
}

func TestRecordingsAreListedNewestFirstWithinTheRange(t *testing.T) {
	h, c, _ := cameras(t)
	at := func(m int) time.Time { return cameratest.Taken.Add(time.Duration(m) * time.Minute) }
	cam, _ := cameratest.Attach(t, h, "arlo", cameratest.NewRecorder(t, []bridge.Recording{
		{ID: "a", Start: at(0)}, {ID: "c", Start: at(20)}, {ID: "b", Start: at(10)}, {ID: "late", Start: at(120)},
	}))

	rs, err := c.Recordings(context.Background(), cam, at(0), at(60))
	if err != nil || len(rs) != 3 || rs[0].ID != "c" || rs[1].ID != "b" || rs[2].ID != "a" {
		t.Errorf("%+v, %v; want c, b, a", rs, err)
	}
}

func TestAListingKeepsTheNewestRecordings(t *testing.T) {
	h, c, _ := cameras(t)
	var list []bridge.Recording
	for i := range maxRecordings + 5 {
		list = append(list, bridge.Recording{ID: fmt.Sprint(i), Start: cameratest.Taken.Add(time.Duration(i) * time.Second)})
	}
	cam, _ := cameratest.Attach(t, h, "arlo", cameratest.NewRecorder(t, list))
	rs, err := c.Recordings(context.Background(), cam, cameratest.Taken, cameratest.Taken.Add(time.Hour))
	if err != nil || len(rs) != maxRecordings || rs[0].ID != fmt.Sprint(maxRecordings+4) {
		t.Errorf("%d Recordings from %+v, %v; want the %d newest", len(rs), rs[0], err, maxRecordings)
	}
}

func TestARecordingIsReadAsItsBridgeAnswers(t *testing.T) {
	h, c, _ := cameras(t)
	cam, _ := cameratest.Attach(t, h, "arlo", cameratest.NewRecorder(t, nil))

	resp, err := c.RecordingMedia(context.Background(), cam, "r1", bridge.Video, http.Header{"Range": {"bytes=100-199"}})
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent || !bytes.Equal(body, cameratest.Video[100:200]) {
		t.Errorf("range: %d %q", resp.StatusCode, body)
	}
	for id, want := range map[string]error{"gone": home.ErrNotFound, "expired": ErrNoAnswer} {
		if _, err := c.RecordingMedia(context.Background(), cam, id, bridge.Video, http.Header{}); !errors.Is(err, want) || strings.Contains(err.Error(), "secret") {
			t.Errorf("%s: %v, want %v", id, err, want)
		}
	}
}

func TestRecordingsAreRefusedWhenThereAreNone(t *testing.T) {
	h, c, _ := cameras(t)
	cam, _ := cameratest.Attach(t, h, "arlo", cameratest.NewRecorder(t, nil))
	other, _ := cameratest.Attach(t, h, "cams", &cameratest.Bridge{})
	failing := cameratest.NewRecorder(t, nil)
	failing.Err = errors.New(`Get "https://media.example/secret": timeout`)
	asleep, _ := cameratest.Attach(t, h, "cloud", failing)
	away, port := cameratest.Attach(t, h, "away", cameratest.NewRecorder(t, nil))
	port.SetOnline(false)

	for target, want := range map[home.Target]error{
		home.TargetDevice(cam.Device(), "occupancy"): home.ErrNotFound,
		other:  home.ErrNotFound,
		away:   home.ErrBridgeOffline,
		asleep: ErrNoAnswer,
	} {
		_, err := c.Recordings(context.Background(), target, time.Time{}, time.Now())
		_, errMedia := c.RecordingMedia(context.Background(), target, "r1", bridge.Thumbnail, http.Header{})
		for _, err := range []error{err, errMedia} {
			if !errors.Is(err, want) || strings.Contains(err.Error(), "secret") {
				t.Errorf("%s: %v, want %v", target, err, want)
			}
		}
	}
}

func TestTheVideoIsTheRecordingStartedAtItsEvent(t *testing.T) {
	h, c, _ := cameras(t)
	start := cameratest.Taken
	cam, _ := cameratest.Attach(t, h, "arlo", cameratest.NewRecorder(t, []bridge.Recording{
		{ID: "early", Start: start.Add(-time.Minute)}, {ID: "near", Start: start.Add(-3 * time.Second)}, {ID: "this", Start: start.Add(time.Second)},
	}))

	resp, err := c.Video(context.Background(), cam, start)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.Request.URL.Path != "/this/video" {
		t.Errorf("read %s, want this Recording's video", resp.Request.URL.Path)
	}
	// None started at its time: the minute-old one is not taken for it.
	if _, err := c.Video(context.Background(), cam, start.Add(-30*time.Second)); !errors.Is(err, home.ErrNotFound) {
		t.Errorf("no Recording at its time: %v, want ErrNotFound", err)
	}
}

func TestATakenPictureIsRecordedAndServedAgainForAMinute(t *testing.T) {
	h, c, rec := cameras(t)
	b := &cameratest.Bridge{}
	cam, _ := cameratest.Attach(t, h, "arlo", b)
	assistant := home.Origin{Program: "assistant"}
	before := time.Now()

	for range 2 {
		pic, err := c.TakePicture(context.Background(), cam, assistant)
		if err != nil || string(pic.Data) != "new jpeg of cam1/camera" || pic.ContentType != "image/jpeg" || !pic.Taken.Equal(cameratest.TakenNow) {
			t.Fatalf("TakePicture: %+v, %v", pic, err)
		}
	}
	if n := b.Takes.Load(); n != 1 {
		t.Errorf("the camera took %d Pictures, want one", n)
	}
	if p := <-rec.pictures; p.Target != cam || p.Origin != assistant || p.Time.Before(before) {
		t.Errorf("recorded %+v, want the camera's, by the assistant, after %v", p, before)
	}
	if len(rec.pictures) != 0 {
		t.Error("the Picture served again was recorded")
	}

	// Past takenFor, the camera takes another.
	takenFor = 0
	t.Cleanup(func() { takenFor = time.Minute })
	c.TakePicture(context.Background(), cam, assistant)
	if n, recorded := b.Takes.Load(), len(rec.pictures); n != 2 || recorded != 1 {
		t.Errorf("past takenFor: %d taken, %d recorded; want another of each", n, recorded)
	}
}

// stuck is a camera that never takes the Picture it is asked for.
type stuck struct{ cameratest.Bridge }

func (*stuck) TakePicture(ctx context.Context, _, _ string) (bridge.Picture, error) {
	<-ctx.Done()
	return bridge.Picture{}, ctx.Err()
}

func TestATakenPictureIsRefusedWhenThereIsNone(t *testing.T) {
	takingFor = 100 * time.Millisecond
	t.Cleanup(func() { takingFor = 30 * time.Second })
	h, c, rec := cameras(t)
	cam, _ := cameratest.Attach(t, h, "arlo", &cameratest.Bridge{})
	other, _ := cameratest.Attach(t, h, "z2m", plain{})
	failing := &cameratest.Bridge{Err: errors.New(`Get "https://media.example/secret": timeout`)}
	asleep, _ := cameratest.Attach(t, h, "cloud", failing)
	never, _ := cameratest.Attach(t, h, "slow", &stuck{})
	away, port := cameratest.Attach(t, h, "away", &cameratest.Bridge{})
	port.SetOnline(false)

	for target, want := range map[home.Target]error{
		home.TargetDevice(cam.Device(), "occupancy"): home.ErrNotFound,
		home.TargetDevice("unknown", "camera"):       home.ErrNotFound,
		other:                                        home.ErrNotFound,
		away:                                         home.ErrBridgeOffline,
		asleep:                                       ErrNoAnswer,
		never:                                        ErrNoAnswer,
	} {
		_, err := c.TakePicture(context.Background(), target, home.Origin{})
		if !errors.Is(err, want) {
			t.Errorf("%s: %v, want %v", target, err, want)
		}
		if err != nil && strings.Contains(err.Error(), "secret") {
			t.Errorf("%s: tells what the Bridge said: %v", target, err)
		}
	}
	c.TakePicture(context.Background(), asleep, home.Origin{})
	if n := failing.Takes.Load(); n != 2 {
		t.Errorf("a failure was kept: the camera was asked %d times, want twice", n)
	}
	if len(rec.pictures) != 0 {
		t.Errorf("recorded %d Pictures, none taken", len(rec.pictures))
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.TakePicture(ctx, never, home.Origin{}); !errors.Is(err, context.Canceled) {
		t.Errorf("for whoever left: %v, want context.Canceled", err)
	}
}
