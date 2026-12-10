package ports

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

var (
	ErrNotFound     = errors.New("not found")
	ErrExists       = errors.New("already exists")
	ErrRoundRunning = errors.New("a round is already running")
	// ErrSessionEnded: the session ended; a write may not make it live again.
	ErrSessionEnded = errors.New("the session has ended")
)

// Session statuses.
const (
	SessionStarting = "starting"
	SessionActive   = "active"
	SessionEnded    = "ended"
	SessionFailed   = "failed"
)

// Round statuses.
const (
	RoundRunning   = "running"
	RoundCommitted = "committed"
	RoundFailed    = "failed"
	RoundCancelled = "cancelled"
)

// Publish phases.
const (
	PublishBuilding  = "building"
	PublishDeploying = "deploying"
	PublishLive      = "live"
	PublishFailed    = "failed"
	// PublishSuperseded: a newer publish of the app replaced this one.
	PublishSuperseded = "superseded"
)

// App is an app in studio's index (spec D12).
type App struct {
	ID              string
	Cluster         string
	Namespace       string
	Name            string
	CloneURL        string
	WebURL          string
	Template        string
	TemplateVersion string
	CreatedBy       string
	CreatedAt       time.Time
	Functions       []string
}

// Ref is the app's RepoRef.
func (a App) Ref() RepoRef { return RepoRef{Cluster: a.Cluster, Namespace: a.Namespace, App: a.Name} }

// Session is one editing session of an app.
type Session struct {
	ID             string
	AppID          string
	Owner          string
	Status         string
	WorkspaceURL   string
	WorkspaceToken string
	DraftHead      string
	CreatedAt      time.Time
	LastSeen       time.Time
}

// Lock is the lease that keeps one active session per app.
type Lock struct {
	AppID     string
	SessionID string
	Owner     string
	ExpiresAt time.Time
}

// Round is one user request and the agent's work on it.
type Round struct {
	SessionID string
	N         int
	Request   string
	Status    string
	Summary   string
	CommitSHA string
	Reason    string
	StartedAt time.Time
	EndedAt   *time.Time
}

// Event is one entry of a session's event stream.
type Event struct {
	SessionID string
	Seq       int64
	Type      string
	Data      json.RawMessage
	At        time.Time
}

// Publish is one publish or sync of an app.
type Publish struct {
	ID        string
	AppID     string
	Kind      string // publish or sync
	CommitSHA string
	Phase     string
	Message   string
	StartedBy string
	StartedAt time.Time
	UpdatedAt time.Time
}

// Store holds studio's own state.
type Store interface {
	CreateApp(ctx context.Context, a App) error
	GetApp(ctx context.Context, id string) (App, error)
	ListApps(ctx context.Context, cluster, namespace string) ([]App, error)
	// AllApps lists every app, for the background jobs.
	AllApps(ctx context.Context) ([]App, error)
	SetAppFunctions(ctx context.Context, id string, functions []string) error

	CreateSession(ctx context.Context, s Session) error
	GetSession(ctx context.Context, id string) (Session, error)
	UpdateSession(ctx context.Context, s Session) error
	ActiveSessionFor(ctx context.Context, appID string) (Session, error)
	// StaleSessions lists starting or active sessions last seen before then.
	StaleSessions(ctx context.Context, lastSeenBefore time.Time) ([]Session, error)

	// AcquireLock takes or renews the app's lease. It returns true when this
	// session holds it, else false and the current holder.
	AcquireLock(ctx context.Context, appID, sessionID, owner string, ttl time.Duration, now time.Time) (Lock, bool, error)
	ReleaseLock(ctx context.Context, appID, sessionID string) error

	StartRound(ctx context.Context, sessionID, request string) (Round, error)
	FinishRound(ctx context.Context, r Round) error
	ListRounds(ctx context.Context, sessionID string) ([]Round, error)

	AppendEvent(ctx context.Context, sessionID, eventType string, data any) (Event, error)
	EventsAfter(ctx context.Context, sessionID string, seq int64) ([]Event, error)

	PutOverlay(ctx context.Context, sessionID, path string, data []byte) error
	DeleteOverlay(ctx context.Context, sessionID, path string) error
	Overlay(ctx context.Context, sessionID string) (Changes, error)
	ClearOverlay(ctx context.Context, sessionID string) error

	CreatePublish(ctx context.Context, p Publish) error
	UpdatePublish(ctx context.Context, p Publish) error
	GetPublish(ctx context.Context, id string) (Publish, error)
	ListPublishes(ctx context.Context, appID string) ([]Publish, error)
	// UnfinishedPublishes lists publishes still building or deploying.
	UnfinishedPublishes(ctx context.Context) ([]Publish, error)

	// ClaimInstance, ReleaseInstance and InstanceHolder record which studio
	// process owns the Store (internal/instance).
	ClaimInstance(ctx context.Context, holder string) (previous string, err error)
	ReleaseInstance(ctx context.Context, holder string) error
	InstanceHolder(ctx context.Context) (string, error)
	Ping(ctx context.Context) error
	Close() error
}
