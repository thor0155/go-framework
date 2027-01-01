package slicetool

// Map returns fn of each element, in order. The result is never nil: a nil
// input gives an empty slice, which JSON encodes as [], not null.
func Map[T, R any](input []T, fn func(T) R) []R {
	result := make([]R, 0, len(input))
	for _, v := range input {
		result = append(result, fn(v))
	}

	return result
}
