Feature: A proposal of the associates who would fill the open gaps of a window
  A planner asks which associates could fill the gaps of a site over a window of days. The answer lists the assignments that
  would close the gaps and the gaps that stay open, each with its reason. Nothing is stored, nothing is announced, and the
  roster takes each proposed assignment as it is, through the same command a planner uses.

  Background:
    Given the clock reads "2026-12-20T12:00:00Z"
    And site "WH1" defines the pattern "DAY" in "Europe/Lisbon" on weekdays from "06:00" to "14:00"
    And site "WH1" sets the work rules to a longest shift of 600 minutes
    And "A100" is registered as an employee of site "WH1"
    And "A200" is registered as an employee of site "WH1"
    And "A300" is registered as an employee of site "WH1"
    And "PICK" is granted to "A100" from "2026-01-01" with no end
    And "PICK" is granted to "A200" from "2026-01-01" with no end
    And the "DAY" shift of "2026-12-28" is scheduled
    And the "DAY" shift of "2026-12-29" is scheduled
    And the roster of "WH1" from "2026-12-21" to "2027-01-17" is opened

  Scenario: The gap is filled by the associates who may take it, fewest hours first, and nothing is announced
    Given a labour plan requires 2 heads of "PICK" on the "DAY" shift of "2026-12-28"
    And "A100" is assigned to the "DAY" shift of "2026-12-29" for the path "PICK"
    When a proposal is asked for "2026-12-28" to "2026-12-29"
    Then the answer is 200
    And the proposal puts "A200, A100" on the "DAY" shift of "2026-12-28" for "PICK"
    And the proposal leaves 0 gaps unfilled and is not truncated
    And the roster holds 1 assignment

  Scenario: Every proposed assignment is accepted by the roster, and then nothing is left to propose
    Given a labour plan requires 2 heads of "PICK" on the "DAY" shift of "2026-12-28"
    When a proposal is asked for "2026-12-28" to "2026-12-28"
    And the proposed assignments are applied to the roster
    And a proposal is asked for "2026-12-28" to "2026-12-28"
    Then the proposal puts "" on the "DAY" shift of "2026-12-28" for "PICK"
    And the proposal leaves 0 gaps unfilled and is not truncated
    And the roster holds 2 assignments

  Scenario: A gap nobody can fill is reported with its reason, and the proposal never exceeds the gap
    Given a labour plan requires 3 heads of "PICK" on the "DAY" shift of "2026-12-28"
    When a proposal is asked for "2026-12-28" to "2026-12-28"
    Then the proposal puts "A100, A200" on the "DAY" shift of "2026-12-28" for "PICK"
    And the proposal leaves the "PICK" gap of the "DAY" shift of "2026-12-28" unfilled by 1 for "NOT_ENOUGH_QUALIFIED"

  Scenario: A window the roster does not hold is a 404, and a bound that is passed is a 422 that names it
    When a proposal is asked for "2027-03-01" to "2027-03-02"
    Then the answer is 404 "work-schedule-not-found"
    When a proposal is asked for "2026-12-21" to "2027-01-10"
    Then the answer is 422 "proposal-window-too-long"
    When a proposal is asked for "2026-12-28" to "2026-12-29" over 21 paths
    Then the answer is 422 "proposal-too-many-paths"
    When a proposal is asked for "2026-12-28" to "2026-12-29" with the parameter "limit=5"
    Then the answer is 400 "unknown-query-parameter"
