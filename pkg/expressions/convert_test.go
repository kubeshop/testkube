package expressions

import (
	math2 "math"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestToFloat_Error(t *testing.T) {
	tests := []struct {
		name  string
		value interface{}
		want  string
	}{
		{name: "an empty value is quoted", value: "", want: `error while converting value to number: "": invalid syntax`},
		{name: "a number out of range", value: "1e999", want: `error while converting value to number: "1e999": value out of range`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := toFloat(tt.value)
			assert.EqualError(t, err, tt.want)
		})
	}
}

func TestToString_Numbers(t *testing.T) {
	tests := []struct {
		value interface{}
		want  string
	}{
		{value: float64(1000000), want: "1000000"},
		{value: float64(1234567), want: "1234567"},
		{value: float64(1048576), want: "1048576"},
		{value: float64(-2500000), want: "-2500000"},
		{value: 2.5, want: "2.5"},
		{value: 0.001, want: "0.001"},
		{value: float64(0), want: "0"},
		{value: float32(3000000), want: "3000000"},
		{value: int64(1000000), want: "1000000"},
		{value: 1e21, want: "1e+21"},
		{value: 1e-7, want: "1e-07"},
	}
	for _, tt := range tests {
		t.Run(tt.want, func(t *testing.T) {
			got, err := toString(tt.value)
			assert.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestEvalTemplate_LargeNumbers(t *testing.T) {
	tests := map[string]string{
		`{{1000000}}`:                     "1000000",
		`size={{1024 * 1024}}`:            "size=1048576",
		`{{string(3000000)}}`:             "3000000",
		`{{join([1000000, 2], " ")}}`:     "1000000 2",
		`{{1500000 / 1000}}`:              "1500",
		`{{"timeout " + 60 * 1000 * 60}}`: "timeout 3600000",
	}
	for tpl, want := range tests {
		t.Run(tpl, func(t *testing.T) {
			got, err := EvalTemplate(tpl)
			assert.NoError(t, err)
			assert.Equal(t, want, got)
		})
	}
}

func TestToInt_OutOfRange(t *testing.T) {
	tests := []struct {
		name  string
		value interface{}
		want  int64
		err   string
	}{
		{name: "the largest float below 2^63", value: 9.2e18, want: 9200000000000000000},
		{name: "-2^63 is in range", value: -9223372036854775808.0, want: -9223372036854775808},
		{name: "2^63", value: 9223372036854775808.0, err: "error while converting value to integer: 9223372036854776000 does not fit in an integer"},
		{name: "a large float", value: 1e300, err: "error while converting value to integer: 1e+300 does not fit in an integer"},
		{name: "a large negative float", value: -1e19, err: "error while converting value to integer: -10000000000000000000 does not fit in an integer"},
		{name: "NaN", value: math2.NaN(), err: "error while converting value to integer: NaN does not fit in an integer"},
		{name: "infinity", value: math2.Inf(1), err: "error while converting value to integer: +Inf does not fit in an integer"},
		{name: "a large float string", value: "1e300", err: "error while converting value to integer: 1e+300 does not fit in an integer"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := toInt(tt.value)
			if tt.err != "" {
				assert.EqualError(t, err, tt.err)
				return
			}
			assert.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestFloorCeilRoundInt_OutOfRange(t *testing.T) {
	for _, expr := range []string{`floor(1e300)`, `ceil(-1e19)`, `round(1e19)`, `int(1e300)`, `int(9.3e18)`, `floor((-2) ** 0.5)`} {
		t.Run(expr, func(t *testing.T) {
			_, err := Compile(expr)
			assert.ErrorContains(t, err, "does not fit in an integer")
		})
	}
	assert.Equal(t, `9200000000000000000`, MustCompile(`floor(9.2e18)`).String())
	assert.Equal(t, `-3`, MustCompile(`int(-3.9)`).String())
}
