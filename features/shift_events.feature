Feature: The calendar announces what happens to a shift
  Every shift that is scheduled, changed or cancelled is announced to the other contexts exactly once, in
  the order it happened, and only when the change really committed: a replayed or refused request
  announces nothing.

  Background:
    Given the clock reads "2026-12-20T12:00:00Z"
    And site "WH1" defines the pattern "DAY" in "Europe/Lisbon" on weekdays from "06:00" to "14:00"

  Scenario: A scheduled shift announces itself once
    When a "DAY" shift is scheduled on "2026-12-21"
    Then the announcements are "ShiftScheduled"
    And the last announcement is about the shift at version 1

  Scenario: A rescheduled shift announces its new state
    Given a "DAY" shift is scheduled on "2026-12-21"
    When the shift is rescheduled to start "2026-12-21T07:00:00Z" and end "2026-12-21T15:00:00Z"
    Then the announcements are "ShiftScheduled, ShiftScheduled"
    And the last announcement is about the shift at version 2

  Scenario: A cancelled shift announces its cancellation
    Given a "DAY" shift is scheduled on "2026-12-21"
    When the shift is cancelled with reason "SITE_CLOSED"
    Then the announcements are "ShiftScheduled, ShiftCancelled"
    And the last announcement carries the reason "SITE_CLOSED"

  Scenario: A replayed request announces nothing more
    When the same "DAY" scheduling on "2026-12-21" is sent twice under one key
    Then both answers are 201 with the same body
    And exactly 1 event was announced

  Scenario: A refused request announces nothing
    Given a "DAY" shift is scheduled on "2026-12-21"
    When the shift is rescheduled to start "2026-12-22T07:00:00Z" and end "2026-12-22T15:00:00Z"
    Then the answer is 409 "shift-date-changed"
    And exactly 1 event was announced

  Scenario: A range announces every shift it creates and a refused range none
    Given site "WH1" defines the pattern "NIGHT" in "Europe/Lisbon" every day from "01:30" to "09:30"
    When "NIGHT" is scheduled from "2027-03-27" to "2027-03-29"
    Then the answer is 422 "invalid-window"
    And exactly 0 events were announced
    When "DAY" is scheduled from "2026-12-21" to "2026-12-23"
    Then exactly 3 events were announced
