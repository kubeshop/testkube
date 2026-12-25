package pro

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseRunnerRelease(t *testing.T) {
	tests := []struct {
		name     string
		helmList string
		wantName string
		wantNs   string
		wantErr  bool
	}{
		{
			name: "runner release found",
			helmList: `[
				{"name":"testkube","namespace":"testkube","chart":"testkube-2.1.0"},
				{"name":"my-runner","namespace":"runners","chart":"testkube-runner-1.0.0"},
				{"name":"other","namespace":"default","chart":"nginx-1.0.0"}
			]`,
			wantName: "my-runner",
			wantNs:   "runners",
		},
		{
			name: "no runner release",
			helmList: `[
				{"name":"testkube","namespace":"testkube","chart":"testkube-2.1.0"},
				{"name":"nginx","namespace":"default","chart":"nginx-1.0.0"}
			]`,
		},
		{
			name:     "empty list",
			helmList: `[]`,
		},
		{
			name: "multiple runner releases returns first",
			helmList: `[
				{"name":"runner-1","namespace":"ns-1","chart":"testkube-runner-1.0.0"},
				{"name":"runner-2","namespace":"ns-2","chart":"testkube-runner-2.0.0"}
			]`,
			wantName: "runner-1",
			wantNs:   "ns-1",
		},
		{
			name:     "chart name similar but not matching prefix",
			helmList: `[{"name":"fake","namespace":"default","chart":"my-testkube-runner-1.0.0"}]`,
		},
		{
			name:     "output is not JSON",
			helmList: "Error: Kubernetes cluster unreachable",
			wantErr:  true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			name, namespace, err := parseRunnerRelease([]byte(tt.helmList))

			if tt.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, tt.wantName, name)
			assert.Equal(t, tt.wantNs, namespace)
		})
	}
}

func TestContextDescription(t *testing.T) {
	assert.Equal(t, "Open Source Testkube", contextDescription["oss"])
	assert.Equal(t, "Testkube in Pro mode", contextDescription["cloud"])
	assert.Contains(t, contextDescription[""], "Unknown context")
}
