package shared

import "errors"

// ErrConcurrentUpdate is returned by a repository when a save is based on a version that is no longer
// the stored one, or inserts a key that already exists where the caller cannot tell the two apart:
// another writer got there first. The calendar and the work profile both return this one value, so
// one row of the HTTP error table and one replay class cover every aggregate.
var ErrConcurrentUpdate = errors.New("the record was changed by another request")
