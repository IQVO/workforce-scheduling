//go:build race

package usecases_test

// oracleSequences is how many random states the differential oracle builds by default: the race detector makes each one an
// order of magnitude slower.
const oracleSequences = 300
