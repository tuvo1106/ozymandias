package autodiscovery

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tuvo1106/ozymandias/internal/agent/collector"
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
// whose id starts with stuck ("" for any).
type hangs struct {
	*lister
	stuck string
}

func (h hangs) Inspect(ctx context.Context, id string) (dockerapi.ContainerJSON, error) {
	if strings.HasPrefix(id, h.stuck) {
		<-ctx.Done()
		return dockerapi.ContainerJSON{}, ctx.Err()
	}
	return h.lister.Inspect(ctx, id)
}

// Every inspect hangs, more of them than run at once: the sync still ends by
// itself, not because its caller gave up, with every check running.
func TestSync_AHangingDaemonDoesNotStopChecks(t *testing.T) {
	d, api, s, _, _ := setup(t, Options{Interval: 100 * time.Millisecond})
	d.opts.API = hangs{api, ""}
	const n = 24
	var list []dockerapi.Container
	for i := range n {
		id := fmt.Sprintf("a%02d", i)
		list = append(list, container(id, id, map[string]string{"ozy.check.probe.host": "h"}))
	}
	api.set(list, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	d.Sync(ctx)
	if ctx.Err() != nil {
		t.Fatal("the sync ended only when its caller gave up")
	}
	if got := s.names(); len(got) != n {
		t.Fatalf("%d checks running, want all %d", len(got), n)
	}
}

// Seven containers' inspects hang, one fewer than run at once: the sixteen
// others are still answered.
func TestSync_HangingInspectsDoNotStarveOtherContainers(t *testing.T) {
	d, api, s, _, _ := setup(t, Options{Interval: 2 * time.Second})
	d.opts.API = hangs{api, "a"}
	var list []dockerapi.Container
	images := map[string]string{}
	add := func(id string) {
		ct := container(id, id, map[string]string{"ozy.check.probe.host": "h"})
		list = append(list, ct)
		images[ct.ID] = "myapp:1.2"
	}
	for i := range 7 {
		add(fmt.Sprintf("a%d", i))
	}
	for i := range 16 {
		add(fmt.Sprintf("b%02d", i))
	}
	api.set(list, nil)
	api.inspectSays(images, nil)
	d.Sync(context.Background())
	for i := range 16 {
		wantImage(t, tagsOf(t, s, fmt.Sprintf("probe:b%02d", i)), "myapp", "1.2")
	}
}

// Labels that do not make a check are not tried again until they change, so
// they must not cost an inspect every sync either.
func TestSync_AFailedCheckIsNotInspectedEverySync(t *testing.T) {
	d, api, s, _, _ := setup(t, Options{})
	api.set([]dockerapi.Container{container("a1", "web", map[string]string{"ozy.check.probe.nosuch": "x"})}, nil)
	d.Sync(context.Background())
	if got := s.names(); len(got) != 0 {
		t.Fatalf("running %v: the setting was meant to be refused", got)
	}
	n := api.inspected()
	d.Sync(context.Background())
	if api.inspected() != n {
		t.Fatal("a check that cannot be built was inspected again")
	}
}

// Two checks on one container ask the daemon once.
func TestSync_AContainerIsInspectedOnceForAllItsChecks(t *testing.T) {
	d, api, _, _, _ := setup(t, Options{})
	d.opts.Checks = collector.Registry{"probe": checks["probe"], "other": checks["probe"]}
	api.set([]dockerapi.Container{container("a1", "web", map[string]string{"ozy.check.probe.host": "h", "ozy.check.other.host": "h"})}, nil)
	d.Sync(context.Background())
	if len(d.running) != 2 || api.inspected() != 1 {
		t.Fatalf("%d checks after %d inspects, want 2 after 1", len(d.running), api.inspected())
	}
}

// Built on the list's name while inspects fail, then renamed after the tag
// moved, inspects still failing: the name it had is kept over the list's id.
func TestSync_ARebuildKeepsAGuessOverAnImageID(t *testing.T) {
	d, api, s, _, _ := setup(t, Options{})
	ct, images := moved("web")
	id := ct.Image
	ct.Image = "myapp:1.2"
	api.set([]dockerapi.Container{ct}, nil)
	api.inspectSays(nil, errors.New("daemon busy"))
	d.Sync(context.Background())
	ct.Image, ct.Names = id, []string{"/web2"}
	api.set([]dockerapi.Container{ct}, nil)
	d.Sync(context.Background())
	wantImage(t, tagsOf(t, s, "probe:web2"), "myapp", "1.2")

	// It is still a guess, so the daemon's answer is still wanted.
	n := api.inspected()
	api.inspectSays(images, nil)
	d.Sync(context.Background())
	if api.inspected() != n+1 {
		t.Fatal("the kept guess was taken for an answer")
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
