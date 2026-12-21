package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/colony-2/jobdb-client/pkg/jobdb"
	"github.com/colony-2/jobdb-client/pkg/jobdb/internal/runtimeapi"
	"io"
	"strings"
)

// Strictly decode the new action before canonicalization. The token walker
// detects duplicates at every depth; ordinary JSON maps would discard them.
func validateResourceJSON(raw []byte) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var value func(string) error
	value = func(path string) error {
		t, err := d.Token()
		if err != nil {
			return err
		}
		if t == nil && !strings.HasPrefix(path, ".clientPayloadUpdate.value") {
			return jobdb.ErrInvalidResourceBackoff
		}
		if delim, ok := t.(json.Delim); ok {
			switch delim {
			case '{':
				seen := map[string]bool{}
				for d.More() {
					k, e := d.Token()
					if e != nil {
						return e
					}
					key, ok := k.(string)
					if !ok || seen[key] {
						return jobdb.ErrInvalidResourceBackoff
					}
					seen[key] = true
					if e = value(path + "." + key); e != nil {
						return e
					}
				}
				_, err = d.Token()
			case '[':
				for d.More() {
					if err = value(path + "[]"); err != nil {
						return err
					}
				}
				_, err = d.Token()
			default:
				return jobdb.ErrInvalidResourceBackoff
			}
		}
		return err
	}
	if err := value(""); err != nil {
		return err
	}
	if _, err := d.Token(); err != io.EOF {
		return jobdb.ErrInvalidResourceBackoff
	}
	var req jobdb.ResourceBackoffRequest
	strict := json.NewDecoder(bytes.NewReader(raw))
	strict.DisallowUnknownFields()
	if err := strict.Decode(&req); err != nil {
		return err
	}
	// All normalized timing values are required, including an explicit zero jitter.
	var root map[string]json.RawMessage
	_ = json.Unmarshal(raw, &root)
	for _, key := range []string{"version", "requestId", "invocation", "attempt", "reason", "policy", "resume"} {
		if _, ok := root[key]; !ok {
			return jobdb.ErrInvalidResourceBackoff
		}
	}
	var resume map[string]json.RawMessage
	_ = json.Unmarshal(root["resume"], &resume)
	for _, key := range []string{"version", "checkpointOrdinal", "checkpointHash", "invocation", "attempt", "route", "payloadRevision"} {
		if _, ok := resume[key]; !ok {
			return jobdb.ErrInvalidResourceBackoff
		}
	}
	var policy map[string]json.RawMessage
	_ = json.Unmarshal(root["policy"], &policy)
	for _, key := range []string{"version", "initial", "growth", "maximum", "jitter"} {
		if _, ok := policy[key]; !ok {
			return jobdb.ErrInvalidResourceBackoff
		}
	}
	return req.Validate()
}

func (l *remoteExecutionLease) RescheduleResourceBackoff(ctx context.Context, req jobdb.ResourceBackoffRequest) (jobdb.ResourceBackoffReceipt, error) {
	var zero jobdb.ResourceBackoffReceipt
	if err := l.state.ResourceBackoff.Validate(false); err != nil {
		return zero, err
	}
	if l.delegation != nil && !l.delegation.Permissions.ResourceBackoff {
		return zero, jobdb.ErrLeasePermissionDenied
	}
	if err := req.Validate(); err != nil {
		return zero, err
	}
	frozen, err := jobdb.CloneResourceBackoffRequest(req)
	if err != nil {
		return zero, err
	}
	req = frozen
	// Generated transport retries, if configured by a caller, receive exactly the
	// same immutable typed request. No new request ID or timing sample is made.
	resp, err := l.runtime.client.RescheduleResourceBackoffWithResponse(ctx, l.jobKey.TenantId, l.jobKey.JobId, l.leaseID, &runtimeapi.RescheduleResourceBackoffParams{XJobDBLeaseToken: l.LeaseToken()}, req)
	if err != nil {
		return zero, jobdb.ClassifyRuntimeIO(err, "resource_backoff", &l.jobKey, nil)
	}
	if resp.StatusCode() != 200 || resp.JSON200 == nil {
		if resp.StatusCode() == 501 {
			return zero, jobdb.ErrResourceBackoffUnsupported
		}
		return zero, responseErrorAt("resource backoff", resp.StatusCode(), resp.Body, jobdb.ErrExecutionLeaseLost, &l.jobKey, nil)
	}
	receipt := jobdb.ResourceBackoffReceipt(*resp.JSON200)
	if receipt.Version != 1 || receipt.RequestID != req.RequestID || receipt.JobKey != l.jobKey || receipt.LeaseID != l.leaseID {
		return zero, fmt.Errorf("invalid resource receipt")
	}
	return receipt, nil
}
