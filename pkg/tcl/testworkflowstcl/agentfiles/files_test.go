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
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/kubeshop/testkube/pkg/cloud"
)

func TestCheckName(t *testing.T) {
	tests := map[string]struct {
		in      string
		wantErr string
	}{
		"accepts a file in the folder":                                      {in: "result.csv"},
		"accepts a file in nested folders":                                  {in: "reports/a.csv"},
		"accepts a name at the length limit":                                {in: strings.Repeat("a", MaxNameBytes)},
		"refuses an empty name":                                             {in: "", wantErr: "the file name is empty"},
		"refuses a name above the length limit":                             {in: strings.Repeat("a", MaxNameBytes+1), wantErr: "the file name has 256 bytes, and the maximum is 255"},
		"refuses a new line, which starts a new line in the step log":       {in: "a\n\x01\x05b", wantErr: "has a control or format character"},
		"refuses a backslash":                                               {in: `reports\a.csv`, wantErr: `use "/" between the folders`},
		"refuses an absolute path":                                          {in: "/etc/passwd", wantErr: "goes above its folder"},
		"refuses a parent folder":                                           {in: "../a.csv", wantErr: "goes above its folder"},
		"refuses a path that is not in its short form":                      {in: "./reports//a.csv", wantErr: `write it as "reports/a.csv"`},
		"refuses a name that ends with a folder separator":                  {in: "reports/", wantErr: `write it as "reports"`},
		"refuses the folder itself":                                         {in: ".", wantErr: "is the folder itself"},
		"refuses the name of the answer file":                               {in: "response.md", wantErr: `the file name "response.md" is kept for the answer of the AI Agent`},
		"refuses the name of the answer file in other case":                 {in: "Response.MD", wantErr: "is kept for the answer of the AI Agent"},
		"refuses a file in a folder with the name of the answer file":       {in: "RESPONSE.md/a/b.txt", wantErr: "is kept for the answer of the AI Agent"},
		"accepts the name of the answer file in a folder":                   {in: "sub/response.md"},
		"refuses a bidirectional override, which shows the name in reverse": {in: "\u202egnp.exe", wantErr: "has a control or format character, a combining mark or a line separator"},
		"refuses a name that starts with a dash":                            {in: "-rf", wantErr: `has a part that starts with "-"`},
		"refuses a folder that starts with a dash":                          {in: "reports/--help/a.csv", wantErr: `has a part that starts with "-"`},
		"accepts a dash inside a name":                                      {in: "reports/a-b.csv"},
		"refuses a combining mark, which changes how the name looks":        {in: "response.md\u034f", wantErr: "has a control or format character, a combining mark or a line separator"},
		"refuses an enclosing mark":                                         {in: "a\u20dd.txt", wantErr: "has a control or format character, a combining mark or a line separator"},
		"accepts a letter with an accent in one character":                  {in: "caf\u00e9.txt"},
		"refuses a name that ends with a space":                             {in: "response.md ", wantErr: `has a part that ends with a space or "."`},
		"refuses a folder that ends with a dot":                             {in: "reports./a.csv", wantErr: `has a part that ends with a space or "."`},
		"accepts a space and a dot inside a name":                           {in: "my report.v1.md"},
		"accepts a name that starts with a dot":                             {in: ".hidden/a.csv"},
		"refuses a git folder in other case":                                {in: "repo/.GIT/hooks/pre-commit", wantErr: `has the part ".GIT", where git keeps its own data`},
		"refuses a file with the name of the git folder":                    {in: "repo/.git", wantErr: `has the part ".git", where git keeps its own data`},
		"accepts a name that starts with .git":                              {in: ".gitignore"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			err := CheckName(tt.in)
			if tt.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tt.wantErr)
		})
	}
}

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

func TestCheck(t *testing.T) {
	tests := map[string]struct {
		files   []*cloud.AgentTurnFile
		wantErr string
	}{
		"accepts no files":                             {},
		"accepts the file count limit":                 {files: sizedFiles(MaxFiles, 1)},
		"refuses one file above the file count limit":  {files: sizedFiles(MaxFiles+1, 1), wantErr: "the AI Agent wrote 17 files, and the maximum is 16"},
		"accepts a file at the size limit":             {files: sizedFiles(1, MaxFileBytes)},
		"refuses a file one byte above the size limit": {files: sizedFiles(1, MaxFileBytes+1), wantErr: `the file "file-0.txt" has 262145 bytes, and the maximum is 262144`},
		"accepts files at the total size limit":        {files: sizedFiles(MaxTotalBytes/MaxFileBytes, MaxFileBytes)},
		"refuses files one byte above the total size limit": {
			files:   append(sizedFiles(MaxTotalBytes/MaxFileBytes, MaxFileBytes), &cloud.AgentTurnFile{Name: "extra.txt", Content: "x"}),
			wantErr: "the files have 2097153 bytes in total, and the maximum is 2097152",
		},
		"refuses a name that CheckName refuses": {
			files:   []*cloud.AgentTurnFile{{Name: "ok.txt"}, {Name: "../escape.txt"}},
			wantErr: `the file name "../escape.txt" goes above its folder`,
		},
		"refuses content with the first byte of an init instruction": {
			files:   []*cloud.AgentTurnFile{{Name: "report.md", Content: "a\x01b"}},
			wantErr: `the file "report.md" has the control character U+0001: write text without it`,
		},
		"accepts content with other control characters": {files: []*cloud.AgentTurnFile{{Name: "report.md", Content: "a\tb\r\n\x1b[0m"}}},
		"refuses a name that two files use": {
			files:   []*cloud.AgentTurnFile{{Name: "reports/a.csv"}, {Name: "reports/a.csv"}},
			wantErr: `the AI Agent wrote the file "reports/a.csv" two times`,
		},
		"refuses a file in a folder that is also a file": {
			files:   []*cloud.AgentTurnFile{{Name: "reports/2024/a.csv"}, {Name: "reports"}},
			wantErr: `the file "reports/2024/a.csv" is in the folder "reports"`,
		},
		"accepts files in one folder and a file whose name starts with the folder name": {
			files: []*cloud.AgentTurnFile{{Name: "reports/a.csv"}, {Name: "reports/b.csv"}, {Name: "reports.md"}},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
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
