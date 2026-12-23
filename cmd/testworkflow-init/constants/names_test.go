package constants

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestIsHidden(t *testing.T) {
	tests := map[string]struct {
		r    rune
		want bool
	}{
		"a new line":                       {r: '\n', want: true},
		"the escape byte":                  {r: '\x1b', want: true},
		"the first byte of an instruction": {r: '\x01', want: true},
		"a change of text direction":       {r: '\u202e', want: true},
		"a zero width space":               {r: '\u200b', want: true},
		"a line separator":                 {r: '\u2028', want: true},
		"a paragraph separator":            {r: '\u2029', want: true},
		"a letter":                         {r: 'a'},
		"a letter with an accent":          {r: '\u00e9'},
		"a space":                          {r: ' '},
		"a box drawing character":          {r: '\u2502'},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, tt.want, IsHidden(tt.r))
		})
	}
}
