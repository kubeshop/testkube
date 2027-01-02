package paralleldata

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestReferences(t *testing.T) {
	tests := map[string]struct {
		text    string
		refs    []string
		dynamic bool
	}{
		"a template":                         {text: `echo {{ parallel("seed", env.INDEX).outputs.value }}`, refs: []string{"seed"}},
		"a plain expression":                 {text: `parallel("seed", env.INDEX).status == "passed"`, refs: []string{"seed"}},
		"a single-quoted reference":          {text: `{{ parallel('seed', env.INDEX).status }}`, refs: []string{"seed"}},
		"several calls":                      {text: `{{ parallel("a", env.I).status }} {{ parallel("b", env.I).status }}`, refs: []string{"a", "b"}},
		"a call nested in another":           {text: `{{ parallel("a", int(parallel("b", env.I).outputs.next)).status }}`, refs: []string{"a", "b"}},
		"a reference that is an expression":  {text: `{{ parallel(env.STEP, 0).status }}`, dynamic: true},
		"a literal and an expression":        {text: `{{ parallel("a", env.I).status }}{{ parallel(env.STEP, 0).status }}`, refs: []string{"a"}, dynamic: true},
		"a call outside of a template":       {text: "const run = parallel(tasks);\nrun.start()"},
		"another function in the template":   {text: `parallel(1) {{ index }}`},
		"the word only":                      {text: `run in parallel`},
		"a template that cannot be compiled": {text: `parallel {{ .Values.go }`},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			refs, dynamic := References(map[string]interface{}{"steps": []interface{}{map[string]interface{}{"shell": tt.text}}})
			want := map[string]bool{}
			for _, ref := range tt.refs {
				want[ref] = true
			}
			assert.Equal(t, want, refs)
			assert.Equal(t, tt.dynamic, dynamic)
		})
	}

	refs, dynamic := References(func() {})
	assert.Empty(t, refs, "a value JSON cannot represent reads nothing")
	assert.False(t, dynamic)
}
