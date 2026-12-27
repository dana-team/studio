// Package imagebuild builds app images with image-builder-operator's
// ImageBuild, through capp-backend as the user (spec D9).
//
// The ImageBuild's spec names the app's repository and revision; a build
// starts only on a rebuild request. Each request pushes the output
// repository tagged with the commit it builds, so the latest image tells
// which revision it is.
package imagebuild

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/dana-team/capp-backend/pkg/api/imagebuilds"

	"github.com/dana-team/studio/internal/cappbackend"
	"github.com/dana-team/studio/internal/ports"
	"github.com/dana-team/studio/internal/registry"
)

func init() {
	registry.Register("builder", "imagebuild", func(d registry.Deps, _ yaml.Node) (ports.Builder, error) {
		return New(d.Backend), nil
	})
}

// Condition types of image-builder-operator. Its constants live in its
// internal package, so they are repeated here.
const (
	condReady          = "Ready"
	condBuildSucceeded = "BuildSucceeded"
)

// rebuildRetries bounds the wait for an earlier rebuild request: capp-backend
// refuses a new tag until the operator has taken the pending one.
var rebuildRetries = []time.Duration{time.Second, 2 * time.Second, 4 * time.Second}

// Builder implements ports.Builder. The ImageBuild is named after the app.
type Builder struct{ backend *cappbackend.Client }

func New(backend *cappbackend.Client) *Builder { return &Builder{backend: backend} }

// Check refuses an ImageBuild of the app's name that pushes another image.
func (b *Builder) Check(ctx context.Context, c ports.Caller, s ports.BuildSpec) error {
	_, err := b.existing(ctx, c, s)
	return err
}

// existing returns the app's ImageBuild (nil when there is none), or
// ErrNameTaken when the one of that name is not this app's.
func (b *Builder) existing(ctx context.Context, c ports.Caller, s ports.BuildSpec) (*view, error) {
	resp, err := b.backend.GetImageBuild(ctx, c, s.Ref.Cluster, s.Ref.Namespace, s.Ref.App)
	if cappbackend.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	v, err := decode(resp)
	if err != nil {
		return nil, err
	}
	if repository(v.Spec.Output.Image) != repository(s.OutputImage) {
		return nil, fmt.Errorf("%w: ImageBuild %s exists and pushes %s, not this app's image", ports.ErrNameTaken, s.Ref.App, v.Spec.Output.Image)
	}
	return &v, nil
}

// Ensure points the app's ImageBuild at s.Revision, creating it when there
// is none, then asks for a build tagged with the revision. A revision whose
// image is already built is not built again.
func (b *Builder) Ensure(ctx context.Context, c ports.Caller, s ports.BuildSpec) error {
	req := imagebuilds.Request{Name: s.Ref.App, Spec: imagebuilds.Spec{
		Source: imagebuilds.Source{Type: "Git", Git: imagebuilds.GitSource{
			URL: s.GitURL, Revision: s.Revision, CloneSecret: s.CloneSecret}},
		BuildFile: imagebuilds.BuildFile{Mode: "Present"},
		Output:    imagebuilds.Output{Image: repository(s.OutputImage), PushSecret: s.PushSecret},
	}}
	_, err := b.backend.CreateImageBuild(ctx, c, s.Ref.Cluster, s.Ref.Namespace, req)
	if cappbackend.IsConflict(err) {
		var built bool
		if built, err = b.update(ctx, c, s, req); built {
			return err
		}
	}
	if err != nil {
		return err
	}
	return b.rebuild(ctx, c, s)
}

// update replaces the existing ImageBuild's spec and reports whether its
// latest image is already s.Revision's.
func (b *Builder) update(ctx context.Context, c ports.Caller, s ports.BuildSpec, req imagebuilds.Request) (bool, error) {
	ib, err := b.existing(ctx, c, s)
	if err != nil {
		return false, err
	}
	if ib == nil {
		return false, fmt.Errorf("ImageBuild %s was deleted while publishing; publish again", s.Ref.App)
	}
	if _, err := b.backend.UpdateImageBuild(ctx, c, s.Ref.Cluster, s.Ref.Namespace, s.Ref.App, req); err != nil {
		return false, err
	}
	return tagOf(ib.Status.LatestImage) == s.Revision, nil
}

// rebuild requests the build of s.Revision, waiting briefly while an earlier
// request is still pending.
func (b *Builder) rebuild(ctx context.Context, c ports.Caller, s ports.BuildSpec) error {
	for i := 0; ; i++ {
		err := b.backend.RebuildImageBuild(ctx, c, s.Ref.Cluster, s.Ref.Namespace, s.Ref.App, s.Revision)
		if !cappbackend.IsConflict(err) || i == len(rebuildRetries) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(rebuildRetries[i]):
		}
	}
}

