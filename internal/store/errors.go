package store

import "errors"

var ErrNotFound = errors.New("not found")

var ErrTerminal = errors.New("job already finished")
var ErrAlreadyCancelled = errors.New("job already cancelled")
