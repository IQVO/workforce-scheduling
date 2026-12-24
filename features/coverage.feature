Feature: The coverage of the roster against the labour plan
  Warehouse-planning says how many heads each process path needs for a scheduled shift. The coverage sets those heads
  against the associates the PUBLISHED rosters put on the path. A draft is shown beside it and never counts. Whenever
  the gap changes it is announced once, a gap that closes is announced as a gap of zero, and a plan that names no
  scheduled shift is kept and listed but covers nothing.

  Background:
    Given the clock reads "2026-12-20T12:00:00Z"
    And site "WH1" defines the pattern "DAY" in "Europe/Lisbon" on weekdays from "06:00" to "14:00"
    And site "WH1" sets the work rules to a longest shift of 600 minutes
    And "A100" is registered as an employee of site "WH1"
    And "A200" is registered as an employee of site "WH1"
    And "PICK" is granted to "A100" from "2026-01-01" with no end
    And "PICK" is granted to "A200" from "2026-01-01" with no end
    And the "DAY" shift of "2026-12-28" is scheduled
    And the roster of "WH1" from "2026-12-21" to "2027-01-17" is opened

  Scenario: A plan with no roster is a full gap, announced once
    When a labour plan requires 2 heads of "PICK" on the "DAY" shift of "2026-12-28"
    Then the coverage of the "DAY" shift of "2026-12-28" for "PICK" requires 2, has 0 published and 0 in draft, and is short by 2
    And the coverage announcements are "gap 2"

  Scenario: A draft is shown and does not count
    Given a labour plan requires 2 heads of "PICK" on the "DAY" shift of "2026-12-28"
    When "A100" is assigned to the "DAY" shift of "2026-12-28" for the path "PICK"
    Then the coverage of the "DAY" shift of "2026-12-28" for "PICK" requires 2, has 0 published and 1 in draft, and is short by 2
    And the coverage announcements are "gap 2"

  Scenario: A published roster closes the gap and the closing is announced as a gap of zero
    Given a labour plan requires 2 heads of "PICK" on the "DAY" shift of "2026-12-28"
    And "A100" is assigned to the "DAY" shift of "2026-12-28" for the path "PICK"
    And "A200" is assigned to the "DAY" shift of "2026-12-28" for the path "PICK"
    When the roster is published
    Then the coverage of the "DAY" shift of "2026-12-28" for "PICK" requires 2, has 2 published and 0 in draft, and is short by 0
    And the coverage announcements are "gap 2, gap 0"
    And every coverage announcement is at a higher version than the one before

  Scenario: An amendment reopens the gap and a new plan changes what is required
    Given a labour plan requires 1 head of "PICK" on the "DAY" shift of "2026-12-28"
    And "A100" is assigned to the "DAY" shift of "2026-12-28" for the path "PICK"
    And the roster is published
    When "A100" is taken off the "DAY" shift of "2026-12-28"
    Then the coverage of the "DAY" shift of "2026-12-28" for "PICK" requires 1, has 0 published and 0 in draft, and is short by 1
    And the coverage announcements are "gap 1, gap 0, gap 1"
    When a labour plan of version 2 requires 3 heads of "PICK" on the "DAY" shift of "2026-12-28"
    Then the coverage announcements are "gap 1, gap 0, gap 1, gap 3"

  Scenario: A change that leaves the gap where it is announces nothing
    Given a labour plan requires 2 heads of "PICK" on the "DAY" shift of "2026-12-28"
    When a labour plan of version 2 requires 2 heads of "PICK" on the "DAY" shift of "2026-12-28"
    And "A100" is assigned to the "DAY" shift of "2026-12-28" for the path "PICK"
    Then the coverage announcements are "gap 2"

  Scenario: A plan that needs nobody, with nobody on the roster, announces nothing
    When a labour plan requires 0 heads of "PICK" on the "DAY" shift of "2026-12-28"
    Then the coverage of the "DAY" shift of "2026-12-28" for "PICK" requires 0, has 0 published and 0 in draft, and is short by 0
    And no coverage announcement was made

  Scenario: A redelivered plan and an older version change nothing
    Given a labour plan of version 2 requires 2 heads of "PICK" on the "DAY" shift of "2026-12-28"
    When the same labour plan is delivered again
    Then the plan outcome is "duplicate"
    When a labour plan of version 1 requires 5 heads of "PICK" on the "DAY" shift of "2026-12-28"
    Then the plan outcome is "stale"
    And the coverage of the "DAY" shift of "2026-12-28" for "PICK" requires 2, has 0 published and 0 in draft, and is short by 2
    And the coverage announcements are "gap 2"

  Scenario: A legacy plan is kept and unmatched
    When a legacy labour plan requires 4 heads of "PICK"
    Then 1 labour plan names no scheduled shift
    And no coverage announcement was made
