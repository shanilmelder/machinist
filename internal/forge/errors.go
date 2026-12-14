package forge

import "errors"

// Class is how a failed call to a code host should be treated. A host decides
// it from its own error, and the Router keeps it with the error, so code that
// handles failures never needs to know which host failed.
type Class struct {
	// RateLimit means the host asked Machinist to slow down.
	RateLimit bool
	// Transient means the call may succeed if tried again later: a timeout,
	// a rate limit, an authentication hiccup, a server error or a network
	// failure.
	Transient bool
	// Permanent means the host refused the request for good, such as a 4xx
	// other than a rate limit, timeout or authentication failure. Trying it
	// again will not help.
	Permanent bool
	// NotFound means the host said the thing does not exist.
	NotFound bool
}

// Failure is a host's error with the Class its host gave it. Its text and
// what it unwraps to are the host's error's own.
type Failure struct {
	Err   error
	Class Class
}

func (f *Failure) Error() string { return f.Err.Error() }
func (f *Failure) Unwrap() error { return f.Err }

// TransientError marks a temporary failure from Merge or UpdateBranch, so the
// pull request watcher waits and retries instead of leaving the pull request
// for a person.
type TransientError struct{ Err error }

func (e *TransientError) Error() string { return e.Err.Error() }
func (e *TransientError) Unwrap() error { return e.Err }

func classOf(err error) (Class, bool) {
	var failure *Failure
	if errors.As(err, &failure) {
		return failure.Class, true
	}
	return Class{}, false
}

// IsRateLimit reports whether a host asked Machinist to slow down.
func IsRateLimit(err error) bool {
	class, _ := classOf(err)
	return class.RateLimit
}

// IsTransient reports whether err may succeed if tried again later.
func IsTransient(err error) bool {
	class, _ := classOf(err)
	return class.Transient
}

// IsPermanent reports whether a host refused for good.
func IsPermanent(err error) bool {
	class, _ := classOf(err)
	return class.Permanent
}

// IsNotFound reports whether a host said the thing does not exist.
func IsNotFound(err error) bool {
	class, _ := classOf(err)
	return class.NotFound
}
