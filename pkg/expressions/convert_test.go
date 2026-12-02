package expressions

import (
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
