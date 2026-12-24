Feature: The adherence of the roster to the floor
  Workforce-management says when an associate started and ended a shift. The adherence sets those facts against the
  assignments of the PUBLISHED rosters: on time, late, no show or early leave. A late start and a no show are announced
  once. A draft has no adherence, a fact that names no site is kept and listed and moves no row, and the same fact twice
  changes nothing. Adherence is a report: it never changes the roster.

  Background:
    Given the clock reads "2026-12-20T12:00:00Z"
    And site "WH1" defines the pattern "DAY" in "Europe/Lisbon" on weekdays from "06:00" to "14:00"
    And site "WH1" sets the work rules to a longest shift of 600 minutes
    And "A100" is registered as an employee of site "WH1"
    And "A200" is registered as an employee of site "WH1"
    And the "DAY" shift of "2026-12-28" is scheduled
    And the roster of "WH1" from "2026-12-21" to "2027-01-17" is opened
    And "A100" is assigned to the "DAY" shift of "2026-12-28"
    And "A200" is assigned to the "DAY" shift of "2026-12-28"

  Scenario: A draft has no adherence
    Then the adherence of "A100" on the "DAY" shift of "2026-12-28" does not exist yet

  Scenario: A published roster is pending until the floor says otherwise
    When the roster is published
    Then the adherence of "A100" on the "DAY" shift of "2026-12-28" is "pending" at version 1
    And no adherence announcement was made

  Scenario: A start inside the grace is on time and announces nothing
    Given the roster is published
    And the clock reads "2026-12-28T06:05:00Z"
    When "A100" is reported starting a shift at site "WH1" at "2026-12-28T06:05:00Z"
    Then the adherence of "A100" on the "DAY" shift of "2026-12-28" is "on_time" at version 2
    And no adherence announcement was made

  Scenario: A late start is announced once, and the same fact again changes nothing
    Given the roster is published
    And the clock reads "2026-12-28T06:25:00Z"
    When "A100" is reported starting a shift at site "WH1" at "2026-12-28T06:25:00Z"
    And the same attendance fact is delivered again
    Then the adherence of "A100" on the "DAY" shift of "2026-12-28" is "late" at version 2
    And "A100" was late by 25 minutes
    And the adherence announcements are "late A100 at version 2"
    And the attendance outcome is "duplicate"

  Scenario: An end that comes before the shift is over is an early leave
    Given the roster is published
    And the clock reads "2026-12-28T12:30:00Z"
    And "A100" is reported starting a shift at site "WH1" at "2026-12-28T06:00:00Z"
    When "A100" is reported ending a shift at site "WH1" at "2026-12-28T12:00:00Z"
    Then the adherence of "A100" on the "DAY" shift of "2026-12-28" is "early_leave" at version 3
    And "A100" left 120 minutes early
    And no adherence announcement was made

  Scenario: An end that arrives before its start is judged on what is known, and the start corrects it
    Given the roster is published
    And the clock reads "2026-12-28T14:30:00Z"
    And "A100" is reported ending a shift at site "WH1" at "2026-12-28T14:00:00Z"
    And the adherence of "A100" on the "DAY" shift of "2026-12-28" is "no_show" at version 2
    When "A100" is reported starting a shift at site "WH1" at "2026-12-28T06:00:00Z"
    Then the adherence of "A100" on the "DAY" shift of "2026-12-28" is "on_time" at version 3
    And the adherence announcements are "no_show A100 at version 2"

  Scenario: Nobody came, and the sweeper judges the no show once
    Given the roster is published
    And the clock reads "2026-12-28T07:01:00Z"
    When the sweeper runs
    And the sweeper runs
    Then the adherence of "A200" on the "DAY" shift of "2026-12-28" is "no_show" at version 2
    And the adherence announcements are "no_show A100 at version 2, no_show A200 at version 2"

  Scenario: A fact that names no site is kept and listed and moves no row
    Given the roster is published
    And the clock reads "2026-12-28T06:25:00Z"
    When "A100" is reported starting a shift with no site at "2026-12-28T06:25:00Z"
    Then 1 attendance fact names no site
    And the adherence of "A100" on the "DAY" shift of "2026-12-28" is "pending" at version 1

  Scenario: A fact of another site moves nothing
    Given the roster is published
    And the clock reads "2026-12-28T06:25:00Z"
    When "A100" is reported starting a shift at site "WH2" at "2026-12-28T06:25:00Z"
    Then the adherence of "A100" on the "DAY" shift of "2026-12-28" is "pending" at version 1

  Scenario: Taking an associate off a published roster cancels the row
    Given the roster is published
    When "A200" is taken off the "DAY" shift of "2026-12-28"
    Then the adherence of "A200" on the "DAY" shift of "2026-12-28" is "cancelled" at version 2

  @no-floor
  Scenario: A deployment that collects no attendance never judges an absence
    Given the roster is published
    And the clock reads "2026-12-28T09:30:00Z"
    When the sweeper runs
    And "A200" is taken off the "DAY" shift of "2026-12-28"
    Then the adherence of "A100" on the "DAY" shift of "2026-12-28" is "pending" at version 1
    And the adherence of "A200" on the "DAY" shift of "2026-12-28" is "cancelled" at version 2
    And no adherence announcement was made
