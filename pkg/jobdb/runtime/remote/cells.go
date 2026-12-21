package remote

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/colony-2/jobdb-client/pkg/jobdb"
	"github.com/colony-2/jobdb-client/pkg/jobdb/internal/runtimeapi"
	"net/http"
	"strings"
)

func convertCellJSON[A, B any](v A) (B, error) {
	var out B
	raw, e := json.Marshal(v)
	if e == nil {
		e = json.Unmarshal(raw, &out)
	}
	return out, e
}

func decodeCellResponse[T any](resp *http.Response, err error) (T, error) {
	var out T
	if err != nil {
		return out, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var body struct{ Code string }
		_ = json.NewDecoder(resp.Body).Decode(&body)
		if body.Code == "" {
			return out, fmt.Errorf("cell request: HTTP %d", resp.StatusCode)
		}
		return out, &jobdb.CellError{Code: body.Code, Status: resp.StatusCode}
	}
	err = json.NewDecoder(resp.Body).Decode(&out)
	return out, err
}

func (r *Runtime) CreateCell(ctx context.Context, q jobdb.CreateCellRequest) (jobdb.Cell, error) {
	body, e := convertCellJSON[jobdb.CreateCellRequest, runtimeapi.CreateCellRequest](q)
	if e != nil {
		return jobdb.Cell{}, e
	}
	return decodeCellResponse[jobdb.Cell](r.raw.CreateCell(ctx, q.TenantID, body))
}

func (r *Runtime) GetCell(ctx context.Context, q jobdb.CellKey) (jobdb.Cell, error) {
	return decodeCellResponse[jobdb.Cell](r.raw.GetCell(ctx, q.TenantID, q.CellID))
}

func (r *Runtime) ListCells(ctx context.Context, q jobdb.ListCellsRequest) (jobdb.ListCellsResponse, error) {
	params := runtimeapi.ListCellsParams{}
	if q.Name != "" {
		params.Name = &q.Name
	}
	if q.State != "" {
		state := runtimeapi.ListCellsParamsState(q.State)
		params.State = &state
	}
	if q.PageSize != 0 {
		size := int32(q.PageSize)
		params.PageSize = &size
	}
	if q.PageToken != "" {
		params.PageToken = &q.PageToken
	}
	return decodeCellResponse[jobdb.ListCellsResponse](r.raw.ListCells(ctx, q.TenantID, &params))
}

func (r *Runtime) UpdateCell(ctx context.Context, q jobdb.UpdateCellRequest) (jobdb.Cell, error) {
	body, e := convertCellJSON[jobdb.UpdateCellRequest, runtimeapi.UpdateCellRequest](q)
	if e != nil {
		return jobdb.Cell{}, e
	}
	return decodeCellResponse[jobdb.Cell](r.raw.UpdateCell(ctx, q.TenantID, q.CellID, &runtimeapi.UpdateCellParams{IfMatch: &q.IfMatch}, body))
}

func (r *Runtime) RetireCell(ctx context.Context, q jobdb.RetireCellRequest) (jobdb.Cell, error) {
	return decodeCellResponse[jobdb.Cell](r.raw.RetireCell(ctx, q.TenantID, q.CellID, &runtimeapi.RetireCellParams{IfMatch: &q.IfMatch}))
}

func (runtime *Runtime) RestoreCell(ctx context.Context, req jobdb.RestoreCellRequest) (jobdb.Cell, error) {
	params := runtimeapi.RestoreCellParams{}
	if req.IfMatch != "" {
		params.IfMatch = &req.IfMatch
	}
	return decodeCellResponse[jobdb.Cell](runtime.raw.RestoreCell(ctx, req.TenantID, req.CellID, &params))
}

func (l *remoteExecutionLease) ResolveCell(ctx context.Context, name string) (jobdb.ResolvedCell, error) {
	return decodeCellResponse[jobdb.ResolvedCell](l.runtime.raw.ResolveCellWithLease(ctx, l.jobKey.TenantId, l.jobKey.JobId, l.leaseID, &runtimeapi.ResolveCellWithLeaseParams{XJobDBLeaseToken: l.LeaseToken()}, runtimeapi.ResolveCellWithLeaseJSONRequestBody{Cell: name}))
}

func (l *remoteExecutionLease) LookupCell(ctx context.Context, name string) (jobdb.ResolvedCell, error) {
	resp, err := l.runtime.client.LookupCellWithLeaseWithResponse(ctx, l.jobKey.TenantId, l.jobKey.JobId, l.leaseID, &runtimeapi.LookupCellWithLeaseParams{XJobDBLeaseToken: l.LeaseToken()}, runtimeapi.LookupCellWithLeaseJSONRequestBody{Cell: name})
	if err != nil {
		return jobdb.ResolvedCell{}, err
	}
	if resp.StatusCode() != http.StatusOK || resp.JSON200 == nil {
		return jobdb.ResolvedCell{}, responseError("lookup cell with lease", resp.StatusCode(), resp.Body, jobdb.ErrExecutionLeaseLost)
	}
	return convertCellJSON[runtimeapi.ResolvedCell, jobdb.ResolvedCell](*resp.JSON200)
}

func (l *remoteExecutionLease) CreateCell(ctx context.Context, req jobdb.CreateCellRequest) (jobdb.Cell, error) {
	if req.TenantID != "" && req.TenantID != l.jobKey.TenantId {
		return jobdb.Cell{}, jobdb.ErrCellForbidden
	}
	body, err := convertCellJSON[jobdb.CreateCellRequest, runtimeapi.CreateCellRequest](req)
	if err != nil {
		return jobdb.Cell{}, err
	}
	resp, err := l.runtime.client.CreateCellWithLeaseWithResponse(ctx, l.jobKey.TenantId, l.jobKey.JobId, l.leaseID, &runtimeapi.CreateCellWithLeaseParams{XJobDBLeaseToken: l.LeaseToken()}, body)
	if err != nil {
		return jobdb.Cell{}, err
	}
	if resp.StatusCode() != http.StatusCreated || resp.JSON201 == nil {
		return jobdb.Cell{}, responseError("create cell with lease", resp.StatusCode(), resp.Body, jobdb.ErrExecutionLeaseLost)
	}
	return convertCellJSON[runtimeapi.Cell, jobdb.Cell](*resp.JSON201)
}

func isCellPath(path string) bool {
	p := strings.Split(path, "/")
	if len(p) < 5 || p[1] != "v1" || p[2] != "tenants" {
		return false
	}
	if p[4] == "cells" {
		return len(p) == 5 || len(p) == 6 || len(p) == 7 && (p[6] == "retire" || p[6] == "restore")
	}
	return (len(p) == 9 || len(p) == 10 && (p[9] == "resolve" || p[9] == "lookup")) && p[4] == "jobs" && p[6] == "leases" && p[8] == "cells"
}

func isCellRestorePath(path string) bool {
	parts := strings.Split(path, "/")
	return len(parts) == 7 && parts[1] == "v1" && parts[2] == "tenants" && parts[4] == "cells" && parts[6] == "restore"
}

func cellIfMatch(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}
