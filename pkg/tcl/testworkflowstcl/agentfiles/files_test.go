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
		{name: "accepts a file in the working directory", in: "result.csv"},
		{name: "accepts a file in nested folders", in: "reports/a.csv"},
		{name: "accepts a name at the length limit", in: strings.Repeat("a", MaxNameBytes)},
		{name: "refuses an empty name", in: "", wantErr: "the file name is empty"},
		{name: "refuses a name above the length limit", in: strings.Repeat("a", MaxNameBytes+1), wantErr: "the file name has 256 bytes, and the maximum is 255"},
		{name: "refuses a new line, which starts a new line in the step log", in: "a\n\x01\x05b", wantErr: "has a control character"},
		{name: "refuses a backslash", in: `reports\a.csv`, wantErr: `use "/" between the folders`},
		{name: "refuses an absolute path", in: "/etc/passwd", wantErr: "is not in the working directory"},
		{name: "refuses a parent folder", in: "../a.csv", wantErr: "is not in the working directory"},
		{name: "refuses a path that is not in its short form", in: "./reports//a.csv", wantErr: `write it as "reports/a.csv"`},
		{name: "refuses a name that ends with a folder separator", in: "reports/", wantErr: `write it as "reports"`},
		{name: "refuses the working directory", in: ".", wantErr: "is the working directory"},
		{name: "accepts a dash inside a name", in: "reports/a-b.csv"},
		{name: "accepts names that start with .git", in: ".github/workflows/ci.yml"},
		{name: "accepts a .gitignore file", in: "repo/.gitignore"},
		{
			name:    "refuses a file name that starts with a dash, which a later tool reads as an option",
			in:      "-v",
			wantErr: `the file name "-v" has the element "-v", which starts with "-": start each folder and file name with a letter, a digit, "." or "_"`,
		},
		{
			name:    "refuses a folder name that starts with a dash",
			in:      "reports/-old/a.csv",
			wantErr: `the file name "reports/-old/a.csv" has the element "-old", which starts with "-": start each folder and file name with a letter, a digit, "." or "_"`,
		},
		{
			name:    "refuses a file in the .git folder, where git reads its configuration",
			in:      ".git/config",
			wantErr: `the file name ".git/config" has the element ".git", where git keeps its own data: write the file in another folder`,
		},
		{
			name:    "refuses a .git folder in another case, because some file systems ignore the case",
			in:      "repo/.GIT/config",
			wantErr: `the file name "repo/.GIT/config" has the element ".GIT", where git keeps its own data: write the file in another folder`,
		},
		{
			name:    "refuses a file named .git",
			in:      "repo/.git",
			wantErr: `the file name "repo/.git" has the element ".git", where git keeps its own data: write the file in another folder`,
		},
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
			wantErr: `the file name "../escape.txt" is not in the working directory`,
		},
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

func TestCheckReserved(t *testing.T) {
	reserved := []string{"/.tktw", "/testkube/outputs", "/data/.steps"}
	tests := []struct {
		name    string
		workDir string
		files   []string
		wantErr string
	}{
		{name: "accepts files in a working directory with no reserved folder", workDir: "/data", files: []string{"report.md", "steps/a.csv"}},
		{name: "accepts a name that starts like a reserved folder", workDir: "/data", files: []string{".steps-copy/a.txt"}},
		{name: "refuses a file in the step results folder", workDir: "/data", files: []string{"ok.md", ".steps/ref/agent.json"}, wantErr: `the file ".steps/ref/agent.json" is in /data/.steps`},
		{name: "refuses a file that replaces a reserved folder", workDir: "/data", files: []string{".steps"}, wantErr: `the file ".steps" is in /data/.steps`},
		{name: "refuses a file in the internal folder from the root directory", workDir: "/", files: []string{".tktw/bin/sh"}, wantErr: `is in /.tktw`},
		{name: "refuses every file of a working directory in a reserved folder", workDir: "/.tktw/tmp", files: []string{"a.txt"}, wantErr: `is in /.tktw`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			files := make([]*cloud.AgentTurnFile, len(tt.files))
			for i, name := range tt.files {
				files[i] = &cloud.AgentTurnFile{Name: name}
			}
			err := CheckReserved(tt.workDir, files, reserved)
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
			name:    "refuses a file in a link to a reserved folder, because CheckReserved reads only the name",
			file:    "repo/link/agent.json",
			wantErr: `the file "repo/link/agent.json" is in the symbolic link "repo/link"`,
		},
		{
			name:    "refuses a file that is a link",
			file:    "repo/file-link",
			wantErr: `the file "repo/file-link" is in the symbolic link "repo/file-link"`,
		},
		{
			name:    "refuses a file with a second hard link, because the link can be a reserved file",
			file:    "repo/hard-link.json",
			wantErr: `the file "repo/hard-link.json" has 2 hard links, and the step writes no file through a link: give the file another name`,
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
	require.NoError(t, os.WriteFile(filepath.Join(work, ".steps", "gate", "agent.json"), []byte("{}"), 0o644))
	require.NoError(t, os.Link(filepath.Join(work, ".steps", "gate", "agent.json"), filepath.Join(work, "repo", "hard-link.json")))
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
