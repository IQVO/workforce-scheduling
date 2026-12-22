package views

// QualificationView is one qualification of a profile. ValidFrom and ValidUntil are YYYY-MM-DD,
// inclusive; ValidUntil is empty when the qualification does not expire.
type QualificationView struct {
	Name       string
	ValidFrom  string
	ValidUntil string
}

// WorkProfileView is the work profile of one associate. EngagementEndsOn is YYYY-MM-DD and empty
// unless the associate is an agency worker; Qualifications holds every qualification, expired ones
// included, sorted by name, and is never nil; the two instants are RFC 3339 in UTC.
type WorkProfileView struct {
	AssociateId             string
	HomeSite                string
	Employment              string
	ContractedWeeklyMinutes int
	EngagementEndsOn        string
	Qualifications          []QualificationView
	Version                 int64
	RegisteredAt            string
	UpdatedAt               string
}

// WorkProfilePage is one page of a profile listing; NextCursor is empty on the last page.
type WorkProfilePage struct {
	Items      []WorkProfileView
	NextCursor string
}
