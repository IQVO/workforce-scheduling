package architecture

import "testing"

// The detectors bite: each fixture holds exactly one of the things the sensors refuse, and the ones that look alike pass.
func TestTheKPIDetectorsBite(t *testing.T) {
	sqlHits := map[string]int{
		"CREATE TABLE t (associate_score int);":            1,
		"CREATE TABLE t (rank int);":                       1,
		"-- no ranking of anyone\nCREATE TABLE t (n int);": 0,
		"CREATE TABLE operating_hours (n int);":            0,
		"CREATE TABLE t (employeeRating int);":             1,
		"CREATE TABLE t (productivity numeric);":           1,
	}
	for src, want := range sqlHits {
		if got := len(kpiBannedInSQL(src)); got != want {
			t.Errorf("kpiBannedInSQL(%q) = %d, want %d", src, got, want)
		}
	}
	for src, want := range map[string]int{
		"package x\nvar PerformanceScore = 1":         2,
		"package x\nfunc rankAssociates() {}":         1,
		"package x\n// ranking is banned\nvar ok = 1": 0,
		"package x\nvar q = \"SELECT rating FROM t\"": 1,
		"package x\nvar operating = 1":                0,
	} {
		got, err := kpiBannedInGo("x.go", src)
		if err != nil || len(got) != want {
			t.Errorf("kpiBannedInGo(%q) = %v, %v; want %d", src, got, err, want)
		}
	}
	for src, want := range map[string]int{
		"paths:\n  /reports/ranking: {}\n": 1,
		"components:\n  schemas:\n    A:\n      properties:\n        productivity_index: {}\n": 1,
		"info:\n  description: nobody is ranked or scored\n":                                   0,
	} {
		got, err := kpiBannedInSpec([]byte(src))
		if err != nil || len(got) != want {
			t.Errorf("kpiBannedInSpec(%q) = %v, %v; want %d", src, got, err, want)
		}
	}
	for src, want := range map[string]int{
		"CREATE TABLE t (associate_ref text);": 0, "CREATE TABLE t (associate_id text);": 1, "CREATE TABLE t (employee text);": 1,
		"-- the associate\nCREATE TABLE t (n int);": 0,
	} {
		if got := len(kpiAssociateInSQL(src)); got != want {
			t.Errorf("kpiAssociateInSQL(%q) = %d, want %d", src, got, want)
		}
	}
}
