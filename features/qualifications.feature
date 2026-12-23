Feature: Qualifications are valid between two dates
  An associate's qualification holds from its first day to its last, both included. Expiry is read from
  the dates, never swept: nothing happens on the day after the last one, and the qualification simply
  stops counting. An agency worker always has an end date.

  Background:
    Given the clock reads "2026-12-20T12:00:00Z"
    And "A100" is registered as an employee of site "WH1"

  Scenario: A granted qualification is valid in its window
    When "Forklift" is granted to "A100" from "2026-12-21" to "2026-12-31"
    Then "A100" does not hold "Forklift" on "2026-12-20"
    And "A100" holds "Forklift" on "2026-12-21"
    And "A100" holds "Forklift" on "2026-12-31"
    And "A100" does not hold "Forklift" on "2027-01-01"

  Scenario: A qualification without an end date never stops counting
    When "Forklift" is granted to "A100" from "2026-12-21" with no end
    Then "A100" holds "Forklift" on "2027-12-31"

  Scenario: A qualification that expires stops counting without any command
    Given "Forklift" is granted to "A100" from "2026-12-20" to "2026-12-22"
    When the clock reads "2026-12-23T08:00:00Z"
    Then "A100" does not hold "Forklift" on "2026-12-23"
    And the profile of "A100" still lists "Forklift"
    And the profile of "A100" is at version 2

  Scenario: A qualification that has expired already cannot be granted
    When "Forklift" is granted to "A100" from "2026-01-01" to "2026-12-19"
    Then the command is refused as "qualification-expired"
    And the profile of "A100" is at version 1

  Scenario: Revoking removes the qualification
    Given "Forklift" is granted to "A100" from "2026-12-21" with no end
    When "Forklift" is revoked from "A100"
    Then "A100" does not hold "Forklift" on "2026-12-21"
    And the profile of "A100" is at version 3

  Scenario: Revoking a qualification that is not held changes nothing
    When "Forklift" is revoked from "A100"
    Then the command is refused as "qualification-not-held"
    And the profile of "A100" is at version 1

  Scenario: A renewed window replaces the old one
    Given "Forklift" is granted to "A100" from "2026-12-21" to "2026-12-31"
    When "Forklift" is granted to "A100" from "2026-12-21" to "2027-06-30"
    Then "A100" holds "Forklift" on "2027-03-01"
    And the profile of "A100" lists 1 qualification
    And the profile of "A100" is at version 3

  Scenario: Granting the same window again is no change
    Given "Forklift" is granted to "A100" from "2026-12-21" to "2026-12-31"
    When "Forklift" is granted to "A100" from "2026-12-21" to "2026-12-31"
    Then the command is refused as "no-change"
    And the profile of "A100" is at version 2

  Scenario: Qualification names keep their case
    Given "Forklift" is granted to "A100" from "2026-12-21" with no end
    Then "A100" does not hold "forklift" on "2026-12-21"

  Scenario: An agency profile needs an end date
    When "AG1" is registered as an agency worker of site "WH1" with no end date
    Then the command is refused as "engagement-end-required"
    And no profile exists for "AG1"

  Scenario: An agency profile with an end date is registered
    When "AG1" is registered as an agency worker of site "WH1" until "2027-03-31"
    Then the profile of "AG1" is at version 1

  Scenario: Only the associates qualified on a day are listed
    Given "A200" is registered as an employee of site "WH1"
    And "Forklift" is granted to "A100" from "2026-12-21" to "2026-12-23"
    And "Forklift" is granted to "A200" from "2026-12-23" with no end
    Then the associates qualified for "Forklift" on "2026-12-22" are "A100"
    And the associates qualified for "Forklift" on "2026-12-23" are "A100, A200"
    And the associates qualified for "Forklift" on "2026-12-24" are "A200"
