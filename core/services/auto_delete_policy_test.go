package services

import (
	"context"
	"errors"
	"testing"

	"dylaris-core/store"
)

// policyFaultStore has auto-delete on with 365 days, and fails one read.
type policyFaultStore struct {
	payingFakeStore
	failKey string
}

func (f *policyFaultStore) GetSetting(k string) (string, error) {
	if k == f.failKey {
		return "", errors.New("db timeout")
	}
	return map[string]string{
		"auth.inactive_delete_enabled":     "true",
		"auth.inactive_days_before_delete": "365",
	}[k], nil
}

// A read that failed is not the default: 90 days instead of the stored 365
// scheduled accounts for deletion that the operator's policy keeps.
func TestAutoDeleteSkipsTheSweepOnAnUnreadablePolicy(t *testing.T) {
	for _, tc := range []struct {
		failKey string
		marked  int
	}{
		{"", 1},
		{"auth.inactive_days_before_delete", 0},
		{"auth.deletion_mode", 0},
	} {
		st := &policyFaultStore{failKey: tc.failKey}
		st.candidates = []store.InactiveCandidate{{ID: "u1"}}
		(&AutoDeleteService{store: st}).runOnce(context.Background())
		if len(st.marked) != tc.marked {
			t.Errorf("failed read %q: marked %v, want %d", tc.failKey, st.marked, tc.marked)
		}
	}
}
