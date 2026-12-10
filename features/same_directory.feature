Feature: Distinct conversation ids in one working directory
  SPEC §13.4's identity guarantee does not depend on separate directories:
  two agent sessions sharing one cwd must still be assigned distinct
  conversation ids, and resuming one must never leak the other's id into
  its argv.

  Scenario: two claude sessions in one cwd keep separate conversation ids
    Given a fake "claude" binary is on PATH for future deck clients
    And the fake "claude" agent is on PATH for deck runs
    And deck client "A" is started
    When deck creates claude session "one" in the scenario's working directory with permission profile "safe" and first prompt alias "one"
    And deck creates claude session "two" in the scenario's working directory with permission profile "safe" and first prompt alias "two"
    Then the state database contains session "one" with status "stopped"
    And the state database contains session "two" with status "stopped"
    And the state database session "one" has a non-empty conversation id
    And the state database session "two" has a non-empty conversation id
    And the state database sessions "one" and "two" have different conversation ids
    And the last turns sessions "one" and "two" saved before the resume are noted
    When deck client "A" presses r on session "one"
    Then the audit log records session "one" entering starting 2 times
    And the audit log's most recent launch argv for session "one" contains "--resume"
    And the audit log's most recent launch argv for session "one" contains session "one"'s conversation id
    And the audit log's most recent launch argv for session "one" does not contain session "two"'s conversation id
    And session "one" replays its own last message, not session "two"'s
    And the state database and the audit log never contain any of the 2 first prompts this scenario sent
    When deck client "A" exits cleanly
