package session

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/dana-team/studio/internal/cappbackend"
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

// Image is the repository ImageBuild pushes an app to and the Capp tracks;
// each build tags it with the commit it built.
func (s *Service) Image(ref ports.RepoRef) string {
	r := s.d.Config.Registry
	return fmt.Sprintf("%s/%s/%s/%s/%s", r.Host, r.Project, ref.Cluster, ref.Namespace, ref.App)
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
	// One at a time per app: two would race to merge, and to create the
	// same ImageBuild, Capp and functions. Studio runs as one replica.
	s.mu.Lock()
	if s.publishing[appID] {
		s.mu.Unlock()
		return ports.Publish{}, userErr(http.StatusConflict, "PUBLISH_RUNNING", "this app is being published; try again when that publish has started")
	}
	if s.deleting[appID] {
		s.mu.Unlock()
		return ports.Publish{}, userErr(http.StatusConflict, "APP_DELETED", "this app is being deleted")
	}
	s.publishing[appID] = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.publishing, appID)
		s.mu.Unlock()
	}()
	app, err := s.d.Store.GetApp(ctx, appID)
	if err != nil {
		return ports.Publish{}, err
	}
	if err := notDeleted(app); err != nil {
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
	// Everything that can refuse the publish is checked on what is about to
	// be published, before anything is pushed: once main moves and the build
	// starts, the Capp's image tracking rolls the new code out.
	pending, _, err := s.d.Git.ReadTree(ctx, repo, source)
	if err != nil {
		return ports.Publish{}, err
	}
	m, err := manifest.Parse(pending["rcs-app.yaml"])
	if err != nil {
		return ports.Publish{}, userErr(http.StatusUnprocessableEntity, "INVALID_APP", "rcs-app.yaml on %s is not valid: %v", source, err)
	}
	if files := conflictMarkers(pending); len(files) > 0 {
		return ports.Publish{}, userErr(http.StatusConflict, "UNRESOLVED_CONFLICTS",
			"these files still have merge conflict markers; resolve them in a session first: %s", strings.Join(files, ", "))
	}
	if err := s.checkPrereqs(ctx, c, app, len(m.Spec.Functions) > 0); err != nil {
		return ports.Publish{}, err
	}
	refs := s.d.Credentials.Refs()
	image := s.Image(app.Ref())
	build := ports.BuildSpec{Ref: app.Ref(), GitURL: app.CloneURL, OutputImage: image, CloneSecret: refs.Git, PushSecret: refs.Registry}
	if err := s.d.Builder.Check(ctx, c, build); err != nil {
		return ports.Publish{}, deployErr(err)
	}
	if err := s.d.Runtime.Check(ctx, c, ports.Deploy{Ref: app.Ref(), Repo: repo, Manifest: m, Image: image, PreviousFunctions: app.Functions, DataID: app.DataID}); err != nil {
		return ports.Publish{}, deployErr(err)
	}
	if kind == KindPublish {
		_, err := s.d.Git.Merge(ctx, repo, ports.BranchDraft, ports.BranchMain, s.author(ctx, c), "studio: publish", false)
		if errors.Is(err, ports.ErrMergeConflict) {
			return ports.Publish{}, userErr(http.StatusConflict, "MAIN_CONFLICT", "main changed outside studio; start a session to merge it")
		}
		if errors.Is(err, ports.ErrBaseMoved) {
			return ports.Publish{}, userErr(http.StatusConflict, "MAIN_MOVED", "main changed while publishing; publish again")
		}
		if err != nil {
			return ports.Publish{}, err
		}
	}
	tree, head, err := s.d.Git.ReadTree(ctx, repo, ports.BranchMain)
	if err != nil {
		return ports.Publish{}, err
	}
	if m, err = manifest.Parse(tree["rcs-app.yaml"]); err != nil {
		return ports.Publish{}, userErr(http.StatusUnprocessableEntity, "INVALID_APP", "rcs-app.yaml on main is not valid: %v", err)
	}
	build.Revision = head
	if err := s.d.Builder.Ensure(ctx, c, build); err != nil {
		return ports.Publish{}, deployErr(fmt.Errorf("starting the image build: %w", err))
	}
	now := s.d.Now().UTC()
	p := ports.Publish{ID: newID(), AppID: app.ID, Kind: kind, CommitSHA: head, Phase: ports.PublishBuilding,
		Message: "building " + shortSHA(head), StartedBy: c.Username, StartedAt: now, UpdatedAt: now}
	res, err := s.d.Runtime.Apply(ctx, c, ports.Deploy{Ref: app.Ref(), Repo: repo, Revision: head, Manifest: m, Image: image,
		PreviousFunctions: app.Functions, DataID: app.DataID})
	if err != nil {
		// The build is running: record the publish as failed, and remember
		// every function that may exist now so a later publish removes it.
		known := append(slices.Clone(app.Functions), res.Functions...)
		slices.Sort(known)
		if serr := s.d.Store.SetAppFunctions(ctx, app.ID, slices.Compact(known)); serr != nil {
			s.d.Log.Error("recording functions after a failed deploy", "app", app.ID, "error", serr)
		}
		p.Phase, p.Message = ports.PublishFailed, "deploying failed: "+err.Error()
		if serr := s.d.Store.CreatePublish(ctx, p); serr != nil {
			s.d.Log.Error("recording a failed publish", "app", app.ID, "error", serr)
		}
		return ports.Publish{}, deployErr(err)
	}
	if err := s.d.Store.SetAppFunctions(ctx, app.ID, res.Functions); err != nil {
		return ports.Publish{}, err
	}
	return p, s.d.Store.CreatePublish(ctx, p)
}

