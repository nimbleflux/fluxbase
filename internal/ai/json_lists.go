package ai

// orEmpty returns s, or an empty non-nil slice. JSON marshals a nil slice as
// null, and the API's list contract is that empty listings are arrays (the
// same contract internal/api already honors); every handler that puts a
// storage-returned slice into a response wraps it with this.
func orEmpty[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}
