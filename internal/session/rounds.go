package session

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/dana-team/studio/internal/agent"
	"github.com/dana-team/studio/internal/cappbackend"
	"github.com/dana-team/studio/internal/ports"
)

// Round failure reasons, in round.failed events and Round.Reason.
const (
	ReasonStepLimit      = "step_limit"
	ReasonChecksFailed   = "checks_failed"
	ReasonModelError     = "model_error"
	ReasonAuthExpired    = "auth_expired"
	ReasonDraftMoved     = "draft_moved"
	ReasonWorkspaceError = "workspace_error"
	ReasonCancelled      = "cancelled"
	ReasonInterrupted    = "interrupted"
	ReasonInternal       = "internal_error"
)

// maxRequest bounds one message.
const maxRequest = 64 << 10

// SendMessage starts a round with the caller's request and returns its
// number. The round runs in the background with the caller's token; it is
// not tied to the request that started it.
func (s *Service) SendMessage(ctx context.Context, c ports.Caller, id, text string) (int, error) {
	sess, _, err := s.active(ctx, c, id)
	if err != nil {
		return 0, err
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return 0, userErr(http.StatusBadRequest, "EMPTY_MESSAGE", "the message is empty")
	}
	if len(text) > maxRequest {
		return 0, userErr(http.StatusBadRequest, "MESSAGE_TOO_LONG", "a message may be at most %d bytes", maxRequest)
	}
	// The session must still hold the app: a round of a session whose lease
	// went elsewhere would commit beside the new owner's.
	lock, held, err := s.d.Store.AcquireLock(ctx, sess.AppID, sess.ID, c.Username, LockTTL, s.d.Now())
	if err != nil {
		return 0, err
	}
	if !held {
		s.endTakenOver(sess)
		return 0, &LockedError{Owner: lock.Owner, ExpiresAt: lock.ExpiresAt}
	}
	return s.startRound(c, sess, text)
}

// startRound records the round and runs it in the background.
func (s *Service) startRound(c ports.Caller, sess ports.Session, request string) (int, error) {
	ctx := context.Background()
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return 0, userErr(http.StatusServiceUnavailable, "SHUTTING_DOWN", "studio is restarting; send the message again in a moment")
	}
	if s.d.Now().Before(s.d.RoundsFrom) {
		s.mu.Unlock()
		return 0, userErr(http.StatusServiceUnavailable, "STARTING", "studio has just restarted; send the message again in a moment")
	}
	r, err := s.d.Store.StartRound(ctx, sess.ID, request)
	if errors.Is(err, ports.ErrRoundRunning) && s.running[sess.ID] == nil {
		// A round left running by an earlier studio process: end it, then retry.
		if err = s.endOrphans(ctx, sess.ID); err == nil {
			r, err = s.d.Store.StartRound(ctx, sess.ID, request)
		}
	}
	if err != nil {
		s.mu.Unlock()
		return 0, err
	}
	rctx, cancel := context.WithCancel(ctx)
	rr := &runningRound{cancel: cancel, done: make(chan struct{})}
	s.running[sess.ID] = rr
	s.mu.Unlock()

	s.emit(sess.ID, "round.started", map[string]any{"round": r.N, "request": request}, true)
	go func() {
		defer func() {
			cancel()
			s.mu.Lock()
			delete(s.running, sess.ID)
			s.mu.Unlock()
			close(rr.done)
		}()
		s.finishRound(rctx, r, s.runRound(rctx, c, sess.ID, r))
	}()
	return r.N, nil
}

func (s *Service) endOrphans(ctx context.Context, sessionID string) error {
	rounds, err := s.d.Store.ListRounds(ctx, sessionID)
	if err != nil {
		return err
	}
	for _, r := range rounds {
		if r.Status == ports.RoundRunning {
			r.Status, r.Reason = ports.RoundFailed, ReasonInterrupted
			if err := s.d.Store.FinishRound(ctx, r); err != nil {
				return err
			}
			s.emit(sessionID, "round.failed", map[string]any{"round": r.N, "reason": ReasonInterrupted, "message": "studio restarted during this round"}, true)
		}
	}
	return nil
}

// previousUncommitted reports that round n-1 ended without a commit.
func (s *Service) previousUncommitted(ctx context.Context, sessionID string, n int) bool {
	rounds, err := s.d.Store.ListRounds(ctx, sessionID)
	if err != nil {
		return true
	}
	for _, r := range rounds {
		if r.N == n-1 {
			return r.Status != ports.RoundCommitted
		}
	}
	return false
}

// roundResult is what runRound did.
type roundResult struct {
	summary string
	sha     string
	err     error
}

