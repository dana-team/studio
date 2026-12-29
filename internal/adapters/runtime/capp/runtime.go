// Package capp deploys a published app: its main Capp (tracking the image
// ImageBuild pushes), its runtime Secret and its cfunc functions, all
// through capp-backend as the user.
package capp

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/dana-team/capp-backend/pkg/api/capps"
	"github.com/dana-team/capp-backend/pkg/api/cfunc"
	"github.com/dana-team/capp-backend/pkg/api/secrets"

	"github.com/dana-team/studio/internal/cappbackend"
	"github.com/dana-team/studio/internal/config"
	"github.com/dana-team/studio/internal/manifest"
	"github.com/dana-team/studio/internal/ports"
	"github.com/dana-team/studio/internal/registry"
)

const (
	// dataProviderHTTP makes the app reach its data through studio over HTTP.
	dataProviderHTTP = "http"
	// triggerHTTP is the HTTP trigger type, in the manifest and in cfunc.
	triggerHTTP = "http"
)

func init() {
	registry.Register("runtime", "capp", func(d registry.Deps, n yaml.Node) (ports.Runtime, error) {
		var o Options
		if err := n.Decode(&o); err != nil {
			return nil, fmt.Errorf("runtime.options: %w", err)
		}
		if d.AppAuth == nil || d.Credentials == nil {
			return nil, errors.New("runtime capp needs appAuth and credentials")
		}
		return New(o, d.Config, d.Backend, d.AppAuth, d.Credentials.Refs()), nil
	})
}

// Options configure the runtime.
type Options struct {
	// Size is the Capp size when rcs-app.yaml sets none (default small).
	Size string `yaml:"size"`
}

// Runtime implements ports.Runtime.
type Runtime struct {
	opts    Options
	cfg     *config.Config
	backend *cappbackend.Client
	auth    ports.AppAuthProvider
	refs    ports.CredentialRefs
}

func New(o Options, cfg *config.Config, backend *cappbackend.Client, auth ports.AppAuthProvider, refs ports.CredentialRefs) *Runtime {
	if o.Size == "" {
		o.Size = "small"
	}
	return &Runtime{opts: o, cfg: cfg, backend: backend, auth: auth, refs: refs}
}

// AppLabel names, on each object studio deploys for an app (its Capp,
// functions and runtime Secret), the app it belongs to. The console uses it
// to link an object to its app and to list an app's objects. It is under
// capp-backend's client label prefix (common.ClientLabelPrefixes).
const AppLabel = "studio.rcs.dana.io/app"

func appLabels(ref ports.RepoRef) map[string]string { return map[string]string{AppLabel: ref.App} }

// owner says whose an object is by its labels: owned when AppLabel names
// the app, foreign when it names another, unknown (decided by the caller's
// older test) when the object predates the label.
func owner(labels map[string]string, app string) (owned, known bool) {
	v, ok := labels[AppLabel]
	return v == app, ok
}

// SecretName is the app's runtime Secret.
func SecretName(app string) string { return "studio-rt-" + app }

// FunctionName is the cfunc function of one of the app's functions.
func FunctionName(app, fn string) string { return app + "-" + fn }

const (
	dataPath  = "/data"
	sqliteDB  = "/data/app.db"
	tokenKey  = "RCS_DATA_TOKEN"
	container = "app"
)

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ports.ErrInvalidApp, fmt.Sprintf(format, a...))
}

// check refuses what cannot be deployed, before anything is written.
func (r *Runtime) check(m *manifest.Manifest) error {
	if m.Spec.Auth.Enabled != nil && !*m.Spec.Auth.Enabled {
		return invalid("spec.auth.enabled is false, but generated apps always require login; remove it from rcs-app.yaml")
	}
	for _, e := range m.Spec.Service.Env {
		if strings.HasPrefix(e.Name, "RCS_") || e.Name == "PORT" {
			return invalid("spec.service.env sets %s, which studio sets itself (RCS_* and PORT are reserved)", e.Name)
		}
	}
	return nil
}

