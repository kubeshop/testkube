package executioncache

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/kubeshop/testkube/pkg/cloud"
)

func TestAcceptedFormats(t *testing.T) {
	const (
		gzip    = cloud.ExecutionCacheFormat_EXECUTION_CACHE_FORMAT_GZIP
		zstd    = cloud.ExecutionCacheFormat_EXECUTION_CACHE_FORMAT_ZSTD
		unknown = cloud.ExecutionCacheFormat(99)
	)
	tests := []struct {
		name   string
		values []cloud.ExecutionCacheFormat
		want   []Format
	}{
		{name: "an agent that names no format reads gzip", want: []Format{FormatGzip}},
		{name: "zstd comes before gzip in any order of the request", values: []cloud.ExecutionCacheFormat{gzip, zstd}, want: []Format{FormatZstd, FormatGzip}},
		{name: "a format of a later version is left out", values: []cloud.ExecutionCacheFormat{unknown}, want: []Format{FormatGzip}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, AcceptedFormats(tt.values))
		})
	}
}
