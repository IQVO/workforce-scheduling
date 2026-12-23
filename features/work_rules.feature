Feature: A site's work rules narrow the shift calendar and are announced
  Each site has at most one work rule policy: the longest shift, the shortest rest, the most minutes in a
  week, the most days in a row and the notice to publish a schedule. The longest shift narrows what the
  calendar accepts, never widens it, and never reaches back to a shift that is already scheduled. Every
  definition and every change is announced once, in order; a refused, an unchanged or a replayed request
  announces nothing.

  Background:
    Given the clock reads "2026-12-20T12:00:00Z"
    And site "WH1" defines the pattern "DAY" in "Europe/Lisbon" on weekdays from "06:00" to "14:00"

  Scenario: A site without a policy is limited by the calendar alone
    Then site "WH1" has no work rules
    When a "DAY" shift is scheduled on "2026-12-21"
    Then the answer is 201

  Scenario: Defining the rules answers the policy and announces it
    When site "WH1" sets the work rules to a longest shift of 600 minutes
    Then the answer is 201
    And the work rules of "WH1" are at version 1 with a longest shift of 600 minutes
    And the announcements are "WorkRulePolicyChanged"
    And the last announcement is about site "WH1" at version 1

  Scenario: Replacing the rules raises the version and announces again
    Given site "WH1" sets the work rules to a longest shift of 600 minutes
    When site "WH1" sets the work rules to a longest shift of 480 minutes
    Then the answer is 200
    And the work rules of "WH1" are at version 2 with a longest shift of 480 minutes
    And the announcements are "WorkRulePolicyChanged, WorkRulePolicyChanged"

  Scenario: The same values change nothing and announce nothing
    Given site "WH1" sets the work rules to a longest shift of 600 minutes
    When site "WH1" sets the work rules to a longest shift of 600 minutes
    Then the answer is 409 "no-change"
    And exactly 1 event was announced

  Scenario: A value out of its range is refused and announces nothing
    When site "WH1" sets the work rules to a longest shift of 961 minutes
    Then the answer is 422 "invalid-work-rules"
    And site "WH1" has no work rules
    And exactly 0 events were announced

  Scenario: A weekly cap below the longest shift is refused
    When site "WH1" sets the work rules to a longest shift of 600 minutes and a weekly cap of 599 minutes
    Then the answer is 422 "invalid-work-rules"
    And site "WH1" has no work rules

  Scenario: A shift as long as the limit is accepted and one minute over is refused
    Given site "WH1" sets the work rules to a longest shift of 480 minutes
    When a "DAY" shift is scheduled on "2026-12-21"
    Then the answer is 201
    When the shift is rescheduled to start "2026-12-21T06:00:00Z" and end "2026-12-21T14:01:00Z"
    Then the answer is 422 "shift-exceeds-site-maximum"
    And the shift still starts "2026-12-21T06:00:00Z"

  Scenario: A tighter limit refuses new shifts and leaves the scheduled ones alone
    Given a "DAY" shift is scheduled on "2026-12-21"
    When site "WH1" sets the work rules to a longest shift of 479 minutes
    Then the answer is 201
    And site "WH1" has 1 scheduled shifts
    When a "DAY" shift is scheduled on "2026-12-22"
    Then the answer is 422 "shift-exceeds-site-maximum"
    And site "WH1" has 1 scheduled shifts

  Scenario: A range over the limit is refused whole
    Given site "WH1" sets the work rules to a longest shift of 479 minutes
    When "DAY" is scheduled from "2026-12-21" to "2026-12-25"
    Then the answer is 422 "shift-exceeds-site-maximum"
    And site "WH1" has 0 scheduled shifts

  Scenario: Loosening the limit lets the refused shift in
    Given site "WH1" sets the work rules to a longest shift of 479 minutes
    And a "DAY" shift is scheduled on "2026-12-21"
    When site "WH1" sets the work rules to a longest shift of 480 minutes
    And a "DAY" shift is scheduled on "2026-12-21"
    Then the answer is 201

  Scenario: The rules of one site do not limit another
    Given site "WH1" sets the work rules to a longest shift of 60 minutes
    When site "WH2" defines the pattern "DAY" in "Europe/Lisbon" on weekdays from "06:00" to "14:00"
    And a "DAY" shift is scheduled on "2026-12-21" at site "WH2"
    Then the answer is 201

  Scenario: A replayed request announces nothing more
    When site "WH1" sets the work rules to a longest shift of 600 minutes twice under one key
    Then both answers are 201 with the same body
    And the second answer is marked as a replay
    And exactly 1 event was announced
