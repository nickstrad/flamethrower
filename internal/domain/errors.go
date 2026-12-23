package domain

import "errors"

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

// Kind returns the name of the first error kind err wraps, or "infrastructure".
func Kind(err error) string {
	switch {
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
