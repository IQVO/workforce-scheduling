Feature: A roster is drafted in private, published all or nothing and amended in the open
  A site's roster covers a period of up to 42 days. The planner assigns associates to scheduled shifts in a draft and
  nobody hears of it. Publishing judges the whole roster again and either publishes it, announcing the publication and
  every assignment once, or refuses it whole and announces nothing. After that every assignment and every removal is
  announced on its own, and one inside the notice days of the site's work rules is flagged late.

  Background:
    Given the clock reads "2026-12-20T12:00:00Z"
    And site "WH1" defines the pattern "DAY" in "Europe/Lisbon" on weekdays from "06:00" to "14:00"
    And site "WH1" sets the work rules to a longest shift of 600 minutes
    And "A100" is registered as an employee of site "WH1"
    And "A200" is registered as an employee of site "WH1"
    And the "DAY" shift of "2026-12-28" is scheduled
    And the "DAY" shift of "2026-12-29" is scheduled
    And the roster of "WH1" from "2026-12-21" to "2027-01-17" is opened

  Scenario: A new roster is a draft and announces nothing
    Then the roster is DRAFT at version 1 with 0 assignments
    And no roster event was announced

  Scenario: A draft is private: assignments and removals announce nothing
    When "A100" is assigned to the "DAY" shift of "2026-12-28"
    And "A200" is assigned to the "DAY" shift of "2026-12-28"
    And "A200" is taken off the "DAY" shift of "2026-12-28"
    Then the roster is DRAFT at version 4 with 1 assignment
    And no roster event was announced

  Scenario: Publishing announces the publication and every assignment once, in order
    Given "A200" is assigned to the "DAY" shift of "2026-12-29"
    And "A100" is assigned to the "DAY" shift of "2026-12-28"
    When the roster is published
    Then the answer is 200
    And the roster is PUBLISHED at version 4 with 2 assignments
    And the roster announcements are "SchedulePublished, AssociateScheduled, AssociateScheduled"
    And every roster announcement is at version 4 and none is late
    And the first roster announcement is about the roster "WH1/2026-12-21/2027-01-17"
    And the last roster announcement is about the roster "WH1/2026-12-21/2027-01-17" and the associate "A200"

  Scenario: A roster that breaks a rule when it is published is refused whole
    Given "A100" is assigned to the "DAY" shift of "2026-12-28"
    And "A200" is assigned to the "DAY" shift of "2026-12-29"
    And the "DAY" shift of "2026-12-28" is cancelled
    And the "DAY" shift of "2026-12-29" is cancelled
    When the roster is published
    Then the answer is 422 "schedule-not-publishable"
    And the problem lists 2 violations out of 2
    And the roster is DRAFT at version 3 with 2 assignments
    And no roster event was announced

  Scenario: A cancelled shift stays in the roster as history until the planner removes it
    Given "A100" is assigned to the "DAY" shift of "2026-12-28"
    And the roster is published
    When the "DAY" shift of "2026-12-28" is cancelled
    Then the roster counts 1 cancelled assignment
    And the roster is PUBLISHED at version 3 with 1 assignment
    When "A100" is taken off the "DAY" shift of "2026-12-28"
    Then the roster counts 0 cancelled assignments
    And the roster announcements are "SchedulePublished, AssociateScheduled, AssociateUnscheduled"

  Scenario: An associate cannot be on two overlapping shifts
    Given the one-off shift "EXTRA" of "2026-12-28" runs from "10:00" to "18:00" UTC
    And "A100" is assigned to the "DAY" shift of "2026-12-28"
    When "A100" is assigned to the "EXTRA" shift of "2026-12-28"
    Then the answer is 409 "associate-double-booked"
    And the roster is DRAFT at version 2 with 1 assignment

  Scenario: Less than the minimum rest between two shifts is refused
    Given the one-off shift "EARLY" of "2026-12-29" runs from "00:00" to "05:00" UTC
    And "A100" is assigned to the "DAY" shift of "2026-12-28"
    When "A100" is assigned to the "EARLY" shift of "2026-12-29"
    Then the answer is 422 "rest-rule-broken"

  Scenario: An associate with no profile cannot be assigned
    When "GHOST" is assigned to the "DAY" shift of "2026-12-28"
    Then the answer is 422 "no-work-profile"

  Scenario: An assignment to a published roster is announced on its own
    Given the "DAY" shift of "2027-01-12" is scheduled
    And the roster is published
    When "A100" is assigned to the "DAY" shift of "2027-01-12"
    Then the roster announcements are "SchedulePublished, AssociateScheduled"
    And the roster is PUBLISHED at version 3 with 1 assignment
    And the last roster announcement is at version 3 and not late

  Scenario: An assignment to a published roster inside the notice days is flagged late
    Given the roster is published
    When "A100" is assigned to the "DAY" shift of "2026-12-28"
    Then the last roster announcement is at version 3 and late
    And the roster counts 1 late change

  Scenario: An amendment inside the notice days is flagged late and counted
    Given "A100" is assigned to the "DAY" shift of "2026-12-28"
    And the roster is published
    And the clock reads "2026-12-22T12:00:00Z"
    When "A100" is taken off the "DAY" shift of "2026-12-28"
    Then the roster announcements are "SchedulePublished, AssociateScheduled, AssociateUnscheduled"
    And the last roster announcement is at version 4 and late
    And the roster counts 1 late change

  Scenario: Two rosters of a site never share a day
    When the roster of "WH1" from "2027-01-17" to "2027-01-20" is opened
    Then the answer is 409 "schedule-period-overlaps"
    When the roster of "WH2" from "2026-12-21" to "2027-01-17" is opened
    Then the answer is 201

  Scenario: A roster covers at most 42 days
    When the roster of "WH2" from "2026-12-21" to "2027-02-01" is opened
    Then the answer is 422 "invalid-period"

  Scenario: A published roster cannot be published again
    Given the roster is published
    When the roster is published
    Then the answer is 409 "schedule-already-published"

  Scenario: An associate cannot work more minutes in a week than the site allows
    Given site "WH1" sets the work rules to a longest shift of 600 minutes and a weekly cap of 900 minutes
    And "A100" is assigned to the "DAY" shift of "2026-12-28"
    When "A100" is assigned to the "DAY" shift of "2026-12-29"
    Then the answer is 422 "weekly-minutes-exceeded"
    And the roster is DRAFT at version 2 with 1 assignment

  Scenario: The intended path needs the qualification on the day of the shift
    Given "PICK" is granted to "A100" from "2026-12-29" with no end
    When "A100" is assigned to the "DAY" shift of "2026-12-28" for the path "PICK"
    Then the answer is 422 "qualification-missing"
    When "A100" is assigned to the "DAY" shift of "2026-12-29" for the path "PICK"
    Then the answer is 201
    And the roster is DRAFT at version 2 with 1 assignment

  Scenario: A replayed publication and a replayed assignment announce nothing more
    Given "A100" is assigned to the "DAY" shift of "2026-12-28"
    And the roster is published
    And the "DAY" shift of "2027-01-12" is scheduled
    When the assignment of "A200" to the "DAY" shift of "2027-01-12" is sent twice under one key
    Then the answer is 201
    And the roster announcements are "SchedulePublished, AssociateScheduled, AssociateScheduled"
    When the publication is sent twice under one key
    Then the answer is 409 "schedule-already-published"
    And the roster announcements are "SchedulePublished, AssociateScheduled, AssociateScheduled"
