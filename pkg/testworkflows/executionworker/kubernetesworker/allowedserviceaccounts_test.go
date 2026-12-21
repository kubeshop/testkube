package kubernetesworker

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestParseAllowedServiceAccounts(t *testing.T) {
	cases := []struct {
		name       string
		defaults   string
		namespaced string
		want       map[string][]string
	}{
		{name: "empty", want: map[string][]string{}},
		{name: "default namespace", defaults: "a, b,", want: map[string][]string{"tests": {"a", "b"}}},
		{
			name:       "namespaced",
			defaults:   "a",
			namespaced: "other=x|y,tests=c,third=*,broken,=z",
			want:       map[string][]string{"tests": {"a", "c"}, "other": {"x", "y"}, "third": {"*"}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, ParseAllowedServiceAccounts("tests", tc.defaults, tc.namespaced))
		})
	}
}
