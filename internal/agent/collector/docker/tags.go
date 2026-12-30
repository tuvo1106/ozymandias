package docker

import (
	"regexp"

	"github.com/tuvo1106/ozymandias/internal/agent/collector/dockerapi"
)

// Labels the collector reads. Compose sets the first two on every container
// it creates; the third is ours, for a service name compose cannot express.
const (
	LabelComposeProject = "com.docker.compose.project"
	LabelComposeService = "com.docker.compose.service"
	LabelService        = "ozy.service"
)

// Rewrite renames containers whose name matches Match to Replace, a Go regexp template, before it
// becomes a tag. The whole name is replaced: `^judge-` with `judge` turns judge-8f3a into judge.
//
// It is for many short-lived containers. A rewritten one also loses its container_id tag, which
// would keep the series apart.
type Rewrite struct {
	Match   *regexp.Regexp
	Replace string
}

// tagger turns a container's identity into tags.
type tagger struct {
	rewrites []Rewrite
	cap      *NameCap
}

// tags returns a container's tags. An empty value is left out rather than sent as "key:".
func (t tagger) tags(name, id, image string, labels map[string]string) []string {
	out := make([]string, 0, 8)
	add := func(k, v string) {
		if v != "" {
			out = append(out, k+":"+v)
		}
	}
	dropID := false
	for _, r := range t.rewrites {
		if m := r.Match.FindStringSubmatchIndex(name); m != nil {
			// An empty replacement would leave neither name nor id.
			if n := string(r.Match.ExpandString(nil, r.Replace, name, m)); n != "" {
				name, dropID = n, true
			}
			break
		}
	}
	if !dropID && name != "" {
		if n := t.cap.Admit(name); n != name {
			name, dropID = n, true
		}
	}
	add("container_name", name)
	if !dropID {
		add("container_id", dockerapi.ShortID(id))
	}
	img, tag := dockerapi.ParseImage(image)
	add("image_name", img)
	add("image_tag", tag)
	project, svc := labels[LabelComposeProject], labels[LabelComposeService]
	add("compose_project", project)
	add("compose_service", svc)
	switch {
	case labels[LabelService] != "":
		add("service", labels[LabelService])
	case project != "" && svc != "":
		add("service", project+"-"+svc)
	}
	return out
}

// Tags returns the tags the collector puts on a container's metrics, for other components that
// report about a container (autodiscovery tags a check it started for one the same way, so its
// metrics join the container's on a dashboard).
func Tags(c dockerapi.Container, rewrites []Rewrite, nameCap *NameCap) []string {
	return tagger{rewrites: rewrites, cap: nameCap}.tags(c.Name(), c.ID, c.Image, c.Labels)
}