// Check refuses what Apply would refuse, writing nothing.
func (r *Runtime) Check(ctx context.Context, c ports.Caller, d ports.Deploy) error {
	if d.Manifest != nil {
		if err := r.check(d.Manifest); err != nil {
			return err
		}
	}
	if err := r.ownCapp(ctx, c, d); err != nil && !cappbackend.IsNotFound(err) {
		return err
	}
	if err := r.ownSecret(ctx, c, d.Ref); err != nil && !cappbackend.IsNotFound(err) {
		return err
	}
	if d.Manifest == nil {
		return nil
	}
	for _, f := range d.Manifest.Spec.Functions {
		if err := r.ownFunction(ctx, c, d, f.Name); err != nil && !cappbackend.IsNotFound(err) {
			return err
		}
	}
	return nil
}

// ownCapp returns the Capp's read error (not found included), or
// ErrNameTaken when the Capp of the app's name does not track its image.
func (r *Runtime) ownCapp(ctx context.Context, c ports.Caller, d ports.Deploy) error {
	cp, err := r.backend.GetCapp(ctx, c, d.Ref.Cluster, d.Ref.Namespace, d.Ref.App)
	if err != nil {
		return err
	}
	if owned, known := owner(cp.Labels, d.Ref.App); known {
		if owned {
			return nil
		}
		return fmt.Errorf("%w: Capp %s in %s belongs to the studio app %s; choose another app name", ports.ErrNameTaken, d.Ref.App, d.Ref.Namespace, cp.Labels[AppLabel])
	}
	// Published before labels: it is this app's when it tracks its image.
	if cp.ImageUpdate == nil || cp.ImageUpdate.Repository != imageRepository(d.Image) {
		return fmt.Errorf("%w: Capp %s exists in %s and does not track this app's image; choose another app name", ports.ErrNameTaken, d.Ref.App, d.Ref.Namespace)
	}
	return nil
}

// ownFunction is ownCapp for a function: it must load this app's repository.
func (r *Runtime) ownFunction(ctx context.Context, c ports.Caller, d ports.Deploy, fn string) error {
	name := FunctionName(d.Ref.App, fn)
	f, err := r.backend.GetFunction(ctx, c, d.Ref.Cluster, d.Ref.Namespace, name)
	if err != nil {
		return err
	}
	if owned, known := owner(f.Labels, d.Ref.App); known {
		if owned {
			return nil
		}
		return fmt.Errorf("%w: function %s in %s belongs to the studio app %s; rename the function", ports.ErrNameTaken, name, d.Ref.Namespace, f.Labels[AppLabel])
	}
	// Published before labels: it is this app's when it loads its repository.
	if d.Repo.CloneURL == "" || f.Source.URL != d.Repo.CloneURL {
		return fmt.Errorf("%w: function %s exists in %s and is not this app's; rename the function", ports.ErrNameTaken, name, d.Ref.Namespace)
	}
	return nil
}

// Apply ensures the runtime Secret, the main Capp and the functions.
func (r *Runtime) Apply(ctx context.Context, c ports.Caller, d ports.Deploy) (ports.DeployResult, error) {
	m := d.Manifest
	if err := r.check(m); err != nil {
		return ports.DeployResult{}, err
	}
	cl, ok := r.cfg.Cluster(d.Ref.Cluster)
	if !ok {
		return ports.DeployResult{}, fmt.Errorf("cluster %q is not configured in studio", d.Ref.Cluster)
	}
	if err := r.ensureSecret(ctx, c, d.Ref); err != nil {
		return ports.DeployResult{}, fmt.Errorf("runtime Secret: %w", err)
	}
	host := cl.AppHost(d.Ref.App, d.Ref.Namespace)
	if err := r.applyCapp(ctx, c, d, r.cappRequest(d)); err != nil {
		return ports.DeployResult{}, fmt.Errorf("deploy Capp %s: %w", d.Ref.App, err)
	}
	var names []string
	for _, f := range m.Spec.Functions {
		if err := r.applyFunction(ctx, c, d, f); err != nil {
			return ports.DeployResult{Functions: names}, fmt.Errorf("function %s: %w", f.Name, err)
		}
		names = append(names, f.Name)
	}
	for _, old := range d.PreviousFunctions {
		if slices.Contains(names, old) {
			continue
		}
		err := r.backend.DeleteFunction(ctx, c, d.Ref.Cluster, d.Ref.Namespace, FunctionName(d.Ref.App, old))
		if err != nil && !cappbackend.IsNotFound(err) {
			return ports.DeployResult{Functions: append(names, old)}, fmt.Errorf("deleting function %s: %w", old, err)
		}
	}
	return ports.DeployResult{Functions: names, URL: "https://" + host}, nil
}

func randomToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// ownSecret returns the runtime Secret's read error (not found included), or
// ErrNameTaken when it is labelled for another app. One without the label
// predates labels and is this app's: its name is studio's own.
func (r *Runtime) ownSecret(ctx context.Context, c ports.Caller, ref ports.RepoRef) error {
	_, err := r.secret(ctx, c, ref)
	return err
}

func (r *Runtime) secret(ctx context.Context, c ports.Caller, ref ports.RepoRef) (secrets.SecretResponse, error) {
	name := SecretName(ref.App)
	s, err := r.backend.GetSecret(ctx, c, ref.Cluster, ref.Namespace, name)
	if err != nil {
		return s, err
	}
	if owned, known := owner(s.Labels, ref.App); known && !owned {
		return s, fmt.Errorf("%w: Secret %s in %s belongs to the studio app %s", ports.ErrNameTaken, name, ref.Namespace, s.Labels[AppLabel])
	}
	return s, nil
}

// ensureSecret creates the runtime Secret once; an existing one is kept, so
// the data token never changes. One from before labels gets the app label,
// with its data unchanged.
func (r *Runtime) ensureSecret(ctx context.Context, c ports.Caller, ref ports.RepoRef) error {
	name := SecretName(ref.App)
	existing, err := r.secret(ctx, c, ref)
	if err == nil {
		if _, known := owner(existing.Labels, ref.App); !known {
			_, err = r.backend.UpdateSecret(ctx, c, ref.Cluster, ref.Namespace, name, secrets.SecretUpdateRequest{Data: existing.Data, Labels: appLabels(ref)})
		}
		return err
	}
	if !cappbackend.IsNotFound(err) {
		return err
	}
	tok, err := randomToken()
	if err != nil {
		return err
	}
	_, err = r.backend.CreateSecret(ctx, c, ref.Cluster, ref.Namespace, secrets.SecretRequest{Name: name, Type: "Opaque", Labels: appLabels(ref), Data: map[string]string{
		"RCS_DATA_PROVIDER": dataProviderHTTP,
		"RCS_DATA_URL":      fmt.Sprintf("http://%s.%s.svc.cluster.local/_rcs/data", ref.App, ref.Namespace),
		tokenKey:            tok,
		"RCS_APP_ID":        ref.ID(),
	}})
	if cappbackend.IsConflict(err) {
		return nil
	}
	return err
}

// imageRepository strips the tag from an image reference.
func imageRepository(image string) string {
	if i := strings.LastIndex(image, ":"); i > strings.LastIndex(image, "/") {
		return image[:i]
	}
	return image
}

