package tools

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
)

type fakeArtifactURLGetter struct {
	calls int
	url   string
	err   error
}

func (f *fakeArtifactURLGetter) GetArtifactURL(context.Context, string, string) (string, error) {
	f.calls++
	return f.url, f.err
}

type fakeArtifactReader struct {
	err error
}

func (f fakeArtifactReader) ReadArtifact(context.Context, string, string, ArtifactReadParams) (string, error) {
	return "", f.err
}

// The URL must stay usable when copied from the text: a JSON-escaped & would break its signature.
func TestGetArtifactURL_ReturnsTheURLUnescaped(t *testing.T) {
	signed := "https://storage.example/exec-42/test-failed-1.png?X-Amz-Expires=900&X-Amz-Signature=ab12"
	_, handler := GetArtifactURL(&fakeArtifactURLGetter{url: signed})

	result := callTool(t, handler, map[string]any{"executionId": "exec-42", "fileName": "test-failed-1.png"})

	assert.False(t, result.IsError)
	assert.Equal(t, `{"fileName":"test-failed-1.png","url":"`+signed+`"}`, resultText(t, result))
}

func TestGetArtifactURL_Errors(t *testing.T) {
	t.Run("missing fileName asks for no URL", func(t *testing.T) {
		getter := &fakeArtifactURLGetter{url: "https://storage.example/a"}
		_, handler := GetArtifactURL(getter)

		result := callTool(t, handler, map[string]any{"executionId": "exec-42"})

		assert.True(t, result.IsError)
		assert.Zero(t, getter.calls)
	})
	t.Run("client error", func(t *testing.T) {
		_, handler := GetArtifactURL(&fakeArtifactURLGetter{err: errors.New("HTTP 404: artifact not found")})

		result := callTool(t, handler, map[string]any{"executionId": "exec-42", "fileName": "missing.png"})

		assert.True(t, result.IsError)
		assert.Contains(t, resultText(t, result), "artifact not found")
	})
}

// A binary artifact is an answer, not a failure: the note names the tool that downloads it.
func TestReadArtifact_BinaryPointsToGetArtifactURL(t *testing.T) {
	_, handler := ReadArtifact(fakeArtifactReader{err: &BinaryArtifactError{Size: 185229}})

	result := callTool(t, handler, map[string]any{"executionId": "exec-42", "fileName": "test-failed-1.png"})

	assert.False(t, result.IsError)
	assert.Equal(t, `Artifact "test-failed-1.png" is a binary file (180.9 KB), so it can't be shown as text. Call get_artifact_url to get a link to download it.`, resultText(t, result))
}
