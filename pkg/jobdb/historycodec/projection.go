package historycodec

import (
	"encoding/json"
	"fmt"
	"github.com/colony-2/jobdb-client/pkg/jobdb"
	storagepb "github.com/colony-2/jobdb-client/pkg/jobdb/historycodec/internal/identitypb"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	"time"
)

var deterministicMarshal = proto.MarshalOptions{Deterministic: true}

func taskOutcomeToProto(payloadKind string, payload json.RawMessage) (*storagepb.TaskOutcome, error) {
	switch payloadKind {
	case PayloadKindApp:
		return storagepb.TaskOutcome_builder{AppOutput: applicationOutputBytes(payload)}.Build(), nil
	case PayloadKindAppError:
		var decoded jobdb.AppErrorPayload
		if err := json.Unmarshal(payload, &decoded); err != nil {
			return nil, fmt.Errorf("decode app error payload: %w", err)
		}
		converted, err := appErrorPayloadToProto(decoded)
		if err != nil {
			return nil, err
		}
		return storagepb.TaskOutcome_builder{AppError: converted}.Build(), nil
	case PayloadKindSystemError:
		var decoded jobdb.SystemErrorPayload
		if err := json.Unmarshal(payload, &decoded); err != nil {
			return nil, fmt.Errorf("decode system error payload: %w", err)
		}
		return storagepb.TaskOutcome_builder{SystemError: systemErrorPayloadToProto(decoded)}.Build(), nil
	case PayloadKindTimeout:
		var decoded jobdb.TimeoutPayload
		if err := json.Unmarshal(payload, &decoded); err != nil {
			return nil, fmt.Errorf("decode timeout payload: %w", err)
		}
		return storagepb.TaskOutcome_builder{Timeout: timeoutPayloadToProto(decoded)}.Build(), nil
	default:
		return nil, fmt.Errorf("unsupported task outcome payload kind %q", payloadKind)
	}
}

func applicationOutputBytes(raw []byte) *storagepb.ApplicationOutputBytes {
	return storagepb.ApplicationOutputBytes_builder{Data: cloneBytes(raw)}.Build()
}

func appErrorPayloadToProto(payload jobdb.AppErrorPayload) (*storagepb.AppErrorPayload, error) {
	attrs, err := metadataFieldsToProto(payload.Attrs)
	if err != nil {
		return nil, fmt.Errorf("encode app error attrs: %w", err)
	}
	builder := storagepb.AppErrorPayload_builder{
		Message:    ptr(payload.Message),
		Level:      ptr(payload.Level),
		Attrs:      attrs,
		Stacktrace: append([]string(nil), payload.Stacktrace...),
	}
	if payload.InputRef != nil {
		builder.InputRef = inputReferenceToProto(*payload.InputRef)
	}
	return builder.Build(), nil
}

func systemErrorPayloadToProto(payload jobdb.SystemErrorPayload) *storagepb.SystemErrorPayload {
	builder := storagepb.SystemErrorPayload_builder{
		Message:    ptr(payload.Message),
		Component:  ptr(payload.Component),
		Code:       ptr(payload.Code),
		Retryable:  ptr(payload.Retryable),
		Stacktrace: append([]string(nil), payload.Stacktrace...),
	}
	if payload.InputRef != nil {
		builder.InputRef = inputReferenceToProto(*payload.InputRef)
	}
	return builder.Build()
}

func timeoutPayloadToProto(payload jobdb.TimeoutPayload) *storagepb.TimeoutPayload {
	builder := storagepb.TimeoutPayload_builder{
		Kind:      ptr(payload.Kind),
		After:     durationToProtoValue(time.Duration(payload.After)),
		Scope:     ptr(payload.Scope),
		Retryable: ptr(payload.Retryable),
		Component: ptr(payload.Component),
		Code:      ptr(payload.Code),
		Message:   ptr(payload.Message),
	}
	if payload.InputRef != nil {
		builder.InputRef = inputReferenceToProto(*payload.InputRef)
	}
	return builder.Build()
}

func metadataFieldsToProto(fields map[string]any) (map[string]*storagepb.MetadataValue, error) {
	if fields == nil {
		return nil, nil
	}
	out := make(map[string]*storagepb.MetadataValue, len(fields))
	for name, value := range fields {
		converted, err := metadataValueToProto(value)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		out[name] = converted
	}
	return out, nil
}