func (r *Runtime) cappRequest(d ports.Deploy) capps.CappRequest {
	m, ref := d.Manifest, d.Ref
	env := make([]capps.EnvVar, 0, len(m.Spec.Service.Env))
	for _, e := range m.Spec.Service.Env {
		env = append(env, capps.EnvVar{Name: e.Name, Value: e.Value})
	}
	env = append(env,
		capps.EnvVar{Name: "RCS_APP_ID", Value: ref.ID()},
		capps.EnvVar{Name: "RCS_DATA_PROVIDER", Value: "sqlite"},
		capps.EnvVar{Name: "RCS_DATA_SQLITE_PATH", Value: sqliteDB},
		capps.EnvVar{Name: tokenKey, ValueFrom: &capps.EnvVarSource{SecretKeyRef: &capps.KeySelector{Name: SecretName(ref.App), Key: tokenKey}}},
		capps.EnvVar{Name: "RCS_AUTH_MODE", Value: "broker"},
	)
	for _, e := range r.auth.AppEnv(ref) {
		env = append(env, capps.EnvVar{Name: e.Name, Value: e.Value})
	}
	size := m.Spec.Service.Size
	if size == "" {
		size = r.opts.Size
	}
	var port *int32
	if m.Spec.Service.Port > 0 {
		p := int32(m.Spec.Service.Port)
		port = &p
	}
	one := int32(1)
	tag := d.Revision // the tag the ImageBuild pushes this revision as
	// No RouteSpec: Knative already serves the app on its default hostname, and
	// a route for that same name conflicts with the Capp webhooks.
	return capps.CappRequest{
		Name:          ref.App,
		Labels:        appLabels(ref),
		ContainerName: container,
		ImageUpdate:   &capps.ImageUpdate{Repository: imageRepository(d.Image), CredentialsSecretRef: r.refs.Registry, Tag: &tag},
		ContainerPort: port,
		Size:          capps.CappSize(size),
		// SQLite has one writer (spec D8). Without its own activationScale the
		// Capp gets the CappConfig's, 3 by default, and the webhook rejects a
		// maxReplicas below it.
		ScaleSpec: capps.ScaleSpec{MaxReplicas: &one, ActivationScale: &one},
		Env:       env,
		NFSVolumes: []capps.NFSVolume{{Name: "data", Server: r.cfg.NFS.Server, Capacity: r.cfg.NFS.Capacity,
			Path: path.Join(r.cfg.NFS.ExportPath, ref.Cluster, ref.Namespace, DataDir(ref.App, d.DataID))}},
		VolumeMounts:     []capps.VolumeMount{{Name: "data", MountPath: dataPath}},
		ImagePullSecrets: []string{r.refs.Registry},
	}
}

// DataDir is the app's directory under <exportPath>/<cluster>/<namespace>:
// <app>_<dataID>, or <app> for an app created before data ids. App names
// have no underscore, so neither form can be another app's.
func DataDir(app, dataID string) string {
	if dataID == "" {
		return app
	}
	return app + "_" + dataID
}

// applyCapp creates the Capp, or replaces its spec when it exists.
func (r *Runtime) applyCapp(ctx context.Context, c ports.Caller, d ports.Deploy, req capps.CappRequest) error {
	ref := d.Ref
	err := r.ownCapp(ctx, c, d)
	if cappbackend.IsNotFound(err) {
		_, err = r.backend.CreateCapp(ctx, c, ref.Cluster, ref.Namespace, req)
		if !cappbackend.IsConflict(err) {
			return err
		}
	} else if err != nil {
		return err
	}
	_, err = r.backend.UpdateCapp(ctx, c, ref.Cluster, ref.Namespace, ref.App, req)
	return err
}

func (r *Runtime) applyFunction(ctx context.Context, c ports.Caller, d ports.Deploy, f manifest.Function) error {
	noBuild := false
	req := cfunc.FunctionRequest{
		Name:   FunctionName(d.Ref.App, f.Name),
		Labels: appLabels(d.Ref),
		Pool:   r.cfg.Cfunc.Pool,
		// The folder, not the bundle in it: newer capp-backends refuse a file.
		// index.js is its one script, so the Node runtime needs no entrypoint.
		Source: cfunc.FunctionSource{URL: d.Repo.CloneURL, Ref: d.Revision,
			Path: "functions/" + f.Name + "/dist", Build: &noBuild},
		SecretVolumes: []cfunc.SecretVolume{{SecretName: SecretName(d.Ref.App)}},
	}
	for i, t := range f.Triggers {
		switch t.Type {
		case triggerHTTP:
			req.Triggers = append(req.Triggers, cfunc.FunctionTrigger{Name: fmt.Sprintf("http-%d", i), Type: triggerHTTP, Path: t.Path, Methods: []string{t.Method}})
		case "cron":
			req.Triggers = append(req.Triggers, cfunc.FunctionTrigger{Name: fmt.Sprintf("cron-%d", i), Type: "cron", Schedule: t.Schedule})
		}
	}
	_, err := r.backend.CreateFunction(ctx, c, d.Ref.Cluster, d.Ref.Namespace, req)
	if cappbackend.IsConflict(err) {
		if err := r.ownFunction(ctx, c, d, f.Name); err != nil {
			return err
		}
		_, err = r.backend.UpdateFunction(ctx, c, d.Ref.Cluster, d.Ref.Namespace, req.Name, req)
		return err
	}
	return err
}

