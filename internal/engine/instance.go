package engine

import "errors"

// ErrAlreadyRunning is returned by AcquireSingleInstance when another copy
// of the app keeps running.
var ErrAlreadyRunning = errors.New("RcloneManager is already running")
