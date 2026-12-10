package expressions

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func readNames(t *testing.T, exp string) []string {
	t.Helper()
	parsed, err := Parse(exp)
	require.NoError(t, err)
	reads, err := Reads(parsed)
	require.NoError(t, err)
	names := make([]string, 0, len(reads))
	for name := range reads {
		names = append(names, name)
	}
	return names
}

// Reads sees what the strings of eval, map, filter and wildcards read, which Accessors cannot.
func TestReads_SeesIntoCompiledStrings(t *testing.T) {
	for exp, want := range map[string][]string{
		`executions.passed && execution.status == "passed"`:         {"executions.passed", "execution.status"},
		`eval("secrets.token != ''")`:                               {"secrets.token"},
		`eval("eval('env.FOO')")`:                                   {"env.FOO"},
		`len(map(list(1), "secrets.token")) > 0`:                    {"secrets.token"},
		`len(map(executions, "_.value.status")) > 0`:                {"executions"},
		`len(filter(executions, "_.value.passed && config.x")) > 0`: {"executions", "config.x"},
		`len(executions.*.status) > 0`:                              {"executions"},
		`executions.passed ? eval("a") : -eval("b")`:                {"executions.passed", "a", "b"},
		`jq(executions, ".[] | .status") != ""`:                     {"executions"},
	} {
		t.Run(exp, func(t *testing.T) {
			parsed, err := Parse(exp)
			require.NoError(t, err)
			for _, hidden := range want {
				if _, ok := parsed.Accessors()[hidden]; !ok {
					t.Logf("Accessors misses %s", hidden)
				}
			}
			assert.ElementsMatch(t, want, readNames(t, exp))
		})
	}
}

// A string built when the expression runs cannot be read, so it is an error, as is one that is
// not a valid expression.
func TestReads_Refuses(t *testing.T) {
	for exp, want := range map[string]string{
		`eval("secrets." + "token")`:         "fixed string",
		`eval(executions.passed)`:            "fixed string",
		`map(executions, string("_.value"))`: "fixed string",
		`eval("secrets.token &&")`:           "not valid",
		// One argument in the tree, two when it runs: the spread is refused before the count.
		`len(map([[1], "execution.status"]...)) > 0`: "spread",
		`eval(["secrets.token"]...)`:                 "spread",
		`filter(executions, ["config.x"]...)`:        "spread",
	} {
		t.Run(exp, func(t *testing.T) {
			parsed, err := Parse(exp)
			require.NoError(t, err)
			_, err = Reads(parsed)
			require.Error(t, err)
			assert.Contains(t, err.Error(), want)
		})
	}
}
