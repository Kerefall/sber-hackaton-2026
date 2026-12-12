package storage

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/pulse/career-assistant/internal/domain"
)

func TestMapErrHidesDatabaseDetails(t *testing.T) {
	cases := []struct {
		pg   *pgconn.PgError
		kind error
		want string
	}{
		{&pgconn.PgError{Code: "23505", ConstraintName: "users_email_key", Detail: "Key (email)=(a@b.c) already exists."}, domain.ErrConflict, "email уже существует"},
		{&pgconn.PgError{Code: "23503", ConstraintName: "trajectories_user_id_fkey", Message: `insert or update on table "trajectories" violates foreign key`}, domain.ErrValidation, "несуществующий"},
		{&pgconn.PgError{Code: "22P02", Message: `invalid input syntax for type uuid: "x"`}, domain.ErrValidation, "некорректный"},
	}
	for _, c := range cases {
		err := mapErr(fmt.Errorf("insert: %w", c.pg))
		if !errors.Is(err, c.kind) {
			t.Errorf("%s: kind lost: %v", c.pg.Code, err)
		}
		var pg *pgconn.PgError
		if !errors.As(err, &pg) {
			t.Errorf("%s: cause lost", c.pg.Code)
		}
		msg := err.Error()
		if !strings.Contains(msg, c.want) {
			t.Errorf("%s: %q", c.pg.Code, msg)
		}
		for _, leak := range []string{"Key (", "table", "uuid", "fkey", "users_"} {
			if strings.Contains(msg, leak) {
				t.Errorf("%s: leaks %q: %s", c.pg.Code, leak, msg)
			}
		}
	}
}
