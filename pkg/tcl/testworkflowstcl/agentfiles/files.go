// Copyright 2024 Testkube.
//
// Licensed as a Testkube Pro file under the Testkube Community
// License (the "License"); you may not use this file except in compliance with
// the License. You may obtain a copy of the License at
//
//     https://github.com/kubeshop/testkube/blob/main/licenses/TCL.txt

package agentfiles

import (
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/kubeshop/testkube/cmd/testworkflow-init/constants"
	"github.com/kubeshop/testkube/cmd/testworkflow-init/instructions"
	"github.com/kubeshop/testkube/pkg/cloud"
)

const (
	// MaxFileBytes limits the content of one file.
	MaxFileBytes = 256 << 10
	// MaxTotalBytes limits the content of all files of one turn. The control plane keeps the
	// files with the turn, and the step gets them in one message.
	MaxTotalBytes = 2 << 20
	// MaxFiles limits the number of files of one turn.
	MaxFiles = 16
	// MaxNameBytes limits the length of a name, so the step log and the artifact paths stay short.
	MaxNameBytes = 255
)

// CheckName returns an error for a name that the step cannot write as a file in its results
// folder. A valid name is a relative path in its short form, with "/" between the folders.
func CheckName(name string) error {
	if name == "" {
		return errors.New("the file name is empty: give a relative path, such as reports/result.csv")
	}
	if len(name) > MaxNameBytes {
		return fmt.Errorf("the file name has %d bytes, and the maximum is %d: use a shorter name", len(name), MaxNameBytes)
	}
	// The step prints the name in its log. A combining mark also makes the name in the log look
	// different from the file, and a blank character makes it look like a name with a space.
	if strings.ContainsFunc(name, func(r rune) bool { return constants.IsHidden(r) || unicode.In(r, unicode.Mn, unicode.Me) || isBlank(r) }) {
		return fmt.Errorf("the file name %q has a control or format character, a combining mark, a line separator or a blank character: use only printable characters and the plain space", name)
	}
	if strings.Contains(name, `\`) {
		return fmt.Errorf(`the file name %q has a "\": use "/" between the folders`, name)
	}
	if !filepath.IsLocal(filepath.FromSlash(name)) {
		return fmt.Errorf(`the file name %q goes above its folder: give a relative path with no ".." that goes above it`, name)
	}
	// The author matches the names in the artifact paths of the step, so a name must have one
	// form only.
	if clean := path.Clean(name); clean != name {
		return fmt.Errorf("the file name %q is not in its short form: write it as %q", name, clean)
	}
	if name == "." {
		return errors.New(`the file name "." is the folder itself: give the name of a file in it`)
	}
	// The step writes its answer to this name in the same folder, and a later step reads the
	// answer there. A file system that ignores case, such as the default one of macOS, reads a
	// name in other case as the same file.
	if first, _, _ := strings.Cut(name, "/"); strings.EqualFold(first, constants.StepAgentResponseName) {
		return fmt.Errorf("the file name %q is kept for the answer of the AI Agent, which the step writes to %s: give the file a different name", name, constants.StepAgentResponseName)
	}
	for element := range strings.SplitSeq(name, "/") {
		// A later step can give the name to a command, which reads a part that starts with "-" as
		// an option.
		if strings.HasPrefix(element, "-") {
			return fmt.Errorf(`the file name %q has a part that starts with "-", which a command reads as an option: start the part with another character`, name)
		}
		// A space at the end does not show in the log or in the artifact list, so the name looks
		// like another file. Windows removes a space or a dot at the end of a name, so the
		// artifacts of the step can replace another file when a person downloads them there.
		if strings.HasSuffix(element, " ") || strings.HasSuffix(element, ".") {
			return fmt.Errorf(`the file name %q has a part that ends with a space or ".": end the part with another character`, name)
		}
		// Git reads its own data from .git. macOS and Windows file systems ignore the case of a
		// name, so ".GIT" is the same folder there.
		if strings.EqualFold(element, ".git") {
			return fmt.Errorf(`the file name %q has the part %q, where git keeps its own data: write the file in another folder`, name, element)
		}
	}
	return nil
}

// isBlank reports whether r shows as empty space but is not the plain space U+0020: a space
// separator such as the no-break space, or a letter with no visible shape.
func isBlank(r rune) bool {
	switch r {
	case ' ':
		return false
	case '\u115F', '\u1160', '\u3164', '\uFFA0', '\u2800':
		// The Hangul fillers and the blank Braille pattern are letters and symbols with no shape.
		return true
	}
	return unicode.Is(unicode.Zs, r)
}

// Check returns an error when the files of one turn break a rule: a name that CheckName
// refuses, a name that two files use, a name that is the folder of another file, content with the
// first byte of an instruction for the init process, or a limit.
// The step writes no file when Check fails, so a failed step does not leave a part of the files.
func Check(files []*cloud.AgentTurnFile) error {
	if len(files) > MaxFiles {
		return fmt.Errorf("the AI Agent wrote %d files, and the maximum is %d: write fewer files", len(files), MaxFiles)
	}
	names := make(map[string]struct{}, len(files))
	total := 0
	for _, file := range files {
		name := file.GetName()
		if err := CheckName(name); err != nil {
			return err
		}
		if _, ok := names[name]; ok {
			return fmt.Errorf("the AI Agent wrote the file %q two times: give each file a different name", name)
		}
		names[name] = struct{}{}
		content := file.GetContent()
		if len(content) > MaxFileBytes {
			return fmt.Errorf("the file %q has %d bytes, and the maximum is %d: write a shorter file", name, len(content), MaxFileBytes)
		}
		// A later step can print the file, and with this byte a line can start an instruction for
		// the init process.
		if strings.Contains(content, instructions.InstructionStartByte) {
			return fmt.Errorf("the file %q has the control character U+0001: write text without it", name)
		}
		total += len(content)
	}
	if total > MaxTotalBytes {
		return fmt.Errorf("the files have %d bytes in total, and the maximum is %d: write fewer or shorter files", total, MaxTotalBytes)
	}
	for _, file := range files {
		for dir := path.Dir(file.GetName()); dir != "."; dir = path.Dir(dir) {
			if _, ok := names[dir]; ok {
				return fmt.Errorf("the file %q is in the folder %q, and the AI Agent also wrote a file with that name: give the file a different name", file.GetName(), dir)
			}
		}
	}
	return nil
}
