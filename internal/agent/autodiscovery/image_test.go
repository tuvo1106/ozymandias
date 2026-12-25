package autodiscovery

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tuvo1106/ozymandias/internal/agent/collector/dockerapi"
)

// moved is a container whose image tag was moved to a new build while it ran:
// the list gives the image id, and only the inspect the reference.
func moved(name string) (dockerapi.Container, map[string]string) {
	ct := container("a1", name, map[string]string{"ozy.check.probe.host": "h"})
	ct.Image = "sha256:" + strings.Repeat("ab", 32)
	return ct, map[string]string{ct.ID: "myapp:1.2"}
}

func wantImage(t *testing.T, tags []string, name, tag string) {
	t.Helper()
	var got []string
	for _, x := range tags {
		if strings.HasPrefix(x, "image_") {
			got = append(got, x)
		}
	}
	var want []string
	if name != "" {
		want = append(want, "image_name:"+name)
	}
	if tag != "" {
		want = append(want, "image_tag:"+tag)
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Fatalf("image tags %v, want %v", got, want)
	}
}

func TestSync_ImageTagsAreTheReferenceTheContainerWasStartedFrom(t *testing.T) {
	d, api, s, _, _ := setup(t, Options{})
	ct, images := moved("web")
	api.set([]dockerapi.Container{ct}, nil)
	api.inspectSays(images, nil)
	d.Sync(context.Background())
	wantImage(t, tagsOf(t, s, "probe:web"), "myapp", "1.2")

	// A rename rebuilds the check, and must not fall back to the list's id.
	ct.Names = []string{"/web2"}
	api.set([]dockerapi.Container{ct}, nil)
	d.Sync(context.Background())
	wantImage(t, tagsOf(t, s, "probe:web2"), "myapp", "1.2")

	n := api.inspected()
	for range 3 {
		d.Sync(context.Background())
	}
	if api.inspected() != n {
		t.Fatalf("a settled check was inspected %d more times", api.inspected()-n)
	}
}

// A failed inspect must not cost the check: it runs with the list's image, says
// so once, and is corrected when the daemon answers.
func TestSync_AFailedInspectStartsTheCheckAndIsCorrected(t *testing.T) {
	d, api, s, logs, _ := setup(t, Options{})
	ct, images := moved("web")
	api.set([]dockerapi.Container{ct}, nil)
	api.inspectSays(nil, errors.New("daemon busy"))
	d.Sync(context.Background())
	first := s.get("probe:web")
	if first == nil {
		t.Fatal("no check while the inspect fails")
	}
	if slices.Contains(tagsOf(t, s, "probe:web"), "image_name:myapp") {
		t.Fatal("the reference is known without an inspect: this tests nothing")
	}
	d.Sync(context.Background())
	if s.get("probe:web") != first {
		t.Fatal("the check was rebuilt although nothing was learned")
	}
	if n := strings.Count(logs.String(), "daemon busy"); n != 1 {
		t.Fatalf("the failure was logged %d times, want once:\n%s", n, logs)
	}

	api.inspectSays(images, nil)
	d.Sync(context.Background())
	wantImage(t, tagsOf(t, s, "probe:web"), "myapp", "1.2")
	if got := s.names(); len(got) != 1 {
		t.Fatalf("running %v, want the one check", got)
	}
	n := api.inspected()
	d.Sync(context.Background())
	if api.inspected() != n {
		t.Fatal("still inspected after the image was learned")
	}
}

// When the late answer is what the list said, the running check is left alone.
func TestSync_AGuessThatWasRightDoesNotRestartTheCheck(t *testing.T) {
	d, api, s, _, _ := setup(t, Options{})
	api.set([]dockerapi.Container{container("a1", "web", map[string]string{"ozy.check.probe.host": "h"})}, nil)
	api.inspectSays(nil, errors.New("daemon busy"))
	d.Sync(context.Background())
	first := s.get("probe:web")
	api.inspectSays(nil, nil)
	d.Sync(context.Background())
	if first == nil || s.get("probe:web") != first {
		t.Fatal("the check was restarted for the same image")
	}
	n := api.inspected()
	d.Sync(context.Background())
	if api.inspected() != n {
		t.Fatal("still inspected after the guess was confirmed")
	}
}

// hangs is a daemon that lists containers but never answers an inspect.
type hangs struct{ *lister }

func (hangs) Inspect(ctx context.Context, _ string) (dockerapi.ContainerJSON, error) {
	<-ctx.Done()
	return dockerapi.ContainerJSON{}, ctx.Err()
}

func TestSync_AHangingDaemonDelaysASyncByOneIntervalInAll(t *testing.T) {
	d, api, s, _, _ := setup(t, Options{Interval: 100 * time.Millisecond})
	d.opts.API = hangs{api}
	var list []dockerapi.Container
	for _, id := range []string{"a1", "b2", "c3", "d4"} {
		list = append(list, container(id, id, map[string]string{"ozy.check.probe.host": "h"}))
	}
	api.set(list, nil)
	done := make(chan struct{})
	go func() { d.Sync(context.Background()); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("a sync waits on the daemon without a bound")
	}
	if got := s.names(); len(got) != 4 {
		t.Fatalf("running %v, want all four checks", got)
	}
}

// An inspect that answers without an image says nothing: the list's stands.
func TestSync_AnInspectWithoutAnImageKeepsTheLists(t *testing.T) {
	d, api, s, _, _ := setup(t, Options{})
	ct := container("a1", "web", map[string]string{"ozy.check.probe.host": "h"})
	api.set([]dockerapi.Container{ct}, nil)
	api.inspectSays(map[string]string{ct.ID: ""}, nil)
	d.Sync(context.Background())
	wantImage(t, tagsOf(t, s, "probe:web"), "redis", "7")
}
