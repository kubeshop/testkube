// Copyright 2024 Testkube.
//
// Licensed as a Testkube Pro file under the Testkube Community
// License (the "License"); you may not use this file except in compliance with
// the License. You may obtain a copy of the License at
//
//     https://github.com/kubeshop/testkube/blob/main/licenses/TCL.txt

package agentfiles

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/kubeshop/testkube/pkg/cloud"
)

func TestCheckName(t *testing.T) {
	tests := []struct {
		name    string
		in      string
		wantErr string
	}{
		{name: "accepts a file in the folder", in: "result.csv"},
		{name: "accepts a file in nested folders", in: "reports/a.csv"},
		{name: "accepts a name at the length limit", in: strings.Repeat("a", MaxNameBytes)},
		{name: "refuses an empty name", in: "", wantErr: "the file name is empty"},
		{name: "refuses a name above the length limit", in: strings.Repeat("a", MaxNameBytes+1), wantErr: "the file name has 256 bytes, and the maximum is 255"},
		{name: "refuses a new line, which starts a new line in the step log", in: "a\n\x01\x05b", wantErr: "has a control character"},
		{name: "refuses a backslash", in: `reports\a.csv`, wantErr: `use "/" between the folders`},
		{name: "refuses an absolute path", in: "/etc/passwd", wantErr: "goes above its folder"},
		{name: "refuses a parent folder", in: "../a.csv", wantErr: "goes above its folder"},
		{name: "refuses a path that is not in its short form", in: "./reports//a.csv", wantErr: `write it as "reports/a.csv"`},
		{name: "refuses a name that ends with a folder separator", in: "reports/", wantErr: `write it as "reports"`},
		{name: "refuses the folder itself", in: ".", wantErr: "is the folder itself"},
		{name: "refuses a bidirectional override, which shows the name in reverse", in: "\u202egnp.exe", wantErr: "has a format character, a combining mark or a line separator"},
		{name: "refuses a zero width space", in: "re\u200bport.md", wantErr: "has a format character, a combining mark or a line separator"},
		{name: "refuses a line separator", in: "a\u2028File: b.txt", wantErr: "has a format character, a combining mark or a line separator"},
		{name: "refuses a paragraph separator", in: "a\u2029File: b.txt", wantErr: "has a format character, a combining mark or a line separator"},
		{name: "refuses a name that starts with a dash", in: "-rf", wantErr: `has a part that starts with "-"`},
		{name: "refuses a folder that starts with a dash", in: "reports/--help/a.csv", wantErr: `has a part that starts with "-"`},
		{name: "accepts a dash inside a name", in: "reports/a-b.csv"},
		{name: "refuses a combining mark, which changes how the name looks", in: "response.md\u034f", wantErr: "has a format character, a combining mark or a line separator"},
		{name: "refuses an enclosing mark", in: "a\u20dd.txt", wantErr: "has a format character, a combining mark or a line separator"},
		{name: "accepts a letter with an accent in one character", in: "caf\u00e9.txt"},
		{name: "refuses a name that ends with a space", in: "response.md ", wantErr: `has a part that ends with a space or "."`},
		{name: "refuses a folder that ends with a space", in: "reports /a.csv", wantErr: `has a part that ends with a space or "."`},
		{name: "refuses a name that ends with a dot", in: "response.md.", wantErr: `has a part that ends with a space or "."`},
		{name: "refuses a folder that ends with a dot", in: "reports./a.csv", wantErr: `has a part that ends with a space or "."`},
		{name: "accepts a space and a dot inside a name", in: "my report.v1.md"},
		{name: "accepts a name that starts with a dot", in: ".hidden/a.csv"},
		{name: "refuses a git folder", in: ".git/config", wantErr: `has the part ".git", where git keeps its own data`},
		{name: "refuses a git folder in other case", in: "repo/.GIT/hooks/pre-commit", wantErr: `has the part ".GIT", where git keeps its own data`},
		{name: "refuses a file with the name of the git folder", in: "repo/.git", wantErr: `has the part ".git", where git keeps its own data`},
		{name: "accepts a name that starts with .git", in: ".gitignore"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := CheckName(tt.in)
			if tt.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tt.wantErr)
		})
	}
}

