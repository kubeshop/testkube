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
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode"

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

// CheckName returns an error for a name that the step cannot write as a file in its working
// directory. A valid name is a relative path in its short form, with "/" between the folders.
func CheckName(name string) error {
	if name == "" {
		return errors.New("the file name is empty: give a path relative to the working directory, such as reports/result.csv")
	}
	if len(name) > MaxNameBytes {
		return fmt.Errorf("the file name has %d bytes, and the maximum is %d: use a shorter name", len(name), MaxNameBytes)
	}
	// A control character can start a new line in the step log, where the step prints the name.
	if strings.ContainsFunc(name, unicode.IsControl) {
		return fmt.Errorf("the file name %q has a control character: use only printable characters", name)
	}
	if strings.Contains(name, `\`) {
		return fmt.Errorf(`the file name %q has a "\": use "/" between the folders`, name)
	}
	if !filepath.IsLocal(filepath.FromSlash(name)) {
		return fmt.Errorf(`the file name %q is not in the working directory: give a relative path with no ".." that goes above it`, name)
	}
	// The author matches the names in the artifact paths of the step, so a name must have one
	// form only.
	if clean := path.Clean(name); clean != name {
		return fmt.Errorf("the file name %q is not in its short form: write it as %q", name, clean)
	}
	if name == "." {
		return errors.New(`the file name "." is the working directory: give the name of a file in it`)
	}
	for _, element := range strings.Split(name, "/") {
		// A later step can give the name to a tool that reads it as an option.
		if strings.HasPrefix(element, "-") {
			return fmt.Errorf(`the file name %q has the element %q, which starts with "-": start each folder and file name with a letter, a digit, "." or "_"`, name, element)
		}
		// Git reads its own data from .git. macOS and Windows file systems ignore the case of a
		// name, so ".GIT" is the same folder there.
		if strings.EqualFold(element, ".git") {
			return fmt.Errorf(`the file name %q has the element %q, where git keeps its own data: write the file in another folder`, name, element)
		}
	}
	return nil
}

// Check returns an error when the files of one turn break a rule: a name that CheckName
// refuses, a name that two files use, a name that is the folder of another file, or a limit.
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
		size := len(file.GetContent())
		if size > MaxFileBytes {
			return fmt.Errorf("the file %q has %d bytes, and the maximum is %d: write a shorter file", name, size, MaxFileBytes)
		}
		total += size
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

// CheckReserved returns an error when a file, written in the absolute directory workDir, is in
// one of the reserved folders or is one of them. The workflow processes keep their own data in
// these folders, and a working directory such as "/" contains them.
func CheckReserved(workDir string, files []*cloud.AgentTurnFile, reserved []string) error {
	for _, file := range files {
		target := filepath.Join(workDir, filepath.FromSlash(file.GetName()))
		for _, dir := range reserved {
			if rel, err := filepath.Rel(dir, target); err == nil && filepath.IsLocal(rel) {
				return fmt.Errorf("the file %q is in %s, which the step keeps for its own data: write the file in another folder", file.GetName(), dir)
			}
		}
	}
	return nil
}

// CheckLinks returns an error when the path of a file, in the root, has a symbolic link in an
// element that exists, or when the file exists with more than one hard link. CheckReserved
// compares the names as text, so a link repo/link that points to ../.steps/gate takes a file
// that CheckReserved accepts to a reserved folder. A hard link can share its content with a
// reserved file in the same way. An earlier step or a repository can make a link, so the step
// writes no file through one.
func CheckLinks(root *os.Root, files []*cloud.AgentTurnFile) error {
	for _, file := range files {
		name := file.GetName()
		elements := strings.Split(name, "/")
		for i := range elements {
			element := path.Join(elements[:i+1]...)
			info, err := root.Lstat(filepath.FromSlash(element))
			if errors.Is(err, fs.ErrNotExist) {
				// The step makes the rest of the path, so it has no link.
				break
			}
			if err != nil {
				return fmt.Errorf("cannot check the path of the file %q: %w", name, err)
			}
			if info.Mode()&fs.ModeSymlink != 0 {
				return fmt.Errorf("the file %q is in the symbolic link %q, and the step writes no file through a link: write the file in another folder", name, element)
			}
			// A folder has a link for each folder in it, so only a file counts.
			if element == name && !info.IsDir() {
				if links := hardLinks(info); links > 1 {
					return fmt.Errorf("the file %q has %d hard links, and the step writes no file through a link: give the file another name", name, links)
				}
			}
		}
	}
	return nil
}
