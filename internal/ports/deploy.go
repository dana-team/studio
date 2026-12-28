package ports

import (
	"context"
	"errors"
	"time"

	"github.com/dana-team/studio/internal/manifest"
)

// ErrInvalidApp: the app's manifest cannot be deployed as it is; the
// message says what to change.
var ErrInvalidApp = errors.New("the app cannot be published")

// ErrNameTaken: a resource with the app's name exists in the namespace and
// studio did not create it for this app; studio never replaces it.
var ErrNameTaken = errors.New("the name is taken by a resource studio did not create")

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
// revision the spec names; Observed reports that Phase is about that
// revision and not an earlier one. A failure the builder cannot tie to a
// revision is Observed with Since set to when it happened: a failure from
// before a publish started belongs to an earlier build.
type BuildStatus struct {
	Phase       string
	Message     string
	LatestImage string
	Revision    string
	Observed    bool
	Since       time.Time
}

// Builder builds app images (spec D9).
type Builder interface {
	// Check refuses with ErrNameTaken when a build of the app's name exists
	// that is not this app's. It writes nothing.
	Check(ctx context.Context, caller Caller, spec BuildSpec) error
	// Ensure starts a build of spec.Revision, unless that revision's image is
	// already built; a revision whose last build failed is built again.
	Ensure(ctx context.Context, caller Caller, spec BuildSpec) error
	Status(ctx context.Context, caller Caller, ref RepoRef) (BuildStatus, error)
	// Remove deletes the app's build. One of the app's name that is not this
	// app's (another output image) is left alone; a missing one is fine.
	Remove(ctx context.Context, caller Caller, spec BuildSpec) error
}

// Deploy is what the runtime deploys for one publish.
type Deploy struct {
	Ref               RepoRef
	Repo              Repo
	Revision          string
	Manifest          *manifest.Manifest
	Image             string
	PreviousFunctions []string
	// DataID is the app's App.DataID.
	DataID string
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
	// Check refuses, writing nothing, what Apply would refuse: a manifest it
	// cannot deploy (ErrInvalidApp, when d.Manifest is set) and a resource of
	// the app's names that is not this app's (ErrNameTaken). Repo and
	// Revision may be empty.
	Check(ctx context.Context, caller Caller, d Deploy) error
	// Apply deploys d. On error, the result still lists the functions it
	// created or updated.
	Apply(ctx context.Context, caller Caller, d Deploy) (DeployResult, error)
	Status(ctx context.Context, caller Caller, ref RepoRef) (RuntimeStatus, error)
	// Remove deletes what Apply deployed for the app: d.PreviousFunctions,
	// the main Capp and the runtime Secret. Objects of those names that are
	// not this app's are left alone; missing ones are fine. Repo and Image
	// tell an object from before app labels by what it runs.
	Remove(ctx context.Context, caller Caller, d Deploy) error
}

// AppAuthProvider gives generated apps the settings of their login (spec D11).
type AppAuthProvider interface {
	AppEnv(ref RepoRef) []EnvVar
}

// LoginBroker is an AppAuthProvider that logs users in to apps itself
// (spec D11): studio serves its JWKS and hands out the tokens it issues.
type LoginBroker interface {
	// JWKS is {"keys":[{kty:"OKP",crv:"Ed25519",x,kid,alg:"EdDSA",use:"sig"}]}.
	JWKS() []byte
	// Issue signs a token for user to use appID, bound to one login's nonce.
	Issue(user Caller, appID, nonce string, now time.Time) (token string, expires time.Time, err error)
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
	// CheckContent refuses content the template protects in a writable file
	// (ts-react-hono: package.json's scripts, which are the checks).
	CheckContent(path string, data []byte) error
}
