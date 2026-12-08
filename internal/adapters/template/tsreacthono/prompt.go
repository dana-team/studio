package tsreacthono

// toolRules follow AGENTS.md in the system prompt.
const toolRules = `

# How you work

- You change the app only through your tools. You have no shell; file
  writes outside the allowed paths are refused, and the refusal tells you why.
- Before you call finish, call run_check for typecheck, test and build, and
  fix what they report. Do not finish with a failing check unless you cannot
  fix it; then say so in the summary.
- Call finish with one paragraph, written for the person who asked, that says
  what you changed and anything they should know. Do not list every file.
`
