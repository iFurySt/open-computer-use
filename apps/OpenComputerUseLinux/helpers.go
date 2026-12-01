package main

// minFloat keeps b when a is NaN, unlike the built-in min.
func minFloat(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}
