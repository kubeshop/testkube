package commands

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubeshop/testkube/internal/common"
	"github.com/kubeshop/testkube/pkg/expressions"
)

func TestExpandCommand(t *testing.T) {
	machine := expressions.NewMachine().
		Register("services", map[string]interface{}{
			"slave": []interface{}{
				map[string]interface{}{"ip": "172.16.9.160"},
				map[string]interface{}{"ip": "172.16.9.161"},
			},
		}).
		Register("files", []interface{}{"a.js", "b.js"}).
		Register("none", []interface{}{}).
		Register("build", map[string]interface{}{"version": "1.2.0"}).
		Register("retries", 3)

	tests := []struct {
		name    string
		command []string
		want    []string
		wantErr string
	}{
		{
			name:    "keeps arguments without an expression",
			command: []string{"jmeter", "-n", ""},
			want:    []string{"jmeter", "-n", ""},
		},
		{
			name:    "expands a list into one argument for each item",
			command: []string{"run", "{{files}}", "--verbose"},
			want:    []string{"run", "a.js", "b.js", "--verbose"},
		},
		{
			name:    "removes the argument of an empty list",
			command: []string{"run", "{{none}}"},
			want:    []string{"run"},
		},
		{
			name:    "keeps a single value as one argument",
			command: []string{"--retries", "{{retries}}"},
			want:    []string{"--retries", "3"},
		},
		{
			name:    "keeps a null value as an empty argument",
			command: []string{"--tag", "{{build.tag}}", "--version", "{{build.version}}"},
			want:    []string{"--tag", "", "--version", "1.2.0"},
		},
		{
			name:    "resolves an expression inside a longer argument",
			command: []string{"--retries={{retries}}"},
			want:    []string{"--retries=3"},
		},
		{
			// _wc() is the compiled form of {{services.slave.*.ip}}. The -R option of JMeter
			// needs all addresses in one argument.
			name:    "keeps a compiled wildcard accessor as one argument",
			command: []string{"jmeter", "-R", `{{_wc(services.slave,"_.value.ip")}}`, "-t", "test.jmx"},
			want:    []string{"jmeter", "-R", "172.16.9.160,172.16.9.161", "-t", "test.jmx"},
		},
		{
			name:    "names the argument with an unknown expression",
			command: []string{"run", "{{missing}}"},
			wantErr: "failed to compute argument '1': ",
		},
		{
			name:    "names the longer argument with an unknown expression",
			command: []string{"run", "--name", "x-{{missing}}"},
			wantErr: "failed to compute argument '2': ",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := expandCommand(tt.command, machine)

			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestReadStepError(t *testing.T) {
	secret := "ghp_0123456789abcdefghijklmnopqrstuvwxyz"

	tests := []struct {
		name            string
		content         *string
		sensitiveValues []string
		want            string
	}{
		{
			name: "returns an empty message when the toolkit wrote no file",
			want: "",
		},
		{
			name:    "keeps only the first line",
			content: common.Ptr("2 of 5 executions failed: a-1 (failed), b-2 (aborted)\nhint: second line\n"),
			want:    "2 of 5 executions failed: a-1 (failed), b-2 (aborted)",
		},
		{
			name:    "stops at a carriage return",
			content: common.Ptr("finishing upload: connection refused\rnext"),
			want:    "finishing upload: connection refused",
		},
		{
			name:    "removes the ANSI escape codes",
			content: common.Ptr("\x1b[91mbroken-service\x1b[0m: compute matrix and sharding"),
			want:    "broken-service: compute matrix and sharding",
		},
		{
			name:    "keeps at most 1 KiB",
			content: common.Ptr(strings.Repeat("a", 2000)),
			want:    strings.Repeat("a", 1024),
		},
		{
			name:            "masks a sensitive value that crosses the size limit",
			content:         common.Ptr(strings.Repeat("a", 1000) + secret),
			sensitiveValues: []string{secret},
			want:            strings.Repeat("a", 1000) + "*****",
		},
		{
			name:            "masks a sensitive value that crosses the end of the first line",
			content:         common.Ptr("token ghp_0123\n456789"),
			sensitiveValues: []string{"ghp_0123\n456789"},
			want:            "token *****",
		},
		{
			name:    "removes a multibyte character that the limit cuts",
			content: common.Ptr(strings.Repeat("a", 1023) + "é"),
			want:    strings.Repeat("a", 1023),
		},
		{
			name:    "removes the escape codes before it limits the size",
			content: common.Ptr(strings.Repeat("a", 1020) + "\x1b[91m" + "bbbbbb"),
			want:    strings.Repeat("a", 1020) + "bbbb",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "error")
			if tt.content != nil {
				require.NoError(t, os.WriteFile(path, []byte(*tt.content), 0666))
			}

			assert.Equal(t, tt.want, readStepError(path, tt.sensitiveValues))
		})
	}
}

func TestReadStepReason(t *testing.T) {
	tests := []struct {
		name    string
		content *string
		want    string
	}{
		{
			name: "returns no code when the toolkit wrote no file",
			want: "",
		},
		{
			name:    "returns the code",
			content: common.Ptr("git-auth-failed"),
			want:    "git-auth-failed",
		},
		{
			name:    "keeps only the first line without the spaces around it",
			content: common.Ptr(" service-not-ready \nnext"),
			want:    "service-not-ready",
		},
		{
			name:    "returns no code for text that is not a known code",
			content: common.Ptr("connection refused"),
			want:    "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "reason")
			if tt.content != nil {
				require.NoError(t, os.WriteFile(path, []byte(*tt.content), 0666))
			}

			assert.Equal(t, tt.want, readStepReason(path))
		})
	}
}
