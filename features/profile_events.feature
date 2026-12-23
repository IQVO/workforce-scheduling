Feature: The profile announces what happens to a qualification
  Every qualification that is granted, renewed or revoked is announced to the other contexts exactly once,
  in the order it happened, and only when the change really committed: a replayed or refused request
  announces nothing. Registering a profile and changing its contract announce nothing.

  Background:
    Given the clock reads "2026-12-20T12:00:00Z"
    And "A100" is registered as an employee of site "WH1"

  Scenario: A grant announces itself once
    When the qualification "forklift" is requested for "A100" from "2026-12-21" to "2026-12-31"
    Then the answer is 201
    And the announcements are "QualificationGranted"
    And the last announcement is about "A100" and the qualification "forklift" at version 2
    And the last announcement carries the window "2026-12-21" to "2026-12-31"

  Scenario: A renewal announces the new window
    Given the qualification "forklift" is requested for "A100" from "2026-12-21" to "2026-12-31"
    When the qualification "forklift" is requested for "A100" from "2026-12-21" to "2027-12-31"
    Then the answer is 200
    And the announcements are "QualificationGranted, QualificationGranted"
    And the last announcement is about "A100" and the qualification "forklift" at version 3
    And the last announcement carries the window "2026-12-21" to "2027-12-31"

  Scenario: A revoke announces its revocation
    Given the qualification "forklift" is requested for "A100" from "2026-12-21" to "2026-12-31"
    When the revocation of "forklift" from "A100" is requested
    Then the answer is 200
    And the announcements are "QualificationGranted, QualificationRevoked"
    And the last announcement is about "A100" and the qualification "forklift" at version 3
    And the last announcement carries no window

  Scenario: A replayed request announces nothing more
    When the same grant of "forklift" to "A100" from "2026-12-21" to "2026-12-31" is sent twice under one key
    Then both answers are 201 with the same body
    And the second answer is marked as a replay
    And exactly 1 event was announced

  Scenario: A refused request announces nothing
    When the revocation of "forklift" from "A100" is requested
    Then the answer is 409 "qualification-not-held"
    And exactly 0 events were announced

  Scenario: A contract change announces nothing
    When the contract of "A100" is changed to site "WH2"
    Then the answer is 200
    And exactly 0 events were announced
