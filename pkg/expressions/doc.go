// Package expressions parses, simplifies and resolves the expressions of a test workflow, for
// example `{{ config.message }}`.
//
// # Errors
//
// A finalizer that cannot resolve a variable returns ErrUnknownVariable. The accessor wraps it in
// UndefinedError, which names the variable for the user: `<name> is not defined`. A caller that
// needs the kind of the error uses errors.Is with ErrUnknownVariable. A caller that needs the name
// uses errors.As with UndefinedError. So no caller reads the text of the error.
//
// # Untrusted expressions
//
// Compile resolves what it can, so it runs every function whose arguments are constant: checking
// an expression with it can take any amount of time and memory (len(range(1000000000000)) asks
// for terabytes). Parse builds the same tree without calling anything, so a check of an expression
// someone else wrote, such as the pass of a Quality Gate check, uses Parse.
//
// Such a check asks Uses (or Reads), not Accessors and Functions, which variables the expression
// reads and which functions it calls. eval, map, filter and wildcards (a.*.b is _wc(a,
// "_.value.b")) compile a string argument when they run, and Accessors and Functions see only the
// string: eval("secrets.token") reads secrets unseen, and eval("range(1000000000000)") calls range
// unseen. Uses parses those strings too, and refuses one built at run time or put in place by a
// spread, which no check can read. Parse bounds only the check: running the expression later costs
// what it computes, and the evaluator sets no limit on that. Limiting the functions by name is not
// enough: range and jq make values from a number, but nesting tojson, map or string + also
// multiplies size. A caller that runs untrusted expressions keeps them to a subset whose values
// cannot grow, using what Uses returns: the calls, the count of each operator, the arguments each
// function is passed after its first (string(a, a, a) repeats a as a + a + a does), and each compiled
// string with its own usage (the Quality Gate pass in pkg/controlplane/declarative is one).
package expressions
