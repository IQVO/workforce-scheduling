Feature: Approved time off keeps an associate off the roster and is announced once
  An associate asks for time off for a window, a planner approves, declines or cancels the request, and only an approval is
  announced. An approved window blocks the roster: an assignment inside it is refused, and so is a publication that holds
  one. Approving a request over assignments of a published roster is refused whole, naming the assignments, until the
  planner takes them off.

  Background:
    Given the clock reads "2026-12-20T12:00:00Z"
    And site "WH1" defines the pattern "DAY" in "Europe/Lisbon" on weekdays from "06:00" to "14:00"
    And site "WH1" sets the work rules to a longest shift of 600 minutes
    And "A100" is registered as an employee of site "WH1"
    And "A200" is registered as an employee of site "WH1"
    And the "DAY" shift of "2026-12-28" is scheduled
    And the "DAY" shift of "2026-12-29" is scheduled
    And the roster of "WH1" from "2026-12-21" to "2027-01-17" is opened

  Scenario: A request is made, blocks nobody and announces nothing
    When "A100" asks for time off from "2026-12-28" to "2026-12-28" in "Europe/Lisbon" for "ANNUAL_LEAVE"
    Then the answer is 201
    And the time off request is REQUESTED at version 1 from "2026-12-28T00:00:00Z" to "2026-12-29T00:00:00Z"
    And no time off event was announced
    When "A100" is assigned to the "DAY" shift of "2026-12-28"
    Then the answer is 201

  Scenario: An approval is announced once, with the window in UTC and the reason code only
    Given "A100" asks for time off from "2026-12-28" to "2026-12-30" in "Europe/Lisbon" for "FAMILY"
    When the time off request is approved
    Then the answer is 200
    And the time off request is APPROVED at version 2 from "2026-12-28T00:00:00Z" to "2026-12-31T00:00:00Z"
    And the time off announcements are "TimeOffApproved"
    And the last time off announcement is about "WH1/A100" from "2026-12-28T00:00:00Z" to "2026-12-31T00:00:00Z" for "FAMILY" at version 2

  Scenario: A decline and a cancellation announce nothing, and only the legal transitions exist
    Given "A100" asks for time off from "2026-12-28" to "2026-12-28" in "Europe/Lisbon" for "STUDY"
    When the time off request is declined
    Then the time off request is DECLINED at version 2 from "2026-12-28T00:00:00Z" to "2026-12-29T00:00:00Z"
    When the time off request is approved
    Then the answer is 409 "illegal-time-off-transition"
    When the time off request is cancelled
    Then the answer is 409 "illegal-time-off-transition"
    And no time off event was announced

  Scenario: An approved request can be cancelled, and the window is free again
    Given "A100" asks for time off from "2026-12-28" to "2026-12-28" in "Europe/Lisbon" for "ANNUAL_LEAVE"
    And the time off request is approved
    When "A100" is assigned to the "DAY" shift of "2026-12-28"
    Then the answer is 422 "assignment-inside-time-off"
    When the time off request is cancelled
    Then the time off request is CANCELLED at version 3 from "2026-12-28T00:00:00Z" to "2026-12-29T00:00:00Z"
    And the time off announcements are "TimeOffApproved"
    When "A100" is assigned to the "DAY" shift of "2026-12-28"
    Then the answer is 201

  Scenario: Approved time off blocks the associate in the window and nobody else
    Given "A100" asks for time off from "2026-12-28" to "2026-12-28" in "Europe/Lisbon" for "ANNUAL_LEAVE"
    And the time off request is approved
    When "A200" is assigned to the "DAY" shift of "2026-12-28"
    Then the answer is 201
    When "A100" is assigned to the "DAY" shift of "2026-12-29"
    Then the answer is 201

  Scenario: A roster that holds an assignment inside approved time off is not published
    Given "A100" is assigned to the "DAY" shift of "2026-12-28"
    And "A100" asks for time off from "2026-12-28" to "2026-12-28" in "Europe/Lisbon" for "PERSONAL"
    And the time off request is approved
    When the roster is published
    Then the answer is 422 "schedule-not-publishable"
    And the problem lists 1 violation out of 1
    And no roster event was announced

  Scenario: An approval over a published assignment is refused whole until the planner takes it off
    Given "A100" is assigned to the "DAY" shift of "2026-12-28"
    And the roster is published
    And "A100" asks for time off from "2026-12-27" to "2026-12-28" in "Europe/Lisbon" for "ANNUAL_LEAVE"
    When the time off request is approved
    Then the answer is 409 "time-off-overlaps-schedule"
    And the problem names 1 assignment out of 1
    And the time off request is REQUESTED at version 1 from "2026-12-27T00:00:00Z" to "2026-12-29T00:00:00Z"
    And no time off event was announced
    When "A100" is taken off the "DAY" shift of "2026-12-28"
    And the time off request is approved
    Then the answer is 200
    And the time off announcements are "TimeOffApproved"

  Scenario: A day that is not 24 hours long is written in the zone of the site
    Given "A100" asks for time off from "2027-03-28" to "2027-03-28" in "Europe/Lisbon" for "PERSONAL"
    Then the time off request is REQUESTED at version 1 from "2027-03-28T00:00:00Z" to "2027-03-28T23:00:00Z"

  Scenario: A reason that is not a code and a window that is too long are refused
    When "A100" asks for time off from "2026-12-28" to "2026-12-28" in "Europe/Lisbon" for "doctor said so"
    Then the answer is 422 "invalid-time-off-reason"
    When "A100" asks for time off from "2026-01-01" to "2027-01-02" in "Europe/Lisbon" for "ANNUAL_LEAVE"
    Then the answer is 422 "invalid-time-off-window"
    And no time off event was announced

  Scenario: The requests of an associate are listed in order and by state
    Given "A100" asks for time off from "2026-12-28" to "2026-12-28" in "Europe/Lisbon" for "ANNUAL_LEAVE"
    And the time off request is approved
    And "A100" asks for time off from "2027-01-04" to "2027-01-04" in "Europe/Lisbon" for "STUDY"
    And "A200" asks for time off from "2027-01-05" to "2027-01-05" in "Europe/Lisbon" for "FAMILY"
    Then listing the time off of "A100" answers 2 requests
    And listing the approved time off answers 1 request
    And listing the time off of "A200" in the span from "2027-01-05T00:00:00Z" to "2027-01-06T00:00:00Z" answers 1 request
    And listing the time off of "A200" in the span from "2027-01-06T00:00:00Z" to "2027-01-07T00:00:00Z" answers 0 requests
