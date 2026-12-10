// Package imagebuild builds app images with image-builder-operator's
// ImageBuild, through capp-backend as the user (spec D9).
package imagebuild

import (
	"context"
	"fmt"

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

// Check refuses an ImageBuild of the app's name that pushes another image.
func (b *Builder) Check(ctx context.Context, c ports.Caller, s ports.BuildSpec) error {
	_, err := b.existing(ctx, c, s)
	return err
}

// existing returns the app's ImageBuild (found false when there is none),
// or ErrNameTaken when the one of that name is not this app's.
func (b *Builder) existing(ctx context.Context, c ports.Caller, s ports.BuildSpec) (*cappbackend.ImageBuildResponse, error) {
	ib, err := b.backend.GetImageBuild(ctx, c, s.Ref.Cluster, s.Ref.Namespace, s.Ref.App)
	if cappbackend.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if ib.OutputImage != s.OutputImage {
		return nil, fmt.Errorf("%w: ImageBuild %s exists and pushes %s, not this app's image", ports.ErrNameTaken, s.Ref.App, ib.OutputImage)
	}
	return &ib, nil
}

// Ensure creates the app's ImageBuild, or replaces its spec when it exists;
// a new revision starts a build. The same revision after a failed build
// would not change the spec, so the ImageBuild is recreated to build again.
func (b *Builder) Ensure(ctx context.Context, c ports.Caller, s ports.BuildSpec) error {
	create := cappbackend.ImageBuildRequest{
		Name: s.Ref.App, GitURL: s.GitURL, Revision: s.Revision, CloneSecret: s.CloneSecret,
		BuildFileMode: "Present", OutputImage: s.OutputImage, PushSecret: s.PushSecret,
	}
	_, err := b.backend.CreateImageBuild(ctx, c, s.Ref.Cluster, s.Ref.Namespace, create)
	if !cappbackend.IsConflict(err) {
		return err
	}
	ib, err := b.existing(ctx, c, s)
	if err != nil {
		return err
	}
	if ib != nil && ib.Revision == s.Revision && ib.Phase == ports.BuildFailed && ib.ObservedGeneration >= ib.Generation {
		if err := b.backend.DeleteImageBuild(ctx, c, s.Ref.Cluster, s.Ref.Namespace, s.Ref.App); err != nil && !cappbackend.IsNotFound(err) {
			return err
		}
		_, err = b.backend.CreateImageBuild(ctx, c, s.Ref.Cluster, s.Ref.Namespace, create)
		return err
	}
	_, err = b.backend.UpdateImageBuild(ctx, c, s.Ref.Cluster, s.Ref.Namespace, s.Ref.App, cappbackend.ImageBuildUpdateRequest{
		GitURL: s.GitURL, Revision: s.Revision, CloneSecret: s.CloneSecret,
		BuildFileMode: "Present", OutputImage: s.OutputImage, PushSecret: s.PushSecret,
	})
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
