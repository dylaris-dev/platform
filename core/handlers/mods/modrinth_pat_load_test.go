package mods

import (
	"errors"
	"testing"

	"dylaris-core/models"
	"dylaris-core/services"
	"dylaris-core/store"
)

type patLoadStore struct {
	store.Store
	row *models.ModrinthPAT
	err error
}

func (s *patLoadStore) GetModrinthPAT(string) (*models.ModrinthPAT, error) { return s.row, s.err }

// Only a missing or undecryptable token is "no usable token"; a failed read
// says nothing about it.
func TestLoadPATTellsAMissingTokenFromAFailedRead(t *testing.T) {
	for _, tc := range []struct {
		name string
		st   *patLoadStore
		none bool
	}{
		{"no row", &patLoadStore{}, true},
		{"not decryptable", &patLoadStore{row: &models.ModrinthPAT{Ciphertext: "garbage"}}, true},
		{"database fault", &patLoadStore{err: errors.New("connection reset")}, false},
	} {
		_, _, err := NewModrinthPATHandler(Deps{Store: tc.st}, "test-cluster-secret-0123456789").LoadPAT("u")
		if err == nil || errors.Is(err, services.ErrNoUsablePAT) != tc.none {
			t.Errorf("%s: err = %v, want ErrNoUsablePAT = %v", tc.name, err, tc.none)
		}
	}
}