// runRound ensures the workspace, runs the agent and commits its changes.
func (s *Service) runRound(ctx context.Context, c ports.Caller, sessionID string, r ports.Round) roundResult {
	sess, err := s.d.Store.GetSession(ctx, sessionID)
	if err != nil {
		return roundResult{err: err}
	}
	app, err := s.d.Store.GetApp(ctx, sess.AppID)
	if err != nil {
		return roundResult{err: err}
	}
	ws, err := s.d.Preview.Ensure(ctx, c, ports.WorkspaceSpec{Ref: app.Ref(), Owner: c})
	if err != nil {
		return roundResult{err: fmt.Errorf("%w: %w", agent.ErrWorkspace, err)}
	}
	if ws.URL != sess.WorkspaceURL || ws.Token != sess.WorkspaceToken {
		sess.WorkspaceURL, sess.WorkspaceToken = ws.URL, ws.Token
		if err := s.d.Store.UpdateSession(ctx, sess); err != nil {
			return roundResult{err: err}
		}
	}
	wsAgent := s.d.Preview.Agent(ws)
	tree, err := s.draftTree(ctx, sess, app)
	if err != nil {
		return roundResult{err: err}
	}
	// A workspace that lost its files (a restarted pod) gets the tree again
	// (spec D6), and so does one after a round that did not commit: its
	// kept edits may not all have reached the workspace.
	if listed, err := wsAgent.ListFiles(ctx); err != nil {
		return roundResult{err: fmt.Errorf("%w: %w", agent.ErrWorkspace, err)}
	} else if !slices.Contains(listed, "rcs-app.yaml") || s.previousUncommitted(ctx, sessionID, r.N) {
		if err := wsAgent.PutTree(ctx, tree); err != nil {
			return roundResult{err: fmt.Errorf("%w: %w", agent.ErrWorkspace, err)}
		}
		s.emit(sessionID, "workspace.restored", map[string]any{"files": len(tree)}, true)
	}
	history, err := s.history(ctx, sessionID, r.N)
	if err != nil {
		return roundResult{err: err}
	}
	files := &draftFiles{ctx: ctx, store: s.d.Store, sessionID: sessionID, tree: tree}
	cfg := s.d.Config.Agent
	res, err := agent.Run(ctx, agent.Deps{
		Model: s.d.Model, Workspace: wsAgent, Template: s.d.Template,
		Limits: agent.Limits{MaxSteps: cfg.MaxSteps, MaxCheckAttempts: cfg.MaxCheckAttempts, HistoryRounds: cfg.HistoryRounds, MaxRoundDuration: cfg.MaxRoundDuration},
	}, agent.Round{Request: r.Request, History: history}, files, func(typ string, data any, persist bool) {
		s.emit(sessionID, typ, data, persist)
	})
	if err != nil {
		return roundResult{err: err}
	}
	ov, err := s.d.Store.Overlay(ctx, sessionID)
	if err != nil {
		return roundResult{err: err}
	}
	if len(ov.Write) == 0 && len(ov.Delete) == 0 {
		return roundResult{summary: res.Summary}
	}
	sha, err := s.d.Git.Commit(ctx, repoOf(app), ports.BranchDraft, sess.DraftHead, ov, s.author(ctx, c), commitMessage(r.Request, res.Summary))
	if errors.Is(err, ports.ErrBaseMoved) {
		s.rebase(ctx, sess, app, wsAgent)
	}
	if err != nil {
		return roundResult{err: err}
	}
	if err := s.d.Store.ClearOverlay(ctx, sessionID); err != nil {
		return roundResult{err: err}
	}
	if sha == sess.DraftHead {
		// The overlay equalled the draft: nothing to commit.
		return roundResult{summary: res.Summary}
	}
	s.cacheTree(sessionID, sha, files.Tree())
	sess.DraftHead = sha
	if err := s.d.Store.UpdateSession(ctx, sess); err != nil {
		return roundResult{err: err}
	}
	return roundResult{summary: res.Summary, sha: sha}
}

// rebase moves a session whose draft branch changed outside it onto the new
// head. The overlay is kept, so the next round commits it on top (its files
// win), and the workspace gets the new tree.
func (s *Service) rebase(ctx context.Context, sess ports.Session, app ports.App, ws ports.WorkspaceAgent) {
	tree, head, err := s.d.Git.ReadTree(ctx, repoOf(app), ports.BranchDraft)
	if err != nil {
		s.d.Log.Error("reading the moved draft", "session", sess.ID, "error", err)
		return
	}
	s.cacheTree(sess.ID, head, tree)
	sess.DraftHead = head
	if err := s.d.Store.UpdateSession(ctx, sess); err != nil {
		s.d.Log.Error("moving the session to the new draft", "session", sess.ID, "error", err)
		return
	}
	if ov, err := s.d.Store.Overlay(ctx, sess.ID); err == nil {
		if err := ws.PutTree(ctx, apply(tree, ov)); err != nil {
			s.d.Log.Warn("uploading the moved draft", "session", sess.ID, "error", err)
		}
	}
}

