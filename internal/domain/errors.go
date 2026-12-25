package domain

import (
	"errors"
	"fmt"
)

// The five error kinds every layer keeps distinct (CODING-APPROACH.md section 4). Adapters
// wrap their own errors with one of these so callers test with errors.Is, and the HTTP
// layer maps them to 400, 409, 404, 429/503 and 502/504.
var (
	ErrValidation     = errors.New("validation")
	ErrConflict       = errors.New("conflict")
	ErrNotFound       = errors.New("not found")
	ErrOverload       = errors.New("overload")
	ErrInfrastructure = errors.New("infrastructure")
)

// ErrAuth is the sixth wire kind (PLAN.md D31): a missing or wrong token, HTTP 401. It
// wraps ErrValidation on purpose: a caller written before D31 that gives up on a
// validation error (a request that will never be accepted as sent) still gives up on a
// bad token instead of retrying it as an outage. Test for ErrAuth first; Kind does.
var ErrAuth = fmt.Errorf("auth (%w)", ErrValidation)

// Kind returns the name of the first error kind err wraps, or "infrastructure".
func Kind(err error) string {
	switch {
	case errors.Is(err, ErrAuth):
		return "auth"
	case errors.Is(err, ErrValidation):
		return "validation"
	case errors.Is(err, ErrConflict):
		return "conflict"
	case errors.Is(err, ErrNotFound):
		return "not_found"
	case errors.Is(err, ErrOverload):
		return "overload"
	}
	return "infrastructure"
}
