package gitlab

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/dana-team/studio/internal/ports"
)

// Access levels (GitLab).
const (
	Reporter  = 20
	Developer = 30
)

// Member is a direct member of a group.
type Member struct {
	ID          int    `json:"id"`
	Username    string `json:"username"`
	AccessLevel int    `json:"access_level"`
}

// APIError is a GitLab REST failure.
type APIError struct {
	Method, Path string
	Status       int
}

func (e *APIError) Error() string {
	return fmt.Sprintf("gitlab: %s %s: HTTP %d", e.Method, e.Path, e.Status)
}

var errNotFound = errors.New("not found")

func (p *Provider) do(ctx context.Context, method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, p.opts.URL+"/api/v4"+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("PRIVATE-TOKEN", p.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := p.hc.Do(req)
	if err != nil {
		return fmt.Errorf("gitlab: %s %s: %w", method, strings.SplitN(path, "?", 2)[0], p.redact(err))
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound {
		return errNotFound
	}
	if resp.StatusCode >= 300 {
		return &APIError{Method: method, Path: strings.SplitN(path, "?", 2)[0], Status: resp.StatusCode}
	}
	if out == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

type group struct {
	ID       int    `json:"id"`
	FullPath string `json:"full_path"`
}

type project struct {
	ID      int    `json:"id"`
	HTTPURL string `json:"http_url_to_repo"`
	WebURL  string `json:"web_url"`
	// MarkedForDeletionOn is set while the project waits out the instance's
	// deletion delay; MarkedForDeletionAt is its older name (Premium).
	MarkedForDeletionOn string `json:"marked_for_deletion_on"`
	MarkedForDeletionAt string `json:"marked_for_deletion_at"`
}

func (pr project) markedForDeletion() bool {
	return pr.MarkedForDeletionOn != "" || pr.MarkedForDeletionAt != ""
}

func (p *Provider) group(ctx context.Context, full string) (group, error) {
	var g group
	err := p.do(ctx, "GET", "/groups/"+url.PathEscape(full), nil, &g)
	return g, err
}

// ensureGroup creates each missing level of full below the root group, which must exist.
func (p *Provider) ensureGroup(ctx context.Context, full string) (int, error) {
	g, err := p.group(ctx, full)
	if err == nil {
		return g.ID, nil
	}
	if !errors.Is(err, errNotFound) {
		return 0, err
	}
	i := strings.LastIndex(full, "/")
	if i < 0 {
		return 0, fmt.Errorf("gitlab: root group %q does not exist or the token cannot see it", full)
	}
	parent, err := p.ensureGroup(ctx, full[:i])
	if err != nil {
		return 0, err
	}
	name := full[i+1:]
	err = p.do(ctx, "POST", "/groups", map[string]any{"name": name, "path": name, "parent_id": parent, "visibility": "private"}, &g)
	return g.ID, err
}

// EnsureRepo creates <root>/<cluster>/<namespace>/<app> and its groups when missing.
func (p *Provider) EnsureRepo(ctx context.Context, ref ports.RepoRef) (ports.Repo, bool, error) {
	ns := p.GroupPath(ref.Cluster, ref.Namespace)
	full := ns + "/" + ref.App
	var pr project
	err := p.do(ctx, "GET", "/projects/"+url.PathEscape(full), nil, &pr)
	if err == nil {
		if pr.markedForDeletion() {
			// Adopting it would lose the app when GitLab removes it.
			return ports.Repo{}, false, fmt.Errorf("%s: %w", pr.WebURL, ports.ErrRepoPendingDeletion)
		}
		return pr.repo(ref), false, nil
	}
	if !errors.Is(err, errNotFound) {
		return ports.Repo{}, false, err
	}
	gid, err := p.ensureGroup(ctx, ns)
	if err != nil {
		return ports.Repo{}, false, err
	}
	err = p.do(ctx, "POST", "/projects", map[string]any{"name": ref.App, "path": ref.App, "namespace_id": gid, "visibility": "private"}, &pr)
	if err != nil {
		return ports.Repo{}, false, err
	}
	return pr.repo(ref), true, nil
}

func (pr project) repo(ref ports.RepoRef) ports.Repo {
	r := ports.Repo{Ref: ref, CloneURL: pr.HTTPURL, WebURL: pr.WebURL}
	if pr.ID > 0 {
		r.ID = strconv.Itoa(pr.ID)
	}
	return r
}

// DeleteRepo marks <root>/<cluster>/<namespace>/<app> for deletion. GitLab
// answers 202 and, with delayed deletion (the default on Premium and
// Ultimate since 16.0, configurable per instance), keeps the project for
// the instance's deletion delay before removing it; without it, it removes
// the project in the background at once. A project already marked is not
// deleted again, so a retried delete never changes how long GitLab keeps it.
func (p *Provider) DeleteRepo(ctx context.Context, repo ports.Repo) (ports.RepoDeletion, error) {
	full := p.GroupPath(repo.Ref.Cluster, repo.Ref.Namespace) + "/" + repo.Ref.App
	var pr project
	err := p.do(ctx, "GET", "/projects/"+url.PathEscape(full), nil, &pr)
	if errors.Is(err, errNotFound) {
		return ports.RepoDeletion{}, fmt.Errorf("gitlab project %s: %w", full, ports.ErrNotFound)
	}
	if err != nil {
		return ports.RepoDeletion{}, err
	}
	d := ports.RepoDeletion{ID: strconv.Itoa(pr.ID)}
	if pr.markedForDeletion() {
		return d, nil
	}
	err = p.do(ctx, "DELETE", "/projects/"+d.ID, nil, nil)
	if errors.Is(err, errNotFound) {
		return ports.RepoDeletion{}, fmt.Errorf("gitlab project %s: %w", full, ports.ErrNotFound)
	}
	if err != nil {
		return ports.RepoDeletion{}, err
	}
	return d, nil
}

// RepoGone reports whether GitLab has removed the project. It looks the
// project up by id: newer GitLab versions rename a project when they mark
// it, so its path may no longer name it.
func (p *Provider) RepoGone(ctx context.Context, d ports.RepoDeletion) (bool, error) {
	if _, err := strconv.Atoi(d.ID); err != nil {
		return false, fmt.Errorf("gitlab: %q is not a project id", d.ID)
	}
	var pr project
	err := p.do(ctx, "GET", "/projects/"+d.ID, nil, &pr)
	if errors.Is(err, errNotFound) {
		return true, nil
	}
	return false, err
}

// MarkRepoAgain marks a project for deletion again when it was restored in
// GitLab after studio marked it. It finds the project by id, as RepoGone.
func (p *Provider) MarkRepoAgain(ctx context.Context, d ports.RepoDeletion) (bool, error) {
	if _, err := strconv.Atoi(d.ID); err != nil {
		return false, fmt.Errorf("gitlab: %q is not a project id", d.ID)
	}
	var pr project
	err := p.do(ctx, "GET", "/projects/"+d.ID, nil, &pr)
	if errors.Is(err, errNotFound) {
		return false, fmt.Errorf("gitlab project %s: %w", d.ID, ports.ErrNotFound)
	}
	if err != nil || pr.markedForDeletion() {
		return false, err
	}
	err = p.do(ctx, "DELETE", "/projects/"+d.ID, nil, nil)
	if errors.Is(err, errNotFound) {
		return false, fmt.Errorf("gitlab project %s: %w", d.ID, ports.ErrNotFound)
	}
	return err == nil, err
}

type user struct {
	ID       int    `json:"id"`
	Username string `json:"username"`
	Name     string `json:"name"`
}

func (p *Provider) user(ctx context.Context, username string) (user, bool, error) {
	var us []user
	if err := p.do(ctx, "GET", "/users?username="+url.QueryEscape(username), nil, &us); err != nil {
		return user{}, false, err
	}
	for _, u := range us {
		if u.Username == username {
			return u, true, nil
		}
	}
	return user{}, false, nil
}

// UserID looks a GitLab user up by username.
func (p *Provider) UserID(ctx context.Context, username string) (int, bool, error) {
	u, ok, err := p.user(ctx, username)
	return u.ID, ok, err
}

// AuthorFor fills a commit author's name and GitLab private commit email
// (<id>-<username>@users.noreply.<host>). A user GitLab does not know gets
// <username>@users.noreply.<host>.
func (p *Provider) AuthorFor(ctx context.Context, username string) (ports.Author, error) {
	a := ports.Author{Username: username, Name: username, Email: username + "@users.noreply." + p.host()}
	u, ok, err := p.user(ctx, username)
	if err != nil || !ok {
		return a, err
	}
	if u.Name != "" {
		a.Name = u.Name
	}
	a.Email = fmt.Sprintf("%d-%s@users.noreply.%s", u.ID, username, p.host())
	return a, nil
}

// GroupMembers lists the direct members of a group.
func (p *Provider) GroupMembers(ctx context.Context, groupPath string) ([]Member, error) {
	var all []Member
	for page := 1; ; page++ {
		var ms []Member
		if err := p.do(ctx, "GET", fmt.Sprintf("/groups/%s/members?per_page=100&page=%d", url.PathEscape(groupPath), page), nil, &ms); err != nil {
			return nil, err
		}
		all = append(all, ms...)
		if len(ms) < 100 {
			return all, nil
		}
	}
}

// SetMember adds the user to the group, or changes their level when already a member.
func (p *Provider) SetMember(ctx context.Context, groupPath string, userID, level int, existing bool) error {
	g := url.PathEscape(groupPath)
	if existing {
		return p.do(ctx, "PUT", fmt.Sprintf("/groups/%s/members/%d", g, userID), map[string]any{"access_level": level}, nil)
	}
	return p.do(ctx, "POST", "/groups/"+g+"/members", map[string]any{"user_id": userID, "access_level": level}, nil)
}

// RemoveMember removes a direct member.
func (p *Provider) RemoveMember(ctx context.Context, groupPath string, userID int) error {
	return p.do(ctx, "DELETE", fmt.Sprintf("/groups/%s/members/%d", url.PathEscape(groupPath), userID), nil, nil)
}

// ShareGroup shares groupPath with the group withGroupPath at level.
// Sharing again with the same group is a 409, which is success.
func (p *Provider) ShareGroup(ctx context.Context, groupPath, withGroupPath string, level int) error {
	with, err := p.group(ctx, withGroupPath)
	if err != nil {
		if errors.Is(err, errNotFound) {
			return fmt.Errorf("gitlab: group %q not found", withGroupPath)
		}
		return err
	}
	err = p.do(ctx, "POST", "/groups/"+url.PathEscape(groupPath)+"/share", map[string]any{"group_id": with.ID, "group_access": level}, nil)
	var ae *APIError
	if errors.As(err, &ae) && ae.Status == http.StatusConflict {
		return nil
	}
	return err
}
