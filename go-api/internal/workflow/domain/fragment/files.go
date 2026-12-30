package fragment

import (
	"embed"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// Dify 1.21.1 services/workflow_generation/guides and the shared difyctl
// build-workflow/dsl.md. Only names in the index are readable by the model.
//
//go:embed guides/workflow/*.md
var guides embed.FS

const guideIndex = `/workflow/dsl.md: Shared Workflow/Chatflow DSL invariants (ignore difyctl CLI commands; use canvas tools)
/workflow/variables.md: Start, selectors and input/output bindings
/workflow/connections.md: Placement, rewiring, deletion and scope
/workflow/iteration.md: Mapping arrays and collecting outputs
/workflow/loop.md: Loop variables, exits and collect_via repairs
/workflow/branching.md: Conditions, classification and failure paths
/workflow/node-configuration.md: Node updates, Python, models and plugins`

const FileUnavailable = "File or offset unavailable"
const FileSaved = "Saved"

var scratchName = regexp.MustCompile(`^/scratch/[A-Za-z0-9_][A-Za-z0-9_.-]{0,63}$`)

// TaskFiles lives for one generation. It has no filesystem access and
// accepts only the public summary, never the editor's private Draft.
type TaskFiles map[string]string

func NewTaskFiles(c Canvas) TaskFiles {
	f := TaskFiles{"/canvas.json": jsonText(c), "/dsl.md": guideIndex}
	for line := range strings.SplitSeq(guideIndex, "\n") {
		path, _, _ := strings.Cut(line, ":")
		data, err := guides.ReadFile("guides" + path)
		if err != nil {
			panic(err)
		}
		f[path] = string(data)
	}
	return f
}

func (f TaskFiles) List() []string {
	paths := make([]string, 0, len(f))
	for path := range f {
		paths = append(paths, path)
	}
	slices.Sort(paths)
	return paths
}

// Read offsets are Unicode character indices. Scratch quotas count bytes.
func (f TaskFiles) Read(path string, offset int) string {
	s, ok := f[path]
	if !ok || offset < 0 {
		return FileUnavailable
	}
	for offset > 0 && len(s) > 0 {
		_, size := utf8.DecodeRuneInString(s)
		s = s[size:]
		offset--
	}
	n := 0
	for i := range s {
		if n == 8192 {
			return s[:i]
		}
		n++
	}
	return s
}

func (f TaskFiles) Write(path, content string) string {
	if !scratchName.MatchString(path) {
		return "Use a plain filename under /scratch/"
	}
	count, bytes := 1, len(content)
	for key, value := range f {
		if key != path && strings.HasPrefix(key, "/scratch/") {
			count++
			bytes += len(value)
		}
	}
	if count > 8 || bytes > 16384 {
		return "Scratch limit reached"
	}
	f[path] = content
	return FileSaved
}
