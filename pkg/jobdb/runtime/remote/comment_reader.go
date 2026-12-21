package remote

import (
	"bytes"
	"io"
)

type commentArtifactReader struct {
	name string
	data []byte
}

func (reader commentArtifactReader) Name() string { return reader.name }
func (reader commentArtifactReader) Size() int64  { return int64(len(reader.data)) }
func (reader commentArtifactReader) Open() (io.ReadCloser, error) {
	return io.NopCloser(bytes.NewReader(reader.data)), nil
}
