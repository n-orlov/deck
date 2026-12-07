// Package b is the mergefixture's second product package (task 004, R473),
// complementary to a: a shard running ./b/ covers b, and the union of the
// two shards covers both.
package b

// Triple returns three times x, or 0 for a negative input.
func Triple(x int) int {
	if x < 0 {
		return 0
	}
	return x * 3
}