// Remove deletes the app's ImageBuild. One of the app's name that pushes
// another image is not this app's and is left alone.
func (b *Builder) Remove(ctx context.Context, c ports.Caller, s ports.BuildSpec) error {
	ib, err := b.existing(ctx, c, s)
	if ib == nil && (err == nil || errors.Is(err, ports.ErrNameTaken)) {
		return nil
	}
	if err != nil {
		return err
	}
	err = b.backend.DeleteImageBuild(ctx, c, s.Ref.Cluster, s.Ref.Namespace, s.Ref.App)
	if cappbackend.IsNotFound(err) {
		return nil
	}
	return err
}

// Status reports the build of the revision the spec names: succeeded once
// the latest image carries its tag. Otherwise the phase comes from the
// operator's conditions, which describe its last build run, whatever
// revision that built; a failure carries the time it happened.
func (b *Builder) Status(ctx context.Context, c ports.Caller, ref ports.RepoRef) (ports.BuildStatus, error) {
	resp, err := b.backend.GetImageBuild(ctx, c, ref.Cluster, ref.Namespace, ref.App)
	if err != nil {
		return ports.BuildStatus{}, err
	}
	v, err := decode(resp)
	if err != nil {
		return ports.BuildStatus{}, err
	}
	st := ports.BuildStatus{Revision: v.Spec.Source.Git.Revision, LatestImage: v.Status.LatestImage}
	if st.Revision != "" && tagOf(v.Status.LatestImage) == st.Revision {
		st.Phase, st.Message, st.Observed = ports.BuildSucceeded, "built", true
		return st, nil
	}
	if ready := v.condition(condReady); ready != nil && ready.Status == "False" {
		// The ImageBuild cannot build at all: no build policy, a bad output image…
		st.Phase, st.Message, st.Observed = ports.BuildFailed, ready.Message, true
		return st, nil
	}
	run := v.condition(condBuildSucceeded)
	switch {
	case run == nil || run.Status == "True":
		// No build yet, or the last one built another revision.
		st.Phase, st.Message = ports.BuildPending, "waiting for the build to start"
	case run.Status == "False":
		st.Phase, st.Message, st.Observed = ports.BuildFailed, run.Message, true
		st.Since, _ = time.Parse(time.RFC3339, run.LastTransitionTime)
	default:
		st.Phase, st.Message, st.Observed = ports.BuildBuilding, run.Message, true
	}
	return st, nil
}

// view is the part of an ImageBuild response studio reads. capp-backend
// returns spec and status as free-form objects.
type view struct {
	Spec struct {
		Source struct {
			Git struct {
				Revision string `json:"revision"`
			} `json:"git"`
		} `json:"source"`
		Output struct {
			Image string `json:"image"`
		} `json:"output"`
	}
	Status struct {
		LatestImage string      `json:"latestImage"`
		Conditions  []condition `json:"conditions"`
	}
}

type condition struct {
	Type               string `json:"type"`
	Status             string `json:"status"`
	Message            string `json:"message"`
	LastTransitionTime string `json:"lastTransitionTime"`
}

func (v *view) condition(typ string) *condition {
	for i := range v.Status.Conditions {
		if v.Status.Conditions[i].Type == typ {
			return &v.Status.Conditions[i]
		}
	}
	return nil
}

func decode(resp imagebuilds.Response) (view, error) {
	var v view
	for _, part := range []struct {
		from map[string]any
		to   any
	}{{resp.Spec, &v.Spec}, {resp.Status, &v.Status}} {
		if part.from == nil {
			continue
		}
		raw, err := json.Marshal(part.from)
		if err == nil {
			err = json.Unmarshal(raw, part.to)
		}
		if err != nil {
			return view{}, fmt.Errorf("reading ImageBuild %s: %w", resp.Name, err)
		}
	}
	return v, nil
}

// repository strips the digest and tag from an image reference.
func repository(image string) string {
	image, _, _ = strings.Cut(image, "@")
	if i := strings.LastIndex(image, ":"); i > strings.LastIndex(image, "/") {
		return image[:i]
	}
	return image
}

// tagOf returns an image reference's tag, or "".
func tagOf(image string) string {
	image, _, _ = strings.Cut(image, "@")
	if i := strings.LastIndex(image, ":"); i > strings.LastIndex(image, "/") {
		return image[i+1:]
	}
	return ""
}

var _ ports.Builder = (*Builder)(nil)