func metadataValueToProto(value any) (*storagepb.MetadataValue, error) {
	switch v := value.(type) {
	case nil:
		return storagepb.MetadataValue_builder{NullValue: ptr(true)}.Build(), nil
	case bool:
		return storagepb.MetadataValue_builder{BoolValue: ptr(v)}.Build(), nil
	case string:
		return storagepb.MetadataValue_builder{StringValue: ptr(v)}.Build(), nil
	case json.Number:
		return jsonNumberToMetadataValue(v)
	case int:
		return int64MetadataValue(int64(v)), nil
	case int8:
		return int64MetadataValue(int64(v)), nil
	case int16:
		return int64MetadataValue(int64(v)), nil
	case int32:
		return int64MetadataValue(int64(v)), nil
	case int64:
		return int64MetadataValue(v), nil
	case uint:
		return uint64MetadataValue(uint64(v))
	case uint8:
		return uint64MetadataValue(uint64(v))
	case uint16:
		return uint64MetadataValue(uint64(v))
	case uint32:
		return uint64MetadataValue(uint64(v))
	case uint64:
		return uint64MetadataValue(v)
	case float32:
		return float64MetadataValue(float64(v))
	case float64:
		return float64MetadataValue(v)
	case []any:
		return metadataListToProto(v)
	case map[string]any:
		return metadataMapValueToProto(v)
	case json.RawMessage:
		if !json.Valid(v) {
			return nil, fmt.Errorf("raw metadata value must be valid JSON")
		}
		decoded, err := decodeJSONValue(v)
		if err != nil {
			return nil, err
		}
		return metadataValueToProto(decoded)
	default:
		raw, err := json.Marshal(value)
		if err != nil {
			return nil, err
		}
		if !json.Valid(raw) {
			return nil, fmt.Errorf("metadata value cannot be represented as JSON")
		}
		decoded, err := decodeJSONValue(raw)
		if err != nil {
			return nil, err
		}
		return metadataValueToProto(decoded)
	}
}

func metadataListToProto(values []any) (*storagepb.MetadataValue, error) {
	out := make([]*storagepb.MetadataValue, 0, len(values))
	for i, value := range values {
		converted, err := metadataValueToProto(value)
		if err != nil {
			return nil, fmt.Errorf("[%d]: %w", i, err)
		}
		out = append(out, converted)
	}
	return storagepb.MetadataValue_builder{
		ListValue: storagepb.MetadataList_builder{Values: out}.Build(),
	}.Build(), nil
}

func metadataMapValueToProto(fields map[string]any) (*storagepb.MetadataValue, error) {
	converted, err := metadataFieldsToProto(fields)
	if err != nil {
		return nil, err
	}
	return storagepb.MetadataValue_builder{
		MapValue: storagepb.MetadataMap_builder{Fields: converted}.Build(),
	}.Build(), nil
}

func durationToProto(value *jobdb.Duration) *durationpb.Duration {
	if value == nil {
		return nil
	}
	return durationToProtoValue(time.Duration(*value))
}

func durationToProtoValue(value time.Duration) *durationpb.Duration {
	if value == 0 {
		return nil
	}
	return durationpb.New(value)
}

func inputReferenceToProto(ref jobdb.InputReference) *storagepb.InputReference {
	return storagepb.InputReference_builder{Ordinal: ptr(ref.Ordinal), Hash: ptr(ref.Hash)}.Build()
}

func prerequisitesToProto(prereqs []jobdb.JobPrerequisite) []*storagepb.JobPrerequisite {
	out := make([]*storagepb.JobPrerequisite, 0, len(prereqs))
	for _, prereq := range prereqs {
		out = append(out, storagepb.JobPrerequisite_builder{
			JobId:     ptr(prereq.JobID),
			Condition: ptr(string(prereq.Condition)),
		}.Build())
	}
	return out
}

func ptr[T any](value T) *T {
	return &value
}

func cloneBytes(raw []byte) []byte {
	if raw == nil {
		return nil
	}
	return append([]byte(nil), raw...)
}
func cloneJSON(raw []byte) json.RawMessage {
	if raw == nil {
		return nil
	}
	return append(json.RawMessage(nil), raw...)
}
