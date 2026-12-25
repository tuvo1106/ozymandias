package autodiscovery

import (
	"context"
	"errors"
	"fmt"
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

	// A rename rebuilds the check. The reference is known by now, so a daemon
	// that does not answer must not cost the check its tags.
	ct.Names = []string{"/web2"}
	api.set([]dockerapi.Container{ct}, nil)
	api.inspectSays(nil, errors.New("daemon busy"))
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

// hangs is a daemon that lists containers but never answers an inspect of one
// whose id starts with stuck ("" for any). It records each inspect's deadline.
type hangs struct {
	*lister
	stuck     string
	deadlines []time.Time
}

func (h *hangs) Inspect(ctx context.Context, id string) (dockerapi.ContainerJSON, error) {
	dl, _ := ctx.Deadline()
	h.deadlines = append(h.deadlines, dl)
	if strings.HasPrefix(id, h.stuck) {
		<-ctx.Done()
	}
	if err := ctx.Err(); err != nil {
		return dockerapi.ContainerJSON{}, err
	}
	return h.lister.Inspect(ctx, id)
}

// Every inspect hangs: the sync still ends, with every check running. The last
// inspects have one deadline between them, the sync's, not each its own.
func TestSync_AHangingDaemonDelaysASyncByOneIntervalInAll(t *testing.T) {
	d, api, s, _, _ := setup(t, Options{Interval: 100 * time.Millisecond})
	h := &hangs{lister: api}
	d.opts.API = h
	const n = 25 // more than the ten tenths of a sync's budget
	var list []dockerapi.Container
	for i := range n {
		id := fmt.Sprintf("a%02d", i)
		list = append(list, container(id, id, map[string]string{"ozy.check.probe.host": "h"}))
	}
	api.set(list, nil)
	d.Sync(context.Background())
	if got := s.names(); len(got) != n {
		t.Fatalf("%d checks running, want all %d", len(got), n)
	}
	if a, b := h.deadlines[n-2], h.deadlines[n-1]; a.IsZero() || !a.Equal(b) {
		t.Fatalf("the last two inspects' deadlines are %v and %v, want the sync's for both", a, b)
	}
}

// One container's inspect hangs: the one sorted after it is still answered.
func TestSync_AHangingInspectDoesNotStarveTheNextContainer(t *testing.T) {
	d, api, s, _, _ := setup(t, Options{Interval: 5 * time.Second})
	d.opts.API = &hangs{lister: api, stuck: "a0"}
	web, images := moved("web") // id a1…
	stuck := container("a0", "stuck", map[string]string{"ozy.check.probe.host": "h"})
	api.set([]dockerapi.Container{stuck, web}, nil)
	api.inspectSays(images, nil)
	d.Sync(context.Background())
	wantImage(t, tagsOf(t, s, "probe:web"), "myapp", "1.2")
	if s.get("probe:stuck") == nil {
		t.Fatal("no check for the container whose inspect hangs")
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