// clockSkew allows for the cluster's clock running behind studio's when a
// build's failure time is compared with a publish's start.
const clockSkew = 2 * time.Second

// visibleAfter: an object a publish created is readable by then. Before,
// capp-backend may not see it yet, so a missing one is no verdict.
const visibleAfter = 2 * time.Minute

// deletedUnder reports an object the publish created (its ImageBuild or
// Capp) that is not found, well after the publish started.
func (s *Service) deletedUnder(p ports.Publish, err error) bool {
	return (errors.Is(err, ports.ErrNotFound) || cappbackend.IsNotFound(err)) && s.d.Now().Sub(p.StartedAt) > visibleAfter
}

func (s *Service) failPublish(ctx context.Context, p ports.Publish, msg string) (ports.Publish, error) {
	p.Phase, p.Message, p.UpdatedAt = ports.PublishFailed, msg, s.d.Now().UTC()
	return p, s.d.Store.UpdatePublish(ctx, p)
}

// deployErr turns the deploy ports' refusals into user errors.
func deployErr(err error) error {
	switch {
	case errors.Is(err, ports.ErrInvalidApp):
		return userErr(http.StatusUnprocessableEntity, "INVALID_APP", "%v", err)
	case errors.Is(err, ports.ErrNameTaken):
		return userErr(http.StatusConflict, "NAME_TAKEN", "%v", err)
	}
	return err
}

// conflictMarkers lists the files that still hold the conflict markers
// studio's merge of main into the draft writes.
func conflictMarkers(tree ports.FileTree) []string {
	start, end := []byte("<<<<<<< "+ports.BranchDraft+"\n"), []byte(">>>>>>> "+ports.BranchMain+"\n")
	var files []string
	for p, b := range tree {
		if (bytes.HasPrefix(b, start) || bytes.Contains(b, append([]byte("\n"), start...))) &&
			(bytes.HasPrefix(b, end) || bytes.Contains(b, append([]byte("\n"), end...))) {
			files = append(files, p)
		}
	}
	slices.Sort(files)
	return files
}

func shortSHA(sha string) string {
	if len(sha) > 8 {
		return sha[:8]
	}
	return sha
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
	if p.Phase == ports.PublishLive || p.Phase == ports.PublishFailed || p.Phase == ports.PublishSuperseded {
		return p, nil
	}
	if all, err := s.d.Store.ListPublishes(ctx, appID); err == nil && len(all) > 0 && all[0].ID != p.ID {
		p.Phase, p.Message, p.UpdatedAt = ports.PublishSuperseded, "replaced by a later publish", s.d.Now().UTC()
		return p, s.d.Store.UpdatePublish(ctx, p)
	}
	app, err := s.d.Store.GetApp(ctx, appID)
	if err != nil {
		return ports.Publish{}, err
	}
	next := p
	bs, err := s.d.Builder.Status(ctx, c, app.Ref())
	if err != nil {
		if s.deletedUnder(p, err) {
			return s.failPublish(ctx, p, "the image build was deleted; publish again")
		}
		return ports.Publish{}, err
	}
	// A failure from before this publish started is an earlier build's.
	current := bs.Observed && bs.Revision == p.CommitSHA &&
		(bs.Since.IsZero() || !bs.Since.Before(p.StartedAt.Add(-clockSkew)))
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
			if s.deletedUnder(p, err) {
				return s.failPublish(ctx, p, "the app's Capp was deleted; publish again")
			}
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
