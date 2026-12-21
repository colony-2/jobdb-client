package configuration

import (
	"encoding/json"
	"errors"
	"github.com/colony-2/jobdb-client/pkg/jobdb"
	"github.com/colony-2/jobdb-client/pkg/jobdb/clientpayload"
	"unicode/utf8"
)

func ValidateTenant(tenant string) error {
	if tenant == "" || !utf8.ValidString(tenant) {
		return jobdb.ErrInvalidConfigurationRequest
	}
	return nil
}

func ValidateName(name string, l jobdb.ConfigurationLimits) error {
	if name == "" || !utf8.ValidString(name) {
		return jobdb.ErrInvalidConfigurationRequest
	}
	if len(name) > l.WithDefaults().MaxNameBytes {
		return jobdb.ErrConfigurationTooLarge
	}
	return nil
}

func ValidateValue(raw json.RawMessage, l jobdb.ConfigurationLimits) error {
	if len(raw) == 0 {
		return jobdb.ErrInvalidConfigurationRequest
	}
	_, err := clientpayload.DigestWithLimit(raw, l.WithDefaults().MaxValueBytes)
	if errors.Is(err, clientpayload.ErrTooLarge) {
		return jobdb.ErrConfigurationTooLarge
	}
	if err != nil {
		return jobdb.ErrInvalidConfigurationRequest
	}
	// Bound the actual JSON encoding (including HTML escaping), and reserve
	// the two object levels used by the snapshot envelope for nesting checks.
	encoded, err := json.Marshal(raw)
	if err != nil {
		return jobdb.ErrInvalidConfigurationRequest
	}
	if len(encoded) > l.WithDefaults().MaxValueBytes {
		return jobdb.ErrConfigurationTooLarge
	}
	envelope := append([]byte(`{"values":{"v":`), encoded...)
	envelope = append(envelope, '}', '}')
	if _, err := clientpayload.DigestWithLimit(envelope, len(envelope)); err != nil {
		return jobdb.ErrInvalidConfigurationRequest
	}
	return nil
}

func ValidateRevision(revision string) bool {
	if len(revision) == 0 || len(revision) > 128 {
		return false
	}
	for _, c := range revision {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

func ValidateSnapshot(s jobdb.ConfigurationSnapshot, l jobdb.ConfigurationLimits) error {
	l = l.WithDefaults()
	if !ValidateRevision(s.Revision) || s.Values == nil {
		return jobdb.ErrConfigurationFailed
	}
	if len(s.Values) > l.MaxEntries {
		return jobdb.ErrConfigurationReadTooLarge
	}
	for name, value := range s.Values {
		for _, err := range []error{ValidateName(name, l), ValidateValue(value, l)} {
			if errors.Is(err, jobdb.ErrConfigurationTooLarge) {
				return jobdb.ErrConfigurationReadTooLarge
			}
			if err != nil {
				return jobdb.ErrConfigurationFailed
			}
		}
	}
	raw, err := json.Marshal(s)
	if err != nil {
		return jobdb.ErrConfigurationFailed
	}
	if len(raw) > l.MaxSnapshotBytes {
		return jobdb.ErrConfigurationReadTooLarge
	}
	return nil
}
