package session

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/dana-team/studio/internal/manifest"
	"github.com/dana-team/studio/internal/ports"
	"github.com/dana-team/studio/internal/prereq"
)

// Prereqs checks a namespace's prerequisites (internal/prereq).
type Prereqs interface {
	Check(ctx context.Context, c ports.Caller, cluster, ns string) ([]prereq.Item, error)
}

// Publish kinds.
const (
	KindPublish = "publish"
	KindSync    = "sync"
)

// Image is the image ImageBuild pushes for an app and the Capp tracks.
func (s *Service) Image(ref ports.RepoRef) string {
	r := s.d.Config.Registry
	return fmt.Sprintf("%s/%s/%s/%s/%s:latest", r.Host, r.Project, ref.Cluster, ref.Namespace, ref.App)
}

// Publish merges studio/draft into main, builds main's head and deploys it.
// A main branch that changed outside studio in a way that conflicts gives
// 409 with nothing pushed.
func (s *Service) Publish(ctx context.Context, c ports.Caller, appID string) (ports.Publish, error) {
	return s.publish(ctx, c, appID, KindPublish)
}

// Sync builds and deploys main as it is (for changes made outside studio).
func (s *Service) Sync(ctx context.Context, c ports.Caller, appID string) (ports.Publish, error) {
	return s.publish(ctx, c, appID, KindSync)
}

func (s *Service) publish(ctx context.Context, c ports.Caller, appID, kind string) (ports.Publish, error) {
	app, err := s.d.Store.GetApp(ctx, appID)
	if err != nil {
		return ports.Publish{}, err
	}
	if s.roundRunningFor(ctx, appID) {
		return ports.Publish{}, ports.ErrRoundRunning
	}
	repo := repoOf(app)
	source := ports.BranchDraft
	if kind == KindSync {
		source = ports.BranchMain
	}
	// The functions decide whether the cfunc pool is needed; read them from
	// what is about to be published, before anything is pushed.
	pending, _, err := s.d.Git.ReadTree(ctx, repo, source)
	if err != nil {
		return ports.Publish{}, err
	}
	if err := s.checkPrereqs(ctx, c, app, hasFunctions(pending)); err != nil {
		return ports.Publish{}, err
	}
	if kind == KindPublish {
		_, err := s.d.Git.Merge(ctx, repo, ports.BranchDraft, ports.BranchMain, s.author(ctx, c), "studio: publish", false)
		if errors.Is(err, ports.ErrMergeConflict) {
			return ports.Publish{}, userErr(http.StatusConflict, "MAIN_CONFLICT", "main changed outside studio; start a session to merge it")
		}
		if err != nil {
			return ports.Publish{}, err
		}
	}
	tree, head, err := s.d.Git.ReadTree(ctx, repo, ports.BranchMain)
	if err != nil {
		return ports.Publish{}, err
	}
	m, err := manifest.Parse(tree["rcs-app.yaml"])
	if err != nil {
		return ports.Publish{}, userErr(http.StatusUnprocessableEntity, "INVALID_APP", "rcs-app.yaml on main is not valid: %v", err)
	}
	refs := s.d.Credentials.Refs()
	image := s.Image(app.Ref())
	if err := s.d.Builder.Ensure(ctx, c, ports.BuildSpec{Ref: app.Ref(), GitURL: app.CloneURL, Revision: head, OutputImage: image,
		CloneSecret: refs.Git, PushSecret: refs.Registry}); err != nil {
		return ports.Publish{}, fmt.Errorf("starting the image build: %w", err)
	}
	res, err := s.d.Runtime.Apply(ctx, c, ports.Deploy{Ref: app.Ref(), Repo: repo, Revision: head, Manifest: m, Image: image,
		PreviousFunctions: app.Functions})
	if errors.Is(err, ports.ErrInvalidApp) {
		return ports.Publish{}, userErr(http.StatusUnprocessableEntity, "INVALID_APP", "%v", err)
	}
	if err != nil {
		return ports.Publish{}, err
	}
	if err := s.d.Store.SetAppFunctions(ctx, app.ID, res.Functions); err != nil {
		return ports.Publish{}, err
	}
	now := s.d.Now().UTC()
	p := ports.Publish{ID: newID(), AppID: app.ID, Kind: kind, CommitSHA: head, Phase: ports.PublishBuilding,
		Message: "building " + shortSHA(head), StartedBy: c.Username, StartedAt: now, UpdatedAt: now}
	return p, s.d.Store.CreatePublish(ctx, p)
}

