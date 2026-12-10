package expressions

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Parse builds the tree without calling anything, so a call on constant arguments stays a call,
// where Compile runs it.
func TestParse_DoesNotCallFunctions(t *testing.T) {
	compiled, err := Compile(`len("abc")`)
	require.NoError(t, err)
	require.Equal(t, "3", compiled.String(), "precondition: Compile runs the call")

	parsed, err := Parse(`len("abc")`)
	require.NoError(t, err)
	assert.Equal(t, `len("abc")`, parsed.String())
}

// A call that would ask for terabytes if run is only read: its functions and accessors are known
// without running it.
func TestParse_UnboundedCallIsNotRun(t *testing.T) {
	parsed, err := Parse(`len(range(1000000000000)) > 0 && executions.passed`)
	require.NoError(t, err)
	assert.Contains(t, parsed.Functions(), "range")
	assert.Contains(t, parsed.Functions(), "len")
	assert.Contains(t, parsed.Accessors(), "executions.passed")
}

// A call that fails when run is no error to Parse, which only reads the syntax; a syntax error is
// one, with the same message as Compile's.
func TestParse_Errors(t *testing.T) {
	_, err := Compile(`int("abc") == 0`)
	require.Error(t, err, "precondition: running the call fails")
	_, err = Parse(`int("abc") == 0`)
	assert.NoError(t, err)

	_, parseErr := Parse(`executions.passed &&`)
	_, compileErr := Compile(`executions.passed &&`)
	require.Error(t, parseErr)
	assert.Equal(t, compileErr.Error(), parseErr.Error())
}
