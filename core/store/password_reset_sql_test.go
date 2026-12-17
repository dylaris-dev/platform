package store

import (
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestPasswordResetStatements(t *testing.T) {
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherRegexp))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	st := NewPostgresStore(db)

	// Only the link that was guessed at, and its expiry stays: the cooldown
	// for the next link is measured against it.
	mock.ExpectExec(`^UPDATE users SET password_reset_token = NULL\s+WHERE id = \$1 AND password_reset_token = \$2$`).
		WithArgs("u1", hashAuthToken("tok")).WillReturnResult(sqlmock.NewResult(0, 1))
	if err := st.BurnPasswordResetToken("u1", "tok"); err != nil {
		t.Fatal(err)
	}

	// A reset takes a waiting address change with it, link included, and leaves
	// the link of a first verification alone.
	mock.ExpectExec(`(?s)pending_email = NULL.*email_verification_token = CASE WHEN pending_email IS NOT NULL THEN NULL ELSE email_verification_token END.*WHERE id = \$1`).
		WithArgs("u1", hashAuthToken("tok"), "hash").WillReturnResult(sqlmock.NewResult(0, 1))
	if ok, err := st.ResetPasswordWithToken("u1", "tok", "hash"); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

// The settings that only make sense together land together.
func TestSetSettingsByIsOneTransaction(t *testing.T) {
	pairs := []SettingPair{{"smtp.default.host", "new.test"}, {"smtp.default.from_name", "x"}}
	for _, fail := range []bool{false, true} {
		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherRegexp))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		mock.ExpectBegin()
		mock.ExpectExec(`INTO settings`).WillReturnResult(sqlmock.NewResult(0, 1))
		second := mock.ExpectExec(`INTO settings`)
		if fail {
			second.WillReturnError(errors.New("invalid byte sequence"))
			mock.ExpectRollback()
		} else {
			second.WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectCommit()
		}
		if err := NewPostgresStore(db).SetSettingsBy(pairs, "u1"); (err != nil) != fail {
			t.Fatalf("fail=%v: err %v", fail, err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
	}
}
