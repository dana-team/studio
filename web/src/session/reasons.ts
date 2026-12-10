// Plan 3's round failure reasons (internal/session/rounds.go), each as a
// sentence and what to do next.
export interface Reason {
  text: string;
  next: string;
}

export const reasons: Record<string, Reason> = {
  step_limit: {
    text: "The change took more steps than one round allows.",
    next: "Changes so far are kept. Send a smaller request, or say what to finish next.",
  },
  checks_failed: {
    text: "The app's checks (typecheck, tests or build) kept failing.",
    next: "Changes so far are kept. Look at the check output, then describe what should change.",
  },
  model_error: {
    text: "The model could not be reached or gave an unusable answer.",
    next: "Changes so far are kept. Send the message again in a moment.",
  },
  auth_expired: {
    text: "Your login expired during the round.",
    next: "Log in again and send the message again; changes so far are kept.",
  },
  draft_moved: {
    text: "The studio/draft branch changed outside this session.",
    next: "Your changes are kept and are committed on top of it with your next message.",
  },
  workspace_error: {
    text: "The preview workspace stopped responding.",
    next: "Changes so far are kept. Send the message again; if it keeps failing, end the session and open the editor again.",
  },
  cancelled: {
    text: "The round was cancelled.",
    next: "Changes made so far are kept.",
  },
  interrupted: {
    text: "Studio restarted during this round.",
    next: "Changes so far are kept. Send the message again.",
  },
  internal_error: {
    text: "Studio failed to finish the round.",
    next: "Changes so far are kept. Try again; if it keeps failing, tell your studio administrator.",
  },
};

const unknown: Reason = { text: "The round failed.", next: "Changes so far are kept. Try again." };

export function reasonFor(code: string | undefined): Reason {
  return (code && reasons[code]) || unknown;
}
