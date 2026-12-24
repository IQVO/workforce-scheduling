package mcp_test

import "github.com/claudioed/workforce-scheduling/internal/application/usecases"

func grantPick() usecases.GrantQualificationCmd {
	return usecases.GrantQualificationCmd{AssociateId: "EMP-1042", Qualification: "PICK", ValidFrom: "2026-01-01"}
}
