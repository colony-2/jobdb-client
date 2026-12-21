package historycodec

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"github.com/colony-2/jobdb-client/pkg/jobdb"
	pb "github.com/colony-2/jobdb-client/pkg/jobdb/historycodec/internal/identitypb"
	"google.golang.org/protobuf/types/known/timestamppb"
	"time"
)

func executionValue(raw []byte) (*pb.ExecutionValue, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		return nil, err
	}
	return valueToExecution(v)
}

func valueToExecution(v any) (*pb.ExecutionValue, error) {
	p := new(pb.ExecutionValue)
	switch v := v.(type) {
	case nil:
		p.SetNullValue(true)
	case bool:
		p.SetBoolValue(v)
	case string:
		p.SetStringValue(v)
	case json.Number:
		p.SetNumberValue(v.String())
	case []any:
		a := new(pb.ExecutionArray)
		items := make([]*pb.ExecutionValue, 0, len(v))
		for _, x := range v {
			y, e := valueToExecution(x)
			if e != nil {
				return nil, e
			}
			items = append(items, y)
		}
		a.SetItems(items)
		p.SetArrayValue(a)
	case map[string]any:
		o := new(pb.ExecutionObject)
		fields := map[string]*pb.ExecutionValue{}
		for k, x := range v {
			y, e := valueToExecution(x)
			if e != nil {
				return nil, e
			}
			fields[k] = y
		}
		o.SetFields(fields)
		p.SetObjectValue(o)
	default:
		return nil, fmt.Errorf("unsupported execution value %T", v)
	}
	return p, nil
}

func executionTime(t time.Time) *timestamppb.Timestamp {
	if t.IsZero() {
		return nil
	}
	return timestamppb.New(t)
}

func snapshotToProto(s *jobdb.ExecutionSnapshot) *pb.ExecutionSnapshot {
	if s == nil {
		return nil
	}
	p := new(pb.ExecutionSnapshot)
	p.SetData(s.Data)
	arts := make([]*pb.ExecutionArtifact, 0, len(s.Artifacts))
	for _, a := range s.Artifacts {
		k := a.Key
		v := new(pb.ExecutionArtifact)
		v.SetName(a.Name)
		v.SetJobId(k.JobId)
		v.SetOrdinal(k.TaskOrdinal)
		v.SetStoredName(k.Name)
		v.SetSizeBytes(k.SizeBytes)
		arts = append(arts, v)
	}
	p.SetArtifacts(arts)
	return p
}

func executionProjection(r jobdb.ExecutionRecord) (*pb.ExecutionRecord, error) {
	raw, err := json.Marshal(r)
	if err != nil {
		return nil, err
	}
	if _, err = jobdb.DecodeExecutionRecord(raw); err != nil {
		return nil, err
	}
	p := new(pb.ExecutionRecord)
	p.SetVersion(r.Version)
	p.SetKind(r.Kind)
	p.SetId(r.ID)
	p.SetActivation(r.Activation)
	if r.Versions != nil {
		v := new(pb.ExecutionVersions)
		v.SetExecutionPatternVersion(r.Versions.ExecutionPatternVersion)
		v.SetJobdbVersion(r.Versions.JobDBVersion)
		v.SetConsumerVersions(r.Versions.ConsumerVersions)
		p.SetVersions(v)
	}
	p.SetAt(executionTime(r.At))
	p.SetAttempt(int32(r.Attempt))
	p.SetDeadline(executionTime(r.Deadline))
	p.SetTotalDeadline(executionTime(r.TotalDeadline))
	p.SetInput(snapshotToProto(r.Input))
	p.SetOutput(snapshotToProto(r.Output))
	p.SetRule(r.Rule)
	p.SetDisposition(r.Disposition)
	if r.Retryable != nil {
		p.SetRetryable(*r.Retryable)
	}
	p.SetRetry(r.Retry)
	p.SetWakeAt(executionTime(r.WakeAt))
	if r.Source != nil {
		p.SetSourceTenant(r.Source.TenantId)
		p.SetSourceJob(r.Source.JobId)
	}
	if r.AlternateAt != nil {
		p.SetAlternateAt(executionTime(*r.AlternateAt))
	}
	p.SetExecutionTaskType(r.ExecutionTaskType)
	p.SetPrerequisites(prerequisitesToProto(r.Prerequisites))
	if len(r.Dependencies) > 0 {
		raw, _ := json.Marshal(r.Dependencies)
		v, e := executionValue(raw)
		if e != nil {
			return nil, e
		}
		p.SetDependencies(v)
	}
	if r.Kind == "restart" && len(r.Descriptor) > 0 {
		rs, e := executionRecordsToProto(r.Descriptor)
		if e != nil {
			return nil, e
		}
		p.SetRetained(rs)
	} else {
		v, e := executionValue(r.Descriptor)
		if e != nil {
			return nil, e
		}
		p.SetDescriptor(v)
	}
	switch r.Kind {
	case "continuation", "dependency_binding":
		v, e := executionValue(r.Payload)
		if e != nil {
			return nil, e
		}
		p.SetLifecyclePayload(v)
	default:
		p.SetApplicationPayload(r.Payload)
	}
	if r.ErrorKind != "" {
		v, e := taskOutcomeToProto(r.ErrorKind, r.Error)
		if e != nil {
			return nil, e
		}
		p.SetError(v)
	}
	return p, nil
}

func executionRecordsToProto(raw []byte) ([]*pb.ExecutionRecord, error) {
	var records []json.RawMessage
	if err := json.Unmarshal(raw, &records); err != nil {
		return nil, err
	}
	out := make([]*pb.ExecutionRecord, 0, len(records))
	for _, raw := range records {
		r, e := jobdb.DecodeExecutionRecord(raw)
		if e != nil {
			return nil, e
		}
		p, e := executionProjection(r)
		if e != nil {
			return nil, e
		}
		out = append(out, p)
	}
	return out, nil
}

// ExecutionIdentity is the version-4 deterministic storage identity, shared by
// wait producers, consumers, and migration. It never hashes the public JSON view.
func ExecutionIdentity(r jobdb.ExecutionRecord) (string, error) {
	// The public execution JSON boundary compacts embedded RawMessage values.
	// Normalize that presentation once so a producer and its persisted record
	// identify the same wait, even when the caller supplied JSON whitespace.
	raw, err := json.Marshal(r)
	if err != nil {
		return "", err
	}
	r, err = jobdb.DecodeExecutionRecord(raw)
	if err != nil {
		return "", err
	}
	p, err := executionProjection(r)
	if err != nil {
		return "", err
	}
	raw, err = deterministicMarshal.Marshal(p)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(raw)), nil
}
