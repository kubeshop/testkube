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
// Such a check asks Reads, not Accessors, which variables the expression reads. eval, map, filter
// and wildcards (a.*.b is _wc(a, "_.value.b")) compile a string argument when they run, and
// Accessors sees only the string: eval("secrets.token") reads secrets unseen. Reads parses those
// strings too, and refuses one built at run time, which no check can read.
package expressions
