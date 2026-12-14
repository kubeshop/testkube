package tools

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func makeLines(n int) string {
	lines := make([]string, n)
	for i := range lines {
		lines[i] = fmt.Sprintf("line %d content", i+1)
	}
	return strings.Join(lines, "\n")
}

func TestProcessArtifact_DefaultFirst100Lines(t *testing.T) {
	content := []byte(makeLines(500))
	result := ProcessArtifact(content, "test.log", ArtifactReadParams{})

	assert.Contains(t, result, "Total lines: 500")
	assert.Contains(t, result, "Showing: lines 1-100 of 500")
	assert.Contains(t, result, "line 1 content")
	assert.Contains(t, result, "line 100 content")
	assert.NotContains(t, result, "line 101 content")
}

func TestProcessArtifact_ShortFile(t *testing.T) {
	content := []byte(makeLines(50))
	result := ProcessArtifact(content, "test.log", ArtifactReadParams{})

	assert.Contains(t, result, "Total lines: 50")
	assert.Contains(t, result, "Showing: lines 1-50 of 50")
	assert.Contains(t, result, "line 50 content")
}

func TestProcessArtifact_EmptyArtifact(t *testing.T) {
	result := ProcessArtifact([]byte(""), "test.log", ArtifactReadParams{})
	assert.Contains(t, result, "Total lines: 1")
}

func TestProcessArtifact_LineRange(t *testing.T) {
	content := []byte(makeLines(500))
	result := ProcessArtifact(content, "test.log", ArtifactReadParams{StartLine: 200, EndLine: 250})

	assert.Contains(t, result, "Showing: lines 200-250 of 500")
	assert.Contains(t, result, "line 200 content")
	assert.Contains(t, result, "line 250 content")
	assert.NotContains(t, result, "line 199 content")
	assert.NotContains(t, result, "line 251 content")
}

func TestProcessArtifact_LineRangeExceedsMaxLines(t *testing.T) {
	content := []byte(makeLines(500))
	result := ProcessArtifact(content, "test.log", ArtifactReadParams{StartLine: 1, EndLine: 400})

	assert.Contains(t, result, "Showing: lines 1-200 of 500")
	assert.Contains(t, result, "line 200 content")
	assert.NotContains(t, result, "line 201 content")
}

func TestProcessArtifact_StartLineOnly(t *testing.T) {
	content := []byte(makeLines(500))
	result := ProcessArtifact(content, "test.log", ArtifactReadParams{StartLine: 400})

	assert.Contains(t, result, "Showing: lines 400-499 of 500")
	assert.Contains(t, result, "line 400 content")
	assert.Contains(t, result, "line 499 content")
}

func TestProcessArtifact_StartLineOnlyShortFile(t *testing.T) {
	content := []byte(makeLines(450))
	result := ProcessArtifact(content, "test.log", ArtifactReadParams{StartLine: 400})

	assert.Contains(t, result, "Showing: lines 400-450 of 450")
	assert.Contains(t, result, "line 400 content")
	assert.Contains(t, result, "line 450 content")
}

func TestProcessArtifact_StartLineBeyondEnd(t *testing.T) {
	content := []byte(makeLines(100))
	result := ProcessArtifact(content, "test.log", ArtifactReadParams{StartLine: 200})

	assert.Contains(t, result, "0 lines")
	assert.Contains(t, result, "exceeds total")
	assert.NotContains(t, result, "line 1 content")
}

func TestProcessArtifact_Grep(t *testing.T) {
	lines := []string{
		"line 1 normal",
		"line 2 normal",
		"line 3 ERROR something failed",
		"line 4 normal",
		"line 5 normal",
		"line 6 normal",
		"line 7 ERROR another failure",
		"line 8 normal",
	}
	content := []byte(strings.Join(lines, "\n"))
	result := ProcessArtifact(content, "test.log", ArtifactReadParams{Grep: "ERROR"})

	assert.Contains(t, result, "2 grep matches")
	assert.Contains(t, result, "ERROR something failed")
	assert.Contains(t, result, "ERROR another failure")
}

func TestProcessArtifact_GrepCaseInsensitive(t *testing.T) {
	content := []byte("line 1\nERROR here\nerror there\nLine 4\n")
	result := ProcessArtifact(content, "test.log", ArtifactReadParams{Grep: "error"})

	assert.Contains(t, result, "2 grep matches")
}

func TestProcessArtifact_GrepNoMatches(t *testing.T) {
	content := []byte(makeLines(100))
	result := ProcessArtifact(content, "test.log", ArtifactReadParams{Grep: "NONEXISTENT"})

	assert.Contains(t, result, "0 grep matches")
}

func TestProcessArtifact_Binary(t *testing.T) {
	content := []byte("PNG\x89\x00\x00binary\x00data")
	result := ProcessArtifact(content, "image.png", ArtifactReadParams{})

	assert.Contains(t, result, `Artifact "image.png" is a binary file (17 B)`)
	assert.Contains(t, result, "get_artifact_url")
}

// failingReader fails any read, so a test sees whether ReadArtifactContent read past the first bytes.
type failingReader struct{}

func (failingReader) Read([]byte) (int, error) {
	return 0, errors.New("read past the first bytes")
}

// ReadArtifactContent must stop a binary download after its first bytes, and return text whole.
func TestReadArtifactContent(t *testing.T) {
	binaryHead := append([]byte("\x89PNG\x00"), bytes.Repeat([]byte("x"), binarySniffLen-5)...)
	longText := strings.Repeat("a line of text\n", 100)

	tests := []struct {
		name       string
		body       io.Reader
		size       int64
		want       string
		wantBinary *BinaryArtifactError
	}{
		{name: "text longer than the sniffed bytes", body: strings.NewReader(longText), size: int64(len(longText)), want: longText},
		{name: "empty", body: strings.NewReader(""), size: 0, want: ""},
		{name: "binary stops after the first bytes", body: io.MultiReader(bytes.NewReader(binaryHead), failingReader{}), size: 185229, wantBinary: &BinaryArtifactError{Size: 185229}},
		{name: "short binary", body: strings.NewReader("PK\x03\x04\x00"), size: -1, wantBinary: &BinaryArtifactError{Size: -1}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ReadArtifactContent(tt.body, tt.size)
			if tt.wantBinary != nil {
				var binary *BinaryArtifactError
				require.ErrorAs(t, err, &binary)
				assert.Equal(t, tt.wantBinary, binary)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestProcessArtifact_HardCap(t *testing.T) {
	content := []byte(makeLines(1000))
	result := ProcessArtifact(content, "test.log", ArtifactReadParams{StartLine: 1, EndLine: 1000})

	// Should cap at 200 lines
	assert.Contains(t, result, "Showing: lines 1-200 of 1000")
	assert.NotContains(t, result, "line 201 content")
}
