@requirement-435-deck-new-alias
Feature: `deck new` is an alias of `-ctl new` (SPEC §3.4)
  `deck new --agent K --name N` creates its session through the `-ctl new` code
  path, so the row it writes is the row `-ctl new` writes. What stays its own is
  the legacy argument grammar and, for a profile that does not exist yet, the
  confirmation SPEC §3.4 gives a launch.

  Scenario: deck new and -ctl new write the same row apart from the per-row identity columns
    Given the fake "claude" agent is on PATH for deck runs
    And the profile "p" exists
    When I run deck new for a "claude" session named "twin"
    Then deck exits with code 0
    And deck stdout is exactly "twin\n"
    When I run deck -ctl new for a "claude" session named "twin" under DECK_PROFILE "p"
    Then deck exits with code 0
    And deck stdout is exactly "twin\n"
    And the session "twin" of the default profile and of profile "p" differ only in the columns "id, conversation_id, created_at, status_at, seen_status_at"

  Scenario: deck new keeps the creation prompt for an unknown profile on a terminal
    When I run deck new for a "shell" session named "asked" under DECK_PROFILE "ghost" on a terminal answering "n"
    Then deck exits with code 1
    And deck stderr contains "Create it?"
    And no profile directory named "ghost" exists

  Scenario: -ctl new refuses an unknown profile on a terminal without asking
    When I run deck -ctl new for a "shell" session named "refused" under DECK_PROFILE "ghost" on a terminal answering "y"
    Then deck exits with code 1
    And deck stderr contains "no profile \"ghost\""
    And deck output does not contain "Create it?"
    And no profile directory named "ghost" exists