func TestCheck(t *testing.T) {
	tests := []struct {
		name    string
		files   []*cloud.AgentTurnFile
		wantErr string
	}{
		{name: "accepts no files"},
		{name: "accepts the file count limit", files: sizedFiles(MaxFiles, 1)},
		{name: "refuses one file above the file count limit", files: sizedFiles(MaxFiles+1, 1), wantErr: "the AI Agent wrote 17 files, and the maximum is 16"},
		{name: "accepts a file at the size limit", files: sizedFiles(1, MaxFileBytes)},
		{name: "refuses a file one byte above the size limit", files: sizedFiles(1, MaxFileBytes+1), wantErr: `the file "file-0.txt" has 262145 bytes, and the maximum is 262144`},
		{name: "accepts files at the total size limit", files: sizedFiles(MaxTotalBytes/MaxFileBytes, MaxFileBytes)},
		{
			name:    "refuses files one byte above the total size limit",
			files:   append(sizedFiles(MaxTotalBytes/MaxFileBytes, MaxFileBytes), &cloud.AgentTurnFile{Name: "extra.txt", Content: "x"}),
			wantErr: "the files have 2097153 bytes in total, and the maximum is 2097152",
		},
		{
			name:    "refuses a name that CheckName refuses",
			files:   []*cloud.AgentTurnFile{{Name: "ok.txt"}, {Name: "../escape.txt"}},
			wantErr: `the file name "../escape.txt" goes above its folder`,
		},
		{
			name:    "refuses content with the first byte of an init instruction",
			files:   []*cloud.AgentTurnFile{{Name: "report.md", Content: "ok\n\x01\x05tktw-init\x03outputs\x04{}\x03\n"}},
			wantErr: `the file "report.md" has the control character U+0001: write text without it`,
		},
		{name: "accepts content with other control characters", files: []*cloud.AgentTurnFile{{Name: "report.md", Content: "a\tb\r\n\x1b[0m"}}},
		{
			name:    "refuses a name that two files use",
			files:   []*cloud.AgentTurnFile{{Name: "reports/a.csv"}, {Name: "reports/a.csv"}},
			wantErr: `the AI Agent wrote the file "reports/a.csv" two times`,
		},
		{
			name:    "refuses a file in a folder that is also a file",
			files:   []*cloud.AgentTurnFile{{Name: "reports/2024/a.csv"}, {Name: "reports"}},
			wantErr: `the file "reports/2024/a.csv" is in the folder "reports"`,
		},
		{
			name:  "accepts files in one folder and a file whose name starts with the folder name",
			files: []*cloud.AgentTurnFile{{Name: "reports/a.csv"}, {Name: "reports/b.csv"}, {Name: "reports.md"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := Check(tt.files)
			if tt.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tt.wantErr)
		})
	}
}

func sizedFiles(n, size int) []*cloud.AgentTurnFile {
	files := make([]*cloud.AgentTurnFile, n)
	for i := range files {
		files[i] = &cloud.AgentTurnFile{Name: fmt.Sprintf("file-%d.txt", i), Content: strings.Repeat("x", size)}
	}
	return files
}

func TestCheckLinks(t *testing.T) {
	tests := []struct {
		name    string
		file    string
		wantErr string
	}{
		{name: "accepts a file in folders that exist", file: "repo/reports/a.csv"},
		{name: "accepts a file in folders that do not exist", file: "new/reports/a.csv"},
		{name: "accepts a file that replaces a file", file: "repo/a.txt"},
		{
			name:    "refuses a file in a link to another folder",
			file:    "repo/link/report.md",
			wantErr: `the file "repo/link/report.md" is in the symbolic link "repo/link"`,
		},
		{
			name:    "refuses a file that is a link",
			file:    "repo/file-link",
			wantErr: `the file "repo/file-link" is in the symbolic link "repo/file-link"`,
		},
	}
	dir := t.TempDir()
	work := filepath.Join(dir, "work")
	require.NoError(t, os.MkdirAll(filepath.Join(work, "repo", "reports"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(work, ".steps", "gate"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "outside"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(work, "repo", "a.txt"), []byte("a"), 0o644))
	require.NoError(t, os.Symlink(filepath.Join("..", ".steps", "gate"), filepath.Join(work, "repo", "link")))
	require.NoError(t, os.Symlink(filepath.Join("..", "outside"), filepath.Join(work, "out")))
	require.NoError(t, os.Symlink("a.txt", filepath.Join(work, "repo", "file-link")))
	root, err := os.OpenRoot(work)
	require.NoError(t, err)
	t.Cleanup(func() { root.Close() })

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := CheckLinks(root, []*cloud.AgentTurnFile{{Name: tt.file}})
			if tt.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tt.wantErr)
		})
	}
}