// history is the session's committed rounds before n, as request/summary pairs.
func (s *Service) history(ctx context.Context, sessionID string, n int) ([]ports.Message, error) {
	rounds, err := s.d.Store.ListRounds(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	var h []ports.Message
	for _, r := range rounds {
		if r.N < n && r.Status == ports.RoundCommitted {
			h = append(h, ports.Message{Role: "user", Content: r.Request}, ports.Message{Role: "assistant", Content: r.Summary})
		}
	}
	return h, nil
}

func commitMessage(request, summary string) string {
	first, _, _ := strings.Cut(request, "\n")
	if r := []rune(strings.TrimSpace(first)); len(r) > 72 {
		first = string(r[:71]) + "…"
	}
	return "studio: " + strings.TrimSpace(first) + "\n\n" + request + "\n\n" + summary
}

// finishRound records the round's outcome and emits its event.
func (s *Service) finishRound(ctx context.Context, r ports.Round, res roundResult) {
	bg := context.Background()
	if res.err == nil {
		r.Status, r.Summary, r.CommitSHA = ports.RoundCommitted, res.summary, res.sha
		if err := s.d.Store.FinishRound(bg, r); err != nil {
			s.d.Log.Error("recording a round", "session", r.SessionID, "round", r.N, "error", err)
		}
		s.emit(r.SessionID, "round.committed", map[string]any{"round": r.N, "sha": res.sha, "summary": res.summary}, true)
		return
	}
	reason := reasonFor(ctx, res.err)
	r.Status, r.Reason = ports.RoundFailed, reason
	if reason == ReasonCancelled {
		r.Status = ports.RoundCancelled
	}
	if reason == ReasonInternal {
		s.d.Log.Error("round failed", "session", r.SessionID, "round", r.N, "error", res.err)
	}
	if err := s.d.Store.FinishRound(bg, r); err != nil {
		s.d.Log.Error("recording a round", "session", r.SessionID, "round", r.N, "error", err)
	}
	data := map[string]any{"round": r.N, "reason": reason, "message": failureMessage(reason, res.err)}
	var ce *agent.ChecksError
	if errors.As(res.err, &ce) {
		var failures []map[string]any
		for _, f := range ce.Failures {
			failures = append(failures, map[string]any{"check": f.Check, "exitCode": f.ExitCode, "timedOut": f.TimedOut, "output": f.Output})
		}
		data["checks"] = failures
	}
	s.emit(r.SessionID, "round.failed", data, true)
}

func reasonFor(ctx context.Context, err error) string {
	switch {
	case ctx.Err() != nil:
		return ReasonCancelled
	case cappbackend.IsUnauthorized(err):
		return ReasonAuthExpired
	case errors.Is(err, ports.ErrBaseMoved):
		return ReasonDraftMoved
	case errors.Is(err, agent.ErrStepLimit):
		return ReasonStepLimit
	case errors.Is(err, agent.ErrChecksFailed):
		return ReasonChecksFailed
	case errors.Is(err, agent.ErrModel):
		return ReasonModelError
	case errors.Is(err, agent.ErrWorkspace), errors.Is(err, ports.ErrWorkspaceNotReady):
		return ReasonWorkspaceError
	default:
		return ReasonInternal
	}
}

// failureMessage is what the user reads; internal errors stay in the log.
func failureMessage(reason string, err error) string {
	switch reason {
	case ReasonCancelled:
		return "The round was cancelled. Changes made so far are kept."
	case ReasonAuthExpired:
		return "Your login expired. Log in again and send the message again; changes made so far are kept."
	case ReasonDraftMoved:
		return "The studio/draft branch changed outside this session. Your changes are kept and will be committed on top of it with your next message."
	case ReasonInternal:
		return "Studio failed to finish the round. Changes made so far are kept; try again."
	default:
		return err.Error()
	}
}

// Cancel stops the session's running round, if any.
func (s *Service) Cancel(ctx context.Context, c ports.Caller, id string) error {
	if _, err := s.owned(ctx, c, id); err != nil {
		return err
	}
	s.mu.Lock()
	r := s.running[id]
	s.mu.Unlock()
	if r != nil {
		r.cancel()
	}
	return nil
}

// waitIdle waits until the session has no running round.
func (s *Service) waitIdle(id string) {
	s.mu.Lock()
	r := s.running[id]
	s.mu.Unlock()
	if r != nil {
		<-r.done
	}
}
