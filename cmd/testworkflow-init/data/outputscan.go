package data

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

var (
	outputsDir = "/testkube/outputs"
)

const (
	MaxOutputSize = 4096
)

func GetOutputsDir() string {
	return outputsDir
}

func SetOutputsDir(dir string) {
	outputsDir = dir
}

// ScanStepOutputs reads files from OutputsDir and stores their contents
// as per-step outputs. Files exceeding MaxOutputSize are skipped.
// It returns the scanned values, so the caller may publish them further
// (e.g. as workflow-level outputs readable by a parent workflow).
func ScanStepOutputs(stepId string) (map[string]string, error) {
	return scanStepOutputsFrom(outputsDir, stepId)
}

func scanStepOutputsFrom(dir, stepId string) (map[string]string, error) {
	if stepId == "" {
		return nil, nil
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to read outputs directory: %w", err)
	}

	values := make(map[string]string)
	state := GetState()
	for _, entry := range entries {
		if entry.IsDir() || strings.HasPrefix(entry.Name(), ".") || !entry.Type().IsRegular() {
			continue
		}

		name := entry.Name()
		path := filepath.Join(dir, name)
		info, err := entry.Info()
		if err != nil {
			continue
		}
		if info.Size() > MaxOutputSize {
			fmt.Fprintf(os.Stderr, "warn: step output %q exceeds %d byte limit, skipping (use step.results for large files)\n", name, MaxOutputSize)
			continue
		}

		content, err := os.ReadFile(path)
		if err != nil {
			fmt.Fprintf(os.Stderr, "warn: failed to read step output %q: %s\n", name, err.Error())
			continue
		}

		value := strings.TrimSpace(string(content))
		state.SetStepOutput(stepId, name, value)
		values[name] = value
	}
	return values, nil
}

// PartitionSensitiveOutputs splits the scanned outputs into the ones that may leave
// the pod and the names of the ones that may not.
//
// Values are published by printing an instruction to the log stream, which is
// obfuscated on its way out - a sensitive value would reach the execution record
// partially masked, so the consumer would silently read a corrupted value. Withholding
// it keeps the workflow-local output intact while refusing to publish something the
// reader could not trust; the caller publishes a marker in its place, so that a reader
// asking for it fails instead of receiving nothing.
func PartitionSensitiveOutputs(values map[string]string, sensitiveWords []string) (publishable map[string]string, withheld []string) {
	publishable = make(map[string]string, len(values))
	for name, value := range values {
		if containsAny(value, sensitiveWords) {
			withheld = append(withheld, name)
			continue
		}
		publishable[name] = value
	}
	sort.Strings(withheld)
	return publishable, withheld
}

func containsAny(value string, words []string) bool {
	for _, word := range words {
		if word != "" && strings.Contains(value, word) {
			return true
		}
	}
	return false
}

// PrepareOutputsDir gives the step an empty outputs directory that the step can write.
func PrepareOutputsDir() error {
	return prepareOutputsDir(outputsDir, os.RemoveAll)
}

// prepareOutputsDir takes the removal as a parameter, so a test can give the result of a
// removal that the parent directory refuses.
func prepareOutputsDir(dir string, removeAll func(string) error) error {
	if err := removeAll(dir); err != nil && !os.IsNotExist(err) {
		// The removal needs a permission on the parent, not on the directory. A parent with the
		// sticky bit refuses when another user owns the directory, as an emptyDir does under
		// gVisor. A mount point refuses too. The step needs only an empty directory that it can
		// write, so the directory stays when it is that.
		if inPlaceErr := emptyInPlace(dir); inPlaceErr != nil {
			return fmt.Errorf("failed to clear outputs directory: %w (in place: %v)", err, inPlaceErr)
		}
	}
	if err := os.MkdirAll(dir, 0777); err != nil {
		return fmt.Errorf("failed to create outputs directory: %w", err)
	}
	EnsureGroupWritable(dir)
	return nil
}

// emptyInPlace removes the entries of a directory and checks that the step can write to it.
func emptyInPlace(dir string) error {
	// Lstat does not follow a symbolic link, so the files of another directory stay.
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is not a directory", dir)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err := os.RemoveAll(filepath.Join(dir, entry.Name())); err != nil {
			return err
		}
	}
	// The removal gives the step a directory of its own. A directory of another user is equal
	// to that only when the step can write to it.
	probe, err := os.CreateTemp(dir, ".write-check-")
	if err != nil {
		return err
	}
	_ = probe.Close()
	return os.Remove(probe.Name())
}

// EnsureGroupWritable adds the group write bit to a directory while preserving
// all existing permission bits (including setgid from FSGroup).
// This is needed because MkdirAll respects umask (typically 0022), creating
// directories as 0755. In multi-container pods sharing an FSGroup, other
// containers with different UIDs need the group write bit to create entries.
func EnsureGroupWritable(path string) {
	if info, err := os.Stat(path); err == nil {
		_ = os.Chmod(path, info.Mode()|0020)
	}
}
