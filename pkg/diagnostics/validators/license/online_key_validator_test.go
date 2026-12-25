package license

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/kubeshop/testkube/pkg/diagnostics/validators"
)

func TestOnlineLicenseKeyValidator_Validate(t *testing.T) {
	tests := []struct {
		name    string
		subject any
		want    validators.Status
	}{
		{name: "valid key", subject: "AAAAAA-111111-BBBBBB-222222-CCCCCC-V3", want: validators.StatusValid},
		{name: "lower case key", subject: "aaaaaa-111111-bbbbbb-222222-cccccc-V3", want: validators.StatusInvalid},
		{name: "separator at the wrong position", subject: "AAAAA-1111111-BBBBBB-222222-CCCCCC-V3", want: validators.StatusInvalid},
		{name: "key that is too short", subject: "AAAAAA-111111-V3", want: validators.StatusInvalid},
		{name: "empty key", subject: "", want: validators.StatusInvalid},
		{name: "key that is not a string", subject: 42, want: validators.StatusInvalid},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := NewOnlineLicenseKeyValidator().Validate(tt.subject)

			assert.Equal(t, tt.want, result.Status)
		})
	}
}
