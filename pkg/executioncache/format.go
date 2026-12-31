package executioncache

import (
	"slices"
	"strings"

	"github.com/kubeshop/testkube/pkg/cloud"
)

// Format is how the archive of an entry is compressed.
//
// The format is part of the object name and not of the key. One key can then have an entry
// per format, and an agent that reads only gzip never gets an archive it cannot unpack.
type Format string

const (
	// FormatGzip is the zero value, because every agent reads it.
	FormatGzip Format = ""
	FormatZstd Format = "zstd"
)

// formats lists every format, the preferred one first.
var formats = []Format{FormatZstd, FormatGzip}

// Suffix ends the object name of an entry in this format.
func (f Format) Suffix() string {
	if f == FormatZstd {
		return ".tar.zst"
	}
	return ObjectSuffix
}

// ContentType is the media type of an entry in this format.
func (f Format) ContentType() string {
	if f == FormatZstd {
		return "application/zstd"
	}
	return "application/gzip"
}

func (f Format) ToProto() cloud.ExecutionCacheFormat {
	if f == FormatZstd {
		return cloud.ExecutionCacheFormat_EXECUTION_CACHE_FORMAT_ZSTD
	}
	return cloud.ExecutionCacheFormat_EXECUTION_CACHE_FORMAT_GZIP
}

// ParseFormat reports false for a format that this version does not know.
func ParseFormat(value cloud.ExecutionCacheFormat) (Format, bool) {
	for _, format := range formats {
		if format.ToProto() == value {
			return format, true
		}
	}
	return FormatGzip, false
}

// AcceptedFormats returns the formats an agent can unpack, the preferred one first. Gzip
// is always one of them, and a format that this version does not know is left out.
func AcceptedFormats(values []cloud.ExecutionCacheFormat) []Format {
	accepted := make([]Format, 0, len(formats))
	for _, format := range formats {
		if format == FormatGzip || slices.Contains(values, format.ToProto()) {
			accepted = append(accepted, format)
		}
	}
	return accepted
}

// formatOf returns the format that the name of an object declares.
func formatOf(objectName string) Format {
	if strings.HasSuffix(objectName, FormatZstd.Suffix()) {
		return FormatZstd
	}
	return FormatGzip
}
