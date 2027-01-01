package servingauth

import (
	"errors"
	"fmt"

	"github.com/robertherbaugh/kudurru/internal/auth/users"
	"github.com/robertherbaugh/kudurru/internal/store/sqlite"
)

// errDisabledAccount is the ErrCredentials of a correct password on a disabled
// account. Callers answer it like every other ErrCredentials; only the log
// tells it apart, through users.ErrDisabled.
var errDisabledAccount = fmt.Errorf("%w: %w", ErrCredentials, users.ErrDisabled)

// passwordRefusal is issued only before authenticateInCommand stages any
// credential or factor effects. It carries no successful authentication proof.
type passwordRefusal struct {
	tx    *sqlite.CommandTx
	cause error // matches ErrCredentials
}

func (*passwordRefusal) Error() string   { return ErrCredentials.Error() }
func (e *passwordRefusal) Unwrap() error { return e.cause }

func refusePassword(tx *sqlite.CommandTx, err error) error {
	if errors.Is(err, ErrCredentials) {
		return &passwordRefusal{tx: tx, cause: err}
	}
	return err
}

// IsReadOnlyPasswordRefusal recognizes only this command's package-issued
// pre-mutation refusal. An arbitrary credential error, later final check or
// enrollment failure must still roll back the whole command. This permits a
// dedicated login command to commit only its attempted-password counters.
func IsReadOnlyPasswordRefusal(err error, tx *sqlite.CommandTx) bool {
	var refusal *passwordRefusal
	return tx != nil && errors.As(err, &refusal) && refusal.tx == tx
}
