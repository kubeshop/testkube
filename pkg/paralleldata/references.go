package paralleldata

import (
	"encoding/json"
	"regexp"
	"strings"

	"github.com/kubeshop/testkube/pkg/expressions"
)

const stringRe = `"(?:[^"\\]|\\.)*"`

// callRe matches a parallel() call in a rendered expression, with its reference when that is a literal.
// It also matches any other string, so that a call inside of one is passed over.
var callRe = regexp.MustCompile(`\b(` + ParallelFn + `)\((?:(` + stringRe + `),)?|` + stringRe)

// References lists the parallel steps that the expressions in a value still read. The value is walked
// as JSON, so it may be a whole specification. dynamic reports that a reference is itself an
// expression, so any parallel step may be read.
func References(value interface{}) (refs map[string]bool, dynamic bool) {
	refs = map[string]bool{}
	raw, err := json.Marshal(value)
	if err != nil {
		return refs, false
	}
	var walked interface{}
	if err := json.Unmarshal(raw, &walked); err != nil {
		return refs, false
	}
	walkStrings(walked, func(text string) {
		for _, match := range callRe.FindAllStringSubmatch(render(text), -1) {
			if match[1] == "" {
				continue
			}
			var ref string
			if json.Unmarshal([]byte(match[2]), &ref) != nil {
				dynamic = true
				continue
			}
			refs[ref] = true
		}
	})
	return refs, dynamic
}

// render returns the expression in the text. A field holds either a template or a plain expression, such
// as a condition. Text that is neither cannot call anything, so it renders as nothing.
func render(text string) string {
	if !strings.Contains(text, ParallelFn) {
		return ""
	}
	compile := expressions.Compile
	if strings.Contains(text, "{{") {
		compile = expressions.CompileTemplate
	}
	expr, err := compile(text)
	if err != nil {
		return ""
	}
	return expr.String()
}

func walkStrings(value interface{}, fn func(text string)) {
	switch v := value.(type) {
	case string:
		fn(v)
	case []interface{}:
		for i := range v {
			walkStrings(v[i], fn)
		}
	case map[string]interface{}:
		for key := range v {
			walkStrings(v[key], fn)
		}
	}
}
