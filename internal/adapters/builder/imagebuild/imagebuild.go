// Package imagebuild builds app images with image-builder-operator's
// ImageBuild, through capp-backend as the user (spec D9).
package imagebuild

import (
	"context"

	"gopkg.in/yaml.v3"

	"github.com/dana-team/studio/internal/cappbackend"
	"github.com/dana-team/studio/internal/ports"
	"github.com/dana-team/studio/internal/registry"
)

func init() {
	registry.Register("builder", "imagebuild", func(d registry.Deps, _ yaml.Node) (ports.Builder, error) {
		return New(d.Backend), nil
	})
}

// Builder implements ports.Builder. The ImageBuild is named after the app.
type Builder struct{ backend *cappbackend.Client }

func New(backend *cappbackend.Client) *Builder { return &Builder{backend: backend} }

// Ensure creates the app's ImageBuild, or replaces its spec when it exists;
// a new revision starts a build.
func (b *Builder) Ensure(ctx context.Context, c ports.Caller, s ports.BuildSpec) error {
	_, err := b.backend.CreateImageBuild(ctx, c, s.Ref.Cluster, s.Ref.Namespace, cappbackend.ImageBuildRequest{
		Name: s.Ref.App, GitURL: s.GitURL, Revision: s.Revision, CloneSecret: s.CloneSecret,
		BuildFileMode: "Present", OutputImage: s.OutputImage, PushSecret: s.PushSecret,
	})
	if cappbackend.IsConflict(err) {
		_, err = b.backend.UpdateImageBuild(ctx, c, s.Ref.Cluster, s.Ref.Namespace, s.Ref.App, cappbackend.ImageBuildUpdateRequest{
			GitURL: s.GitURL, Revision: s.Revision, CloneSecret: s.CloneSecret,
			BuildFileMode: "Present", OutputImage: s.OutputImage, PushSecret: s.PushSecret,
		})
	}
	return err
}

// Status reports the ImageBuild's phase, message and latest image.
func (b *Builder) Status(ctx context.Context, c ports.Caller, ref ports.RepoRef) (ports.BuildStatus, error) {
	ib, err := b.backend.GetImageBuild(ctx, c, ref.Cluster, ref.Namespace, ref.App)
	if err != nil {
		return ports.BuildStatus{}, err
	}
	return ports.BuildStatus{Phase: ib.Phase, Message: ib.Message, LatestImage: ib.LatestImage,
		Revision: ib.Revision, Observed: ib.ObservedGeneration >= ib.Generation && ib.Generation > 0}, nil
}

var _ ports.Builder = (*Builder)(nil)
