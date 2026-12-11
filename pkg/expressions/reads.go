package expressions

import (
	"fmt"
	"maps"
	"strings"
)

// stringExpressionArgs are the functions that compile one of their arguments, a string, into an
// expression when they run: by the index of that argument, and whether the expression reads the
// function's own item (_, with _.value, _.index and _.key) rather than outer variables. Accessors
// sees only a string there, not what the expression in it reads. eval, map and the wildcard map
// can hand what it reads to the outer machine to resolve; filter cannot, but its string is read
// all the same, so no function hides a read.
var stringExpressionArgs = map[string]struct {
	index int
	item  bool
}{
	"eval":        {index: 0},
	"map":         {index: 1, item: true},
	"filter":      {index: 1, item: true},
	wildcardMapFn: {index: 1, item: true},
}

// Usage is what an expression reads, calls and computes when it runs, including inside the
// strings that eval, map, filter and wildcards compile (see Uses).
type Usage struct {
	// Reads are the variables it reads, as Accessors names them. The item of map, filter and a
	// wildcard (_ and what is under it) is left out of the reads of the expression around them.
	Reads map[string]struct{}
	// Calls are the functions it calls, by name. A wildcard (a.*.b) calls _wc.
	Calls map[string]struct{}
	// Operators counts each operator it applies, such as "+", once per place it is written.
	Operators map[string]int
	// ExtraArguments counts, by function, the arguments its calls pass after the first, spread or
	// not, summed over the places it is called: string(a, b, c) adds 2 to "string". A function that
	// joins its arguments, as string and hash do, repeats a value once for each.
	ExtraArguments map[string]int
	// Compiled are the strings it hands eval, map, filter and wildcards to compile, in the order
	// they are written, each with its own Usage. Those Usages keep the item's reads.
	Compiled []CompiledString
}

// CompiledString is a string an expression hands a function to compile when it runs.
type CompiledString struct {
	// Function is the function that compiles it: eval, map, filter or _wc.
	Function string
	// Expression is the string.
	Expression string
	// Usage is what the string reads, calls and computes, with the item's reads (_ and under it).
	Usage Usage
	// Accessor is true when the string only reads a variable, such as _.value.status.
	Accessor bool
}

func newUsage() Usage {
	return Usage{
		Reads:          make(map[string]struct{}),
		Calls:          make(map[string]struct{}),
		Operators:      make(map[string]int),
		ExtraArguments: make(map[string]int),
	}
}

// Uses returns every variable exp reads, every function it calls and every operator it applies
// when it runs: those of its own tree, and those of the expressions that eval, map, filter and
// wildcards (a.*.b, which is _wc(a, "_.value.b")) compile from a string argument, which
// Accessors and Functions cannot see. Each such string is read with Parse, so nothing runs. It has
// to be a fixed string: one built when the expression runs, or one a spread list could put in its
// place, could read or call anything, so it is an error. A check of an untrusted expression uses
// Uses, not Accessors and Functions.
func Uses(exp Expression) (Usage, error) {
	u := newUsage()
	if err := u.collect(exp); err != nil {
		return Usage{}, err
	}
	return u, nil
}

// Reads returns the variables exp reads when it runs, as Uses finds them.
func Reads(exp Expression) (map[string]struct{}, error) {
	u, err := Uses(exp)
	if err != nil {
		return nil, err
	}
	return u.Reads, nil
}

func (u *Usage) collect(exp Expression) error {
	switch e := exp.(type) {
	case nil, *static:
		return nil
	case *accessor:
		// Its fallback reads the same variable a part at a time, so it is left out, as Accessors
		// leaves it out.
		u.Reads[e.name] = struct{}{}
		return nil
	case *propertyAccessor:
		return u.collect(e.value)
	case *negative:
		return u.collect(e.expr)
	case *math:
		u.Operators[string(e.operator)]++
		if err := u.collect(e.left); err != nil {
			return err
		}
		return u.collect(e.right)
	case *conditional:
		for _, part := range []Expression{e.condition, e.truthy, e.falsy} {
			if err := u.collect(part); err != nil {
				return err
			}
		}
		return nil
	case *call:
		u.Calls[e.name] = struct{}{}
		if len(e.args) > 1 {
			u.ExtraArguments[e.name] += len(e.args) - 1
		}
		for _, arg := range e.args {
			if err := u.collect(arg.Expression); err != nil {
				return err
			}
		}
		return u.collectString(e)
	default:
		maps.Copy(u.Reads, exp.Accessors())
		maps.Copy(u.Calls, exp.Functions())
		return nil
	}
}

// collectString adds what the expression in a call's string argument reads, calls and computes,
// when the call compiles one. A spread at or before that argument is refused first: it expands
// into any number of arguments when the call runs, so map([[1], "execution.status"]...) has one
// argument in the tree and two when it runs. Without a spread, a call with too few arguments
// fails when it runs, so it reads nothing.
func (u *Usage) collectString(c *call) error {
	fn, ok := stringExpressionArgs[c.name]
	if !ok {
		return nil
	}
	for i := 0; i < len(c.args) && i <= fn.index; i++ {
		if c.args[i].Spread {
			return fmt.Errorf("%s() takes its expression as a fixed string, not from a spread list: %s", c.name, c.String())
		}
	}
	if len(c.args) <= fn.index {
		return nil
	}
	arg := c.args[fn.index]
	value := arg.Static()
	if value == nil || !value.IsString() {
		return fmt.Errorf("%s() takes its expression as a fixed string, not one built when it runs: %s", c.name, c.String())
	}
	str, _ := value.StringValue()
	parsed, err := Parse(str)
	if err != nil {
		return fmt.Errorf("%s() has an expression that is not valid: %q: %w", c.name, str, err)
	}
	inner := newUsage()
	if err := inner.collect(parsed); err != nil {
		return err
	}
	_, bare := parsed.(*accessor)
	u.Compiled = append(u.Compiled, CompiledString{Function: c.name, Expression: str, Usage: inner, Accessor: bare})
	maps.Copy(u.Calls, inner.Calls)
	for fn, n := range inner.ExtraArguments {
		u.ExtraArguments[fn] += n
	}
	for op, n := range inner.Operators {
		u.Operators[op] += n
	}
	for name := range inner.Reads {
		if fn.item && (name == "_" || strings.HasPrefix(name, "_.")) {
			continue
		}
		u.Reads[name] = struct{}{}
	}
	return nil
}
