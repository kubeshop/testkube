package expressions

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func slice(v ...interface{}) []interface{} {
	return v
}

func TestTokenizeSimple(t *testing.T) {
	operators := []string{"&&", "||", "!=", "<>", "==", "=", "+", "-", "*", ">", "<", "<=", ">=", "%", "**"}
	for _, op := range operators {
		assert.Equal(t, []token{tokenAccessor("a"), tokenMath(op), tokenAccessor("b")}, mustTokenize("a"+op+"b"))
	}
	assert.Equal(t, []token{tokenNot, tokenAccessor("abc")}, mustTokenize(`!abc`))
	assert.Equal(t, []token{tokenAccessor("a"), tokenTernary, tokenAccessor("b"), tokenTernarySeparator, tokenAccessor("c")}, mustTokenize(`a ? b : c`))
	assert.Equal(t, []token{tokenOpen, tokenAccessor("a"), tokenClose}, mustTokenize(`(a)`))
	assert.Equal(t, []token{tokenAccessor("a"), tokenOpen, tokenAccessor("b"), tokenComma, tokenJson(true), tokenClose}, mustTokenize(`a(b, true)`))
	assert.Equal(t, []token{tokenJson(noneValue)}, mustTokenize("null"))
	assert.Equal(t, []token{tokenJson(noneValue), tokenMath("+"), tokenJson(4.0)}, mustTokenize("null + 4"))
	assert.Equal(t, []token{tokenJson([]interface{}{1.0}), tokenPropertyAccessor("0")}, mustTokenize("[1].0"))
}

func TestTokenizeWildcard(t *testing.T) {
	assert.Equal(t, []token{tokenAccessor("a.b.c.*.d.e")}, mustTokenize(`a.b.c.*.d.e`))
	assert.Equal(t, []token{tokenAccessor("a.b.c.0.d.e")}, mustTokenize(`a.b.c.0.d.e`))
}

func TestTokenizeJson(t *testing.T) {
	assert.Equal(t, []token{tokenJson(1.0), tokenMath("+"), tokenJson(255.0)}, mustTokenize(`1 + 255`))
	assert.Equal(t, []token{tokenJson(1.6), tokenMath("+"), tokenJson(255.0)}, mustTokenize(`1.6 + 255`))
	assert.Equal(t, []token{tokenJson("abc"), tokenMath("+"), tokenJson("d")}, mustTokenize(`"abc" + "d"`))
	assert.Equal(t, []token{tokenJson(map[string]interface{}{"key1": "value1", "key2": "value2"})}, mustTokenize(`{"key1": "value1", "key2": "value2"}`))
	assert.Equal(t, []token{tokenJson(slice("a", "b"))}, mustTokenize(`["a", "b"]`))
	assert.Equal(t, []token{tokenJson(true)}, mustTokenize(`true`))
	assert.Equal(t, []token{tokenJson(false)}, mustTokenize(`false`))
}

func TestTokenizeSingleQuoteEscapes(t *testing.T) {
	assert.Equal(t, []token{tokenJson(`it's`)}, mustTokenize(`'it\'s'`))
	assert.Equal(t, []token{tokenJson(`C:\`), tokenMath("+"), tokenJson("dir")}, mustTokenize(`'C:\\' + 'dir'`))
	assert.Equal(t, []token{tokenJson(`\'`), tokenMath("+"), tokenJson("b")}, mustTokenize(`'\\\'' + 'b'`))
	assert.Equal(t, []token{
		tokenAccessor("split"), tokenOpen, tokenAccessor("path"), tokenComma, tokenJson(`\`), tokenClose,
		tokenMath("+"), tokenJson("b"),
	}, mustTokenize(`split(path, '\\') + 'b'`))
	assert.Equal(t, []token{tokenJson("a\nb")}, mustTokenize("'a\nb'"))

	_, _, err := tokenize(`'abc\'`, 0)
	assert.Error(t, err)
}

func TestTokenizeComplex(t *testing.T) {
	want := []token{
		tokenAccessor("env.value"), tokenMath("&&"), tokenOpen, tokenAccessor("env.alternative"), tokenMath("+"), tokenJson("cd"), tokenClose, tokenMath("=="), tokenJson("abc"),
		tokenTernary, tokenJson(10.5),
		tokenTernarySeparator, tokenNot, tokenAccessor("ignored"), tokenTernary, tokenOpen, tokenJson(14.0), tokenMath("+"), tokenJson(3.1), tokenMath("*"), tokenJson(5.0), tokenClose,
		tokenTernarySeparator, tokenAccessor("transform"), tokenOpen, tokenJson("a"), tokenComma,
		tokenJson(map[string]interface{}{"x": "y"}), tokenComma, tokenJson(slice("z")), tokenClose,
	}
	assert.Equal(t, want, mustTokenize(`
		env.value && (env.alternative + "cd") == "abc"
			? 10.5
			: !ignored ? (14 + 3.1 * 5)
                       : transform("a",
                                   {"x": "y"}, ["z"])
	`))
}

func TestTokenizeInvalidAccessor(t *testing.T) {
	tokens, _, err := tokenize(`abc.`, 0)
	assert.Error(t, err)
	assert.Equal(t, []token{tokenAccessor("abc")}, tokens)
}

func TestTokenizeInvalidJson(t *testing.T) {
	tokens, _, err := tokenize(`{"abc": "d"`, 0)
	tokens2, _, err2 := tokenize(`{"abc": d}`, 0)
	assert.Error(t, err)
	assert.Equal(t, []token{}, tokens)
	assert.Error(t, err2)
	assert.Equal(t, []token{}, tokens2)
}