func conditionTrue(cs []capps.ConditionResponse, typ string) (bool, string, bool) {
	for _, c := range cs {
		if c.Type == typ {
			return c.Status == "True", c.Message, true
		}
	}
	return false, "", false
}

// Status reports the main Capp's readiness and the digest it runs.
func (r *Runtime) Status(ctx context.Context, c ports.Caller, ref ports.RepoRef) (ports.RuntimeStatus, error) {
	cp, err := r.backend.GetCapp(ctx, c, ref.Cluster, ref.Namespace, ref.App)
	if err != nil {
		return ports.RuntimeStatus{}, err
	}
	var st ports.RuntimeStatus
	st.Ready, st.Message, _ = conditionTrue(cp.Status.Conditions, "Ready")
	resolved, msg, found := conditionTrue(cp.Status.Conditions, "ImageUpdateResolved")
	if iu := cp.Status.ImageUpdate; iu != nil {
		st.ResolvedDigest = iu.ResolvedDigest
		if !found {
			resolved, msg, found = conditionTrue(iu.Conditions, "ImageUpdateResolved")
		}
	}
	st.ImageResolved = resolved
	if st.Message == "" && found && !resolved {
		st.Message = msg
	}
	return st, nil
}

// Remove deletes the app's functions, then its main Capp, then its runtime
// Secret, which the others mount. An object of those names that is not this
// app's (ErrNameTaken) is left alone, so a delete never removes another
// app's or a hand-made object; a missing one is fine.
func (r *Runtime) Remove(ctx context.Context, c ports.Caller, d ports.Deploy) error {
	ref := d.Ref
	gone := func(err error) bool { return cappbackend.IsNotFound(err) || errors.Is(err, ports.ErrNameTaken) }
	for _, fn := range d.PreviousFunctions {
		name := FunctionName(ref.App, fn)
		if err := r.ownFunction(ctx, c, d, fn); gone(err) {
			continue
		} else if err != nil {
			return fmt.Errorf("reading function %s: %w", name, err)
		}
		if err := r.backend.DeleteFunction(ctx, c, ref.Cluster, ref.Namespace, name); err != nil && !cappbackend.IsNotFound(err) {
			return fmt.Errorf("deleting function %s: %w", name, err)
		}
	}
	if err := r.ownCapp(ctx, c, d); err != nil && !gone(err) {
		return fmt.Errorf("reading Capp %s: %w", ref.App, err)
	} else if err == nil {
		if err := r.backend.DeleteCapp(ctx, c, ref.Cluster, ref.Namespace, ref.App); err != nil && !cappbackend.IsNotFound(err) {
			return fmt.Errorf("deleting Capp %s: %w", ref.App, err)
		}
	}
	name := SecretName(ref.App)
	if _, err := r.secret(ctx, c, ref); err != nil && !gone(err) {
		return fmt.Errorf("reading Secret %s: %w", name, err)
	} else if err == nil {
		if err := r.backend.DeleteSecret(ctx, c, ref.Cluster, ref.Namespace, name); err != nil && !cappbackend.IsNotFound(err) {
			return fmt.Errorf("deleting Secret %s: %w", name, err)
		}
	}
	return nil
}

var _ ports.Runtime = (*Runtime)(nil)
