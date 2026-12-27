Feature: Flex offers fill a coverage gap with extra time and free a surplus with time off
  A planner offers extra heads (a VET) over an open gap of the coverage, or time off (a VTO) over a surplus. An associate
  who takes a head goes through the rules of the roster: a VET acceptance becomes an assignment of the published roster and
  a refusal leaves the offer as it was; a VTO acceptance takes the associate off the shift. The heads never exceed what was
  offered, one associate holds one head, and an offer ends, announced once, when its last head is taken or when the coverage
  no longer supports it.

  Background:
    Given the clock reads "2026-12-20T12:00:00Z"
    And site "WH1" defines the pattern "DAY" in "Europe/Lisbon" on weekdays from "06:00" to "14:00"
    And site "WH1" sets the work rules to a longest shift of 600 minutes
    And "A100" is registered as an employee of site "WH1"
    And "A200" is registered as an employee of site "WH1"
    And "A300" is registered as an employee of site "WH1"
    And "A400" is registered as an employee of site "WH1"
    And "PICK" is granted to "A100" from "2026-01-01" with no end
    And "PICK" is granted to "A200" from "2026-01-01" with no end
    And "PICK" is granted to "A300" from "2026-01-01" with no end
    And the "DAY" shift of "2026-12-28" is scheduled
    And the roster of "WH1" from "2026-12-21" to "2027-01-17" is opened

  Scenario: A VET fills a gap and fills itself with the last head
    Given a labour plan requires 3 heads of "PICK" on the "DAY" shift of "2026-12-28"
    And "A100" is assigned to the "DAY" shift of "2026-12-28" for the path "PICK"
    And the roster is published
    When a VET of 2 heads for "PICK" on the "DAY" shift of "2026-12-28" is opened
    Then the answer is 201
    And the flex offer is OPEN with 0 of 2 heads at version 1
    When "A200" accepts the flex offer
    Then the answer is 201
    And the flex offer is OPEN with 1 of 2 heads at version 2
    And the coverage of the "DAY" shift of "2026-12-28" for "PICK" requires 3, has 2 published and 0 in draft, and is short by 1
    When "A300" accepts the flex offer
    Then the flex offer is FILLED with 2 of 2 heads at version 4
    And the coverage of the "DAY" shift of "2026-12-28" for "PICK" requires 3, has 3 published and 0 in draft, and is short by 0
    And the flex offer announcements are "FlexOfferOpened, FlexOfferAccepted, FlexOfferAccepted, FlexOfferClosed"
    And the last flex offer announcement closes the offer with "FILLED" at version 4

  Scenario: A VTO frees a surplus by taking an associate off the shift
    Given a labour plan requires 1 head of "PICK" on the "DAY" shift of "2026-12-28"
    And "A100" is assigned to the "DAY" shift of "2026-12-28" for the path "PICK"
    And "A200" is assigned to the "DAY" shift of "2026-12-28" for the path "PICK"
    And the roster is published
    When a VTO of 1 head for "PICK" on the "DAY" shift of "2026-12-28" is opened
    Then the answer is 201
    When "A200" accepts the flex offer
    Then the flex offer is FILLED with 1 of 1 heads at version 3
    And the coverage of the "DAY" shift of "2026-12-28" for "PICK" requires 1, has 1 published and 0 in draft, and is short by 0
    And the roster announcements are "SchedulePublished, AssociateScheduled, AssociateScheduled, AssociateUnscheduled"

  Scenario: A refused acceptance leaves the offer unchanged
    Given a labour plan requires 3 heads of "PICK" on the "DAY" shift of "2026-12-28"
    And the roster is published
    And a VET of 2 heads for "PICK" on the "DAY" shift of "2026-12-28" is opened
    When "A400" accepts the flex offer
    Then the answer is 422 "qualification-missing"
    And the flex offer is OPEN with 0 of 2 heads at version 1
    When "NOBODY" accepts the flex offer
    Then the answer is 422 "no-work-profile"
    And the flex offer is OPEN with 0 of 2 heads at version 1
    And the flex offer announcements are "FlexOfferOpened"

  Scenario: Time off blocks an acceptance
    Given a labour plan requires 3 heads of "PICK" on the "DAY" shift of "2026-12-28"
    And the roster is published
    And a VET of 2 heads for "PICK" on the "DAY" shift of "2026-12-28" is opened
    And "A200" asks for time off from "2026-12-28" to "2026-12-28" in "Europe/Lisbon" for "ANNUAL_LEAVE"
    And the time off request is approved
    When "A200" accepts the flex offer
    Then the answer is 422 "assignment-inside-time-off"
    And the flex offer is OPEN with 0 of 2 heads at version 1
    When "A300" accepts the flex offer
    Then the answer is 201

  Scenario: Two associates race for the last head: one wins
    Given a labour plan requires 2 heads of "PICK" on the "DAY" shift of "2026-12-28"
    And the roster is published
    And a VET of 1 head for "PICK" on the "DAY" shift of "2026-12-28" is opened
    When "A200" accepts the flex offer
    And "A300" accepts the flex offer
    Then the answer is 409 "flex-offer-not-open"
    And the flex offer is FILLED with 1 of 1 heads at version 3
    And "A300" is not on the "DAY" shift of "2026-12-28"

  Scenario: The same associate asking twice holds one head
    Given a labour plan requires 3 heads of "PICK" on the "DAY" shift of "2026-12-28"
    And the roster is published
    And a VET of 2 heads for "PICK" on the "DAY" shift of "2026-12-28" is opened
    When "A200" accepts the flex offer
    And "A200" accepts the flex offer
    Then the answer is 200
    And the flex offer is OPEN with 1 of 2 heads at version 2
    And the flex offer announcements are "FlexOfferOpened, FlexOfferAccepted"

  Scenario: A VTO acceptance by an associate who is not scheduled there is a conflict
    Given a labour plan requires 1 head of "PICK" on the "DAY" shift of "2026-12-28"
    And "A100" is assigned to the "DAY" shift of "2026-12-28" for the path "PICK"
    And "A200" is assigned to the "DAY" shift of "2026-12-28" for the path "PICK"
    And the roster is published
    And a VTO of 1 head for "PICK" on the "DAY" shift of "2026-12-28" is opened
    When "A300" accepts the flex offer
    Then the answer is 409 "associate-not-scheduled"
    And the flex offer is OPEN with 0 of 1 heads at version 1

  Scenario: A closed offer refuses
    Given a labour plan requires 3 heads of "PICK" on the "DAY" shift of "2026-12-28"
    And the roster is published
    And a VET of 2 heads for "PICK" on the "DAY" shift of "2026-12-28" is opened
    When the flex offer is withdrawn
    Then the flex offer is CLOSED with 0 of 2 heads at version 2
    And the last flex offer announcement closes the offer with "WITHDRAWN" at version 2
    When "A200" accepts the flex offer
    Then the answer is 409 "flex-offer-not-open"
    When the flex offer is withdrawn
    Then the answer is 409 "flex-offer-not-open"
    And the flex offer announcements are "FlexOfferOpened, FlexOfferClosed"

  Scenario: The coverage closes an offer that no longer stands, in the same unit of work
    Given a labour plan requires 3 heads of "PICK" on the "DAY" shift of "2026-12-28"
    And the roster is published
    And a VET of 2 heads for "PICK" on the "DAY" shift of "2026-12-28" is opened
    When a labour plan of version 2 requires 0 heads of "PICK" on the "DAY" shift of "2026-12-28"
    Then the flex offer is CLOSED with 0 of 2 heads at version 2
    And the last flex offer announcement closes the offer with "GAP_CLOSED" at version 2

  Scenario: A cancelled shift closes its offers
    Given a labour plan requires 3 heads of "PICK" on the "DAY" shift of "2026-12-28"
    And the roster is published
    And a VET of 2 heads for "PICK" on the "DAY" shift of "2026-12-28" is opened
    When the "DAY" shift of "2026-12-28" is cancelled
    Then the flex offer is CLOSED with 0 of 2 heads at version 2
    And the last flex offer announcement closes the offer with "SHIFT_CANCELLED" at version 2

  Scenario: An offer needs the gap or the surplus it is about and no more heads than it
    Given a labour plan requires 3 heads of "PICK" on the "DAY" shift of "2026-12-28"
    And "A100" is assigned to the "DAY" shift of "2026-12-28" for the path "PICK"
    And the roster is published
    When a VET of 3 heads for "PICK" on the "DAY" shift of "2026-12-28" is opened
    Then the answer is 409 "flex-heads-above-coverage"
    When a VTO of 1 head for "PICK" on the "DAY" shift of "2026-12-28" is opened
    Then the answer is 409 "no-coverage-surplus"
    When a VET of 2 heads for "PICK" on the "DAY" shift of "2026-12-28" is opened
    Then the answer is 201
    And no flex offer announcement besides "FlexOfferOpened" was made

  Scenario: A reschedule that leaves the window past the new start closes the offer
    Given a labour plan requires 3 heads of "PICK" on the "DAY" shift of "2026-12-28"
    And the roster is published
    And a VET of 2 heads for "PICK" on the "DAY" shift of "2026-12-28" is opened until the shift starts
    When the "DAY" shift of "2026-12-28" is rescheduled to start "2026-12-28T04:00:00Z" and end "2026-12-28T12:00:00Z"
    Then the flex offer is CLOSED with 0 of 2 heads at version 2
    And the last flex offer announcement closes the offer with "SHIFT_RESCHEDULED" at version 2
    When "A200" accepts the flex offer
    Then the answer is 409 "flex-offer-not-open"

  Scenario: A reschedule that keeps the bound leaves the offer open
    Given a labour plan requires 3 heads of "PICK" on the "DAY" shift of "2026-12-28"
    And the roster is published
    And a VET of 2 heads for "PICK" on the "DAY" shift of "2026-12-28" is opened until the shift starts
    When the "DAY" shift of "2026-12-28" is rescheduled to start "2026-12-28T07:00:00Z" and end "2026-12-28T13:00:00Z"
    Then the flex offer is OPEN with 0 of 2 heads at version 1
    And the flex offer announcements are "FlexOfferOpened"

  Scenario: An offer whose window is over says it is expired and stays open
    Given a labour plan requires 3 heads of "PICK" on the "DAY" shift of "2026-12-28"
    And the roster is published
    And a VET of 2 heads for "PICK" on the "DAY" shift of "2026-12-28" is opened
    Then the flex offer is not expired
    When the clock reads "2026-12-21T12:00:00Z"
    Then the flex offer is expired
    And the flex offer is OPEN with 0 of 2 heads at version 1
    When "A200" accepts the flex offer
    Then the answer is 409 "flex-offer-outside-window"
