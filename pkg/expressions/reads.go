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

// Reads returns every variable exp reads when it runs: its Accessors, and those of the expressions
// that eval, map, filter and wildcards (a.*.b, which is _wc(a, "_.value.b")) compile from a string
// argument, which Accessors cannot see. Each such string is read with Parse, so nothing runs. It
// has to be a fixed string: one built when the expression runs could read anything, so it is an
// error. The item of map, filter and a wildcard (_ and what is under it) is theirs and is left
// out. A check of which variables an untrusted expression may read uses Reads, not Accessors.
func Reads(exp Expression) (map[string]struct{}, error) {
	out := make(map[string]struct{})
	if err := collectReads(exp, out); err != nil {
		return nil, err
	}
	return out, nil
}

func collectReads(exp Expression, out map[string]struct{}) error {
	switch e := exp.(type) {
	case nil, *static:
		return nil
	case *accessor:
		// Its fallback reads the same variable a part at a time, so it is left out, as Accessors
		// leaves it out.
		out[e.name] = struct{}{}
		return nil
	case *propertyAccessor:
		return collectReads(e.value, out)
	case *negative:
		return collectReads(e.expr, out)
	case *math:
		if err := collectReads(e.left, out); err != nil {
			return err
		}
		return collectReads(e.right, out)
	case *conditional:
		for _, part := range []Expression{e.condition, e.truthy, e.falsy} {
			if err := collectReads(part, out); err != nil {
				return err
			}
		}
		return nil
	case *call:
		for _, arg := range e.args {
			if err := collectReads(arg.Expression, out); err != nil {
				return err
			}
		}
		return collectStringReads(e, out)
	default:
		maps.Copy(out, exp.Accessors())
		return nil
	}
}

// collectStringReads adds what the expression in a call's string argument reads, when the call
// compiles one. A spread at or before that argument is refused first: it expands into any number
// of arguments when the call runs, so map([[1], "execution.status"]...) has one argument in the
// tree and two when it runs. Without a spread, a call with too few arguments fails when it runs,
// so it reads nothing.
func collectStringReads(c *call, out map[string]struct{}) error {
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
	inner, err := Parse(str)
	if err != nil {
		return fmt.Errorf("%s() has an expression that is not valid: %q: %w", c.name, str, err)
	}
	reads := make(map[string]struct{})
	if err := collectReads(inner, reads); err != nil {
		return err
	}
	for name := range reads {
		if fn.item && (name == "_" || strings.HasPrefix(name, "_.")) {
			continue
		}
		out[name] = struct{}{}
	}
	return nil
}
