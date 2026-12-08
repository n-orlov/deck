// Covered gives the selectfixture's unit package one non-test statement
// (cure-01-03, R472): the workload-child scrub tests run BOTH passes with
// default package discovery, and ci/suite.sh's cross-pass merge exits
// non-zero when the merged profile has no blocks at all. One covered
// statement keeps a whole-suite fixture run green without changing any
// single-pass shard's artifact set (a skipped pass still writes nothing
// of its own, and the gates still read the controller-side union, R473).
package unit

// Covered is exercised by TestFixtureRecordsSeededDeckEnvironment.
func Covered() int { return 42 }
