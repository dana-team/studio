package agent

import (
	"maps"
	"slices"
	"strings"

	"github.com/dana-team/studio/internal/ports"
)

const manifestPath = "rcs-app.yaml"

// reminder is sent once when the model answers without calling a tool.
const reminder = "Use your tools to make the change; call finish when you are done."

// systemPrompt is the template's prompt, then the app's files and its manifest.
func systemPrompt(tpl ports.Template, tree ports.FileTree) string {
	var b strings.Builder
	b.WriteString(tpl.SystemPrompt())
	b.WriteString("\n\n# The app's files\n\n")
	b.WriteString(fileList(tree))
	b.WriteString("\n\n# rcs-app.yaml\n\n```yaml\n")
	b.Write(tree[manifestPath])
	if m := tree[manifestPath]; len(m) > 0 && m[len(m)-1] != '\n' {
		b.WriteByte('\n')
	}
	b.WriteString("```\n")
	return b.String()
}

func fileList(tree ports.FileTree) string {
	return strings.Join(slices.Sorted(maps.Keys(tree)), "\n")
}

// history keeps the last n rounds (a request and its summary each).
func history(h []ports.Message, rounds int) []ports.Message {
	if n := 2 * rounds; len(h) > n {
		h = h[len(h)-n:]
	}
	return h
}