func shortSHA(sha string) string {
	if len(sha) > 8 {
		return sha[:8]
	}
	return sha
}

func hasFunctions(tree ports.FileTree) bool {
	m, err := manifest.Parse(tree["rcs-app.yaml"])
	return err == nil && len(m.Spec.Functions) > 0
}

// roundRunningFor reports a running round in the app's active session.
func (s *Service) roundRunningFor(ctx context.Context, appID string) bool {
	sess, err := s.d.Store.ActiveSessionFor(ctx, appID)
	if err != nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running[sess.ID] != nil
}

func (s *Service) checkPrereqs(ctx context.Context, c ports.Caller, app ports.App, functions bool) error {
	items, err := s.d.Prereqs.Check(ctx, c, app.Cluster, app.Namespace)
	if err != nil {
		return err
	}
	var missing []string
	for _, it := range items {
		needed := it.ID == "registry-secret" || it.ID == "git-secret" || (it.ID == "cfunc-pool" && functions)
		if needed && it.Status != prereq.OK {
			missing = append(missing, it.ID+": "+it.Message)
		}
	}
	if len(missing) > 0 {
		return userErr(http.StatusPreconditionFailed, "PREREQUISITES_MISSING",
			"the namespace is not ready to publish (fix it on the prerequisites page): %s", strings.Join(missing, "; "))
	}
	return nil
}

// Publishes lists the app's publishes, newest first as the Store returns them.
func (s *Service) Publishes(ctx context.Context, c ports.Caller, appID string) ([]ports.Publish, error) {
	if _, err := s.d.Store.GetApp(ctx, appID); err != nil {
		return nil, err
	}
	return s.d.Store.ListPublishes(ctx, appID)
}

// PublishStatus advances a publish's phase from the build and the Capp:
// building until the ImageBuild has built this revision, then deploying
// until the Capp is Ready and runs the digest that build pushed, then live.
func (s *Service) PublishStatus(ctx context.Context, c ports.Caller, appID, id string) (ports.Publish, error) {
	p, err := s.d.Store.GetPublish(ctx, id)
	if err != nil {
		return ports.Publish{}, err
	}
	if p.AppID != appID {
		return ports.Publish{}, ports.ErrNotFound
	}
	if p.Phase == ports.PublishLive || p.Phase == ports.PublishFailed {
		return p, nil
	}
	app, err := s.d.Store.GetApp(ctx, appID)
	if err != nil {
		return ports.Publish{}, err
	}
	next := p
	bs, err := s.d.Builder.Status(ctx, c, app.Ref())
	if err != nil {
		return ports.Publish{}, err
	}
	current := bs.Observed && bs.Revision == p.CommitSHA
	switch {
	case !current:
		next.Phase, next.Message = ports.PublishBuilding, "waiting for the build of "+shortSHA(p.CommitSHA)+" to start"
	case bs.Phase == ports.BuildFailed:
		next.Phase, next.Message = ports.PublishFailed, bs.Message
	case bs.Phase != ports.BuildSucceeded:
		next.Phase, next.Message = ports.PublishBuilding, bs.Message
	default:
		rs, err := s.d.Runtime.Status(ctx, c, app.Ref())
		if err != nil {
			return ports.Publish{}, err
		}
		want := digestOf(bs.LatestImage)
		if rs.Ready && rs.ImageResolved && (want == "" || rs.ResolvedDigest == want) {
			next.Phase, next.Message = ports.PublishLive, "live"
		} else {
			next.Phase, next.Message = ports.PublishDeploying, rs.Message
			if next.Message == "" {
				next.Message = "waiting for the app to run the new image"
			}
		}
	}
	if next.Phase != p.Phase || next.Message != p.Message {
		next.UpdatedAt = s.d.Now().UTC()
		if err := s.d.Store.UpdatePublish(ctx, next); err != nil {
			return ports.Publish{}, err
		}
	}
	return next, nil
}

// digestOf returns the sha256:… digest of an image reference, if it has one.
func digestOf(image string) string {
	if _, d, ok := strings.Cut(image, "@"); ok {
		return d
	}
	return ""
}
