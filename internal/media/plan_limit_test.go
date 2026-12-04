package media

import (
	"errors"
	"testing"
)

// An over-limit error is marked so Plan can fall back to the plain scenes, and it unwraps as a
// UserError for the handler's 422.
func TestOverLimitErrorIsMarked(t *testing.T) {
	var err error = &UserError{OverLimit: true, Msg: "over"}
	var ue *UserError
	if !errors.As(err, &ue) || !ue.OverLimit {
		t.Fatal("over-limit error not marked")
	}
}
