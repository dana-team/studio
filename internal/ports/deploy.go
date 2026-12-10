package ports

import (
	"context"
	"errors"

	"github.com/dana-team/studio/internal/manifest"
)

// ErrInvalidApp: the app's manifest cannot be deployed as it is; the
// message says what to change.
var ErrInvalidApp = errors.New("the app cannot be published")

// Build phases.
const (
	BuildPending   = "Pending"
	BuildBuilding  = "Building"
	BuildSucceeded = "Succeeded"
	BuildFailed    = "Failed"
)

// BuildSpec is the image build of an app at one revision.
type BuildSpec struct {
	Ref         RepoRef
	GitURL      string
	Revision    string
	OutputImage string
	CloneSecret string
	PushSecret  string
}

// BuildStatus is a build's phase and its latest image. Revision is the
// revision the spec names; Observed reports that the operator has seen the
// current spec, so Phase is about that revision and not an earlier one.
type BuildStatus struct {
	Phase       string
	Message     string
	LatestImage string
	Revision    string
	Observed    bool
}

// Builder builds app images (spec D9).
type Builder interface {
	Ensure(ctx context.Context, caller Caller, spec BuildSpec) error
	Status(ctx context.Context, caller Caller, ref RepoRef) (BuildStatus, error)
}

// Deploy is what the runtime deploys for one publish.
type Deploy struct {
	Ref               RepoRef
	Repo              Repo
	Revision          string
	Manifest          *manifest.Manifest
	Image             string
	PreviousFunctions []string
}

// DeployResult lists the functions deployed and the app's URL.
type DeployResult struct {
	Functions []string
	URL       string
}

// RuntimeStatus is the observed state of the app's main Capp.
type RuntimeStatus struct {
	Ready          bool
	ImageResolved  bool
	ResolvedDigest string
	Message        string
}

// Runtime ensures an app's deployed resources from its manifest.
type Runtime interface {
	Apply(ctx context.Context, caller Caller, d Deploy) (DeployResult, error)
	Status(ctx context.Context, caller Caller, ref RepoRef) (RuntimeStatus, error)
}

// AppAuthProvider gives generated apps the settings of their login (spec D11).
type AppAuthProvider interface {
	AppEnv(ref RepoRef) []EnvVar
}

// SecretSpec is a Secret studio places in a namespace.
type SecretSpec struct {
	Name string
	Type string
	Data map[string]string
}

// CredentialRefs are the names of the credential Secrets in every namespace.
type CredentialRefs struct {
	Registry string
	Git      string
}

// CredentialProvider decides which registry and git credentials a namespace gets (spec D10).
type CredentialProvider interface {
	NamespaceSecrets(ctx context.Context, cluster, namespace string) ([]SecretSpec, error)
	Refs() CredentialRefs
}

// Template is an app skeleton with its prompt, tools and checks (spec D5).
type Template interface {
	ID() string
	Version() string
	Skeleton(appName string) (FileTree, error)
	SystemPrompt() string
	Checks() []string
	InstallCommand() string
	GeneratedPaths() []string
	Writable(path string) error
}
