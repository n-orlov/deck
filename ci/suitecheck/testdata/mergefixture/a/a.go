// Package a is the mergefixture's first product package (task 004, R473).
// Its one function has two statement blocks so a shard that exercises it
// covers real, countable statements -- the coverage union has something to
// merge, unlike the statement-free covfixture/selectfixture packages.
package a

// Double returns twice x, or 0 for a negative input.
func Double(x int) int {
	if x < 0 {
		return 0
	}
	return x * 2
}
