package historycodec

import (
	"bytes"
	"encoding/json"
	"fmt"
	storagepb "github.com/colony-2/jobdb-client/pkg/jobdb/historycodec/internal/identitypb"
	"math"
	"strconv"
	"strings"
)

func jsonNumberToMetadataValue(value json.Number) (*storagepb.MetadataValue, error) {
	text := value.String()
	if !strings.ContainsAny(text, ".eE") {
		if i, err := value.Int64(); err == nil {
			return int64MetadataValue(i), nil
		}
	}
	f, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return nil, err
	}
	return float64MetadataValue(f)
}

func int64MetadataValue(value int64) *storagepb.MetadataValue {
	return storagepb.MetadataValue_builder{IntValue: ptr(value)}.Build()
}

func uint64MetadataValue(value uint64) (*storagepb.MetadataValue, error) {
	const maxInt64 = uint64(1<<63 - 1)
	if value > maxInt64 {
		return nil, fmt.Errorf("uint64 value %d exceeds int64 metadata range", value)
	}
	return int64MetadataValue(int64(value)), nil
}

func float64MetadataValue(value float64) (*storagepb.MetadataValue, error) {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return nil, fmt.Errorf("floating-point metadata values must be finite")
	}
	return storagepb.MetadataValue_builder{DoubleValue: ptr(value)}.Build(), nil
}

func decodeJSONValue(raw []byte) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	return value, nil
}
