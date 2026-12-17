package services

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"dylaris-core/models"
	"dylaris-core/store"
)

type patErrLoader struct{ err error }

func (p patErrLoader) LoadPAT(string) (string, string, error) { return "", "", p.err }

type dayOldMemberStore struct {
	store.Store
	stored *models.ModrinthMembership
}

func (*dayOldMemberStore) GetModrinthMembership(user, project string) (*models.ModrinthMembership, error) {
	at := time.Now().Add(-25 * time.Hour)
	return &models.ModrinthMembership{UserID: user, ProjectID: project, State: MembershipMember, CheckedAt: at, ConfirmedAt: &at}, nil
}
func (s *dayOldMemberStore) UpsertModrinthMembership(m *models.ModrinthMembership) error {
	s.stored = m
	return nil
}

// The daily watch check asks a day after the last confirmation, when a lapsed
// token reads as lost access and the watch is deleted. A database fault while
// reading the token is not a lapsed token.
func TestAnUnreadablePATIsNotAMissingOne(t *testing.T) {
	st := &dayOldMemberStore{}
	if m := MembershipFor(context.Background(), st, patErrLoader{errors.New("connection reset")}, "u", "p"); m != nil || st.stored != nil {
		t.Errorf("database fault: membership %+v, stored %+v, want neither", m, st.stored)
	}
	if m := MembershipFor(context.Background(), st, patErrLoader{fmt.Errorf("wrapped: %w", ErrNoUsablePAT)}, "u", "p"); m == nil || m.State != MembershipLapsed {
		t.Errorf("no token: membership %+v, want %s", m, MembershipLapsed)
	}
}
