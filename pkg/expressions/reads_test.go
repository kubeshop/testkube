package expressions

import (
	"maps"
	"slices"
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

// Uses also names every function the expression calls, inside the strings it compiles too, so a
// check can refuse range in eval("len(range(1000000000000))") without running anything.
func TestUses_CallsInCompiledStrings(t *testing.T) {
	for exp, want := range map[string][]string{
		`len(executions) > 0`:                          {"len"},
		`eval("len(range(1000000000000)) > 0")`:        {"eval", "len", "range"},
		`len(map(executions, "jq(_.value, '.')")) > 0`: {"len", "map", "jq"},
		`eval("eval('range(5)')")`:                     {"eval", "range"},
		`len(executions.*.status) > 0`:                 {"len", "_wc"},
	} {
		t.Run(exp, func(t *testing.T) {
			parsed, err := Parse(exp)
			require.NoError(t, err)
			u, err := Uses(parsed)
			require.NoError(t, err)
			assert.ElementsMatch(t, want, slices.Collect(maps.Keys(u.Calls)))
		})
	}
}

// Uses counts operators inside compiled strings too, and returns each string with its own usage,
// the item's reads kept, so a caller can tell a wildcard's bare path from a computed one.
func TestUses_OperatorsAndCompiledStrings(t *testing.T) {
	parsed, err := Parse(`"a" + execution.name + "b" == "x" && len(filter(executions, "_.value.name + 'c' != ''")) > len(executions.*.status)`)
	require.NoError(t, err)
	u, err := Uses(parsed)
	require.NoError(t, err)
	assert.Equal(t, 3, u.Operators["+"])
	require.Len(t, u.Compiled, 2)

	filter, wildcard := u.Compiled[0], u.Compiled[1]
	assert.Equal(t, "filter", filter.Function)
	assert.False(t, filter.Accessor)
	assert.Contains(t, filter.Usage.Reads, "_.value.name")
	assert.Equal(t, 1, filter.Usage.Operators["+"])

	assert.Equal(t, "_wc", wildcard.Function)
	assert.True(t, wildcard.Accessor, wildcard.Expression)
	assert.NotContains(t, u.Reads, "_.value.name", "the item is left out of the outer reads")
}

// Uses counts the arguments each call passes after its first, inside compiled strings too, so a
// check can bound the functions that join their arguments.
func TestUses_ExtraArguments(t *testing.T) {
	parsed, err := Parse(`string(a, b, c) + string(d) + hash(e, f) != "" && len(filter(g, "string(_.value, _.value) != ''")) > 0`)
	require.NoError(t, err)
	u, err := Uses(parsed)
	require.NoError(t, err)
	assert.Equal(t, 3, u.ExtraArguments["string"], "2 from string(a, b, c), 1 from the filter, none from string(d)")
	assert.Equal(t, 1, u.ExtraArguments["hash"])
	assert.Equal(t, 1, u.ExtraArguments["filter"])
	require.Len(t, u.Compiled, 1)
	assert.Equal(t, 1, u.Compiled[0].Usage.ExtraArguments["string"])
}
