Feature: The shift calendar keeps its promises
  The calendar of a site is made of shift patterns and the dated shifts scheduled from them. A shift
  belongs to one local day for good, a cancelled shift stays cancelled, a pattern is defined once and
  a range of dates is scheduled whole or not at all.

  Background:
    Given the clock reads "2026-12-20T12:00:00Z"
    And site "WH1" defines the pattern "DAY" in "Europe/Lisbon" on weekdays from "06:00" to "14:00"

  Scenario: A scheduled shift never changes day
    Given a "DAY" shift is scheduled on "2026-12-21"
    When the shift is rescheduled to start "2026-12-22T07:00:00Z" and end "2026-12-22T15:00:00Z"
    Then the answer is 409 "shift-date-changed"
    And the shift still starts "2026-12-21T06:00:00Z"
    When the shift is rescheduled to start "2026-12-21T07:00:00Z" and end "2026-12-21T15:00:00Z"
    Then the answer is 200
    And the shift starts "2026-12-21T07:00:00Z"

  Scenario: A cancelled shift cannot be rescheduled
    Given a "DAY" shift is scheduled on "2026-12-21"
    When the shift is cancelled with reason "SITE_CLOSED"
    Then the answer is 200
    When the shift is rescheduled to start "2026-12-21T07:00:00Z" and end "2026-12-21T15:00:00Z"
    Then the answer is 409 "shift-cancelled"

  Scenario: A cancelled shift keeps its natural key
    Given a "DAY" shift is scheduled on "2026-12-21"
    And the shift is cancelled with reason "SITE_CLOSED"
    When a "DAY" shift is scheduled on "2026-12-21"
    Then the answer is 409 "shift-already-scheduled"

  Scenario: Defining the same pattern twice is a conflict
    When site "WH1" defines the pattern "DAY" in "Europe/Lisbon" on weekdays from "05:00" to "13:00"
    Then the answer is 409 "pattern-already-defined"
    And the pattern "DAY" still starts at "06:00"

  Scenario: A range is scheduled all or nothing
    Given site "WH1" defines the pattern "NIGHT" in "Europe/Lisbon" every day from "01:30" to "09:30"
    When "NIGHT" is scheduled from "2027-03-27" to "2027-03-29"
    Then the answer is 422 "invalid-window"
    And site "WH1" has 0 scheduled shifts

  Scenario: A range skips the dates that already have a shift
    Given a "DAY" shift is scheduled on "2026-12-22"
    When "DAY" is scheduled from "2026-12-21" to "2026-12-23"
    Then the answer is 201
    And 2 shifts were created and 1 date skipped
    And site "WH1" has 3 scheduled shifts

  Scenario: A retried request under the same key is answered once and replayed
    When the same "DAY" scheduling on "2026-12-21" is sent twice under one key
    Then both answers are 201 with the same body
    And the second answer is marked as a replay
    And site "WH1" has 1 scheduled shifts

  Scenario: The same key with another request is refused
    Given the "DAY" scheduling on "2026-12-21" was sent under key "K1"
    When the "DAY" scheduling on "2026-12-22" is sent under key "K1"
    Then the answer is 409 "idempotency-key-reused"
