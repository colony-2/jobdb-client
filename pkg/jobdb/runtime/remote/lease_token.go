package remote

import (
	"encoding/json"
	"github.com/colony-2/jobdb-client/pkg/jobdb"
	"strings"
	"time"
)

const defaultLeaseTokenTTL = 30 * time.Second

type leaseTokenClaims struct {
	Cell                 jobdb.ResolvedCell `json:"cell"`
	Audience             string             `json:"audience"`
	Grant                string             `json:"grant,omitempty"`
	Principal            *string            `json:"principal,omitempty"`
	TenantID             string             `json:"tenant_id"`
	JobID                string             `json:"job_id"`
	LeaseID              string             `json:"lease_id"`
	WorkerID             string             `json:"worker_id,omitempty"`
	SchemaHash           string             `json:"schema_hash,omitempty"`
	LeaseDurationSeconds int64              `json:"lease_duration_seconds"`
	IssuedAt             int64              `json:"iat"`
	ExpiresAt            int64              `json:"exp"`
	ExpiresAtNS          int64              `json:"exp_ns,omitempty"`
}

func (c leaseTokenClaims) expiresAt() time.Time {
	if c.ExpiresAtNS > 0 {
		return time.Unix(0, c.ExpiresAtNS).UTC()
	}
	return time.Unix(c.ExpiresAt, 0).UTC()
}

func (c leaseTokenClaims) leaseDuration() time.Duration {
	if c.LeaseDurationSeconds <= 0 {
		return defaultLeaseTokenTTL
	}
	return time.Duration(c.LeaseDurationSeconds) * time.Second
}

// decodeOwner is syntax inspection for local derivation, not authentication.
func decodeOwner(token string) (leaseTokenClaims, error) {
	var c leaseTokenClaims
	if !strings.HasPrefix(token, ownerTokenPrefix) || len(token) > maxOwnerTokenBytes {
		return c, jobdb.ErrExecutionLeaseLost
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 || parts[2] == "" {
		return c, jobdb.ErrExecutionLeaseLost
	}
	raw, err := decodeTokenBase64(parts[1])
	if err != nil || decodeCanonical(raw, &c) != nil || c.Cell.CellID == "" || c.Cell.CellRepo == "" || jobdb.ValidateCellName(c.Cell.Cell) != nil || c.TenantID == "" || c.JobID == "" || c.LeaseID == "" || c.ExpiresAt == 0 || c.Audience == "" || c.Grant == "" {
		return leaseTokenClaims{}, jobdb.ErrExecutionLeaseLost
	}
	return c, nil
}

func sameGrantParent(a, b grantParent) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

type leaseTokenExpirySource interface {
	LeaseExpiry() time.Time
}

func leaseExpiry(lease jobdb.ExecutionLease) time.Time {
	if source, ok := lease.(leaseTokenExpirySource); ok {
		return source.LeaseExpiry()
	}
	return time.Time{}
}
