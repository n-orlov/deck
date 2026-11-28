@requirement-430-ctl-surface
Feature: `deck [<profile>] -ctl <verb>`: dispatch, profile resolution and usage (SPEC §3.4)
  `-ctl` follows the optional profile. `deck -ctl <verb>` acts on the profile
  DECK_PROFILE resolves to, else `default`; `deck <profile> -ctl <verb>` acts on
  <profile>. An unknown profile is refused (exit 1, nothing created, never a
  prompt, whatever stdin is). No verb or an unknown verb is exit 2 with usage,
  and help is exit 0. A ctl call never opens the TUI, and `deck` and
  `deck <profile>` still do.

  Scenario: -ctl with no profile argument and no DECK_PROFILE acts on the default profile
    When I run deck with the arguments "-ctl help" and a pipe on stdin
    Then deck exits with code 0
    And deck stdout contains "Acting on profile \"default\""
    And no TUI was opened

  Scenario: a positional profile before -ctl is the profile acted on
    Given the profile "work" exists
    When I run deck with the arguments "work -ctl help" and a pipe on stdin
    Then deck exits with code 0
    And deck stdout contains "Acting on profile \"work\""
    And no TUI was opened

  Scenario: the profile named new before -ctl is the profile, not the deck new alias
    Given the profile "new" exists
    When I run deck with the arguments "new -ctl help" and a pipe on stdin
    Then deck exits with code 0
    And deck stdout contains "Acting on profile \"new\""
    And no TUI was opened

  Scenario: DECK_PROFILE selects the profile when no positional one is given
    Given the profile "fromenv" exists
    And DECK_PROFILE is "fromenv" for deck runs
    When I run deck with the arguments "-ctl help" and a pipe on stdin
    Then deck exits with code 0
    And deck stdout contains "Acting on profile \"fromenv\""
    And no TUI was opened

  Scenario: an unknown profile on a terminal is refused without a prompt and creates nothing
    When I run deck with the arguments "nosuch -ctl help" and a terminal on stdin
    Then deck exits with code 1
    And deck stdout is empty
    And deck stderr contains "no profile \"nosuch\""
    And deck output does not contain "Create it?"
    And no profile directory named "nosuch" exists
    And no TUI was opened

  Scenario: an unknown profile on a pipe is refused the same way and creates nothing
    When I run deck with the arguments "nosuch -ctl help" and a pipe on stdin
    Then deck exits with code 1
    And deck stdout is empty
    And deck stderr contains "no profile \"nosuch\""
    And deck output does not contain "Create it?"
    And no profile directory named "nosuch" exists
    And no TUI was opened

  Scenario: -ctl with no verb is a usage error
    When I run deck with the arguments "-ctl" and a pipe on stdin
    Then deck exits with code 2
    And deck stdout is empty
    And deck stderr contains "a verb is required"
    And deck stderr contains "usage: deck [<profile>] -ctl <verb>"
    And no TUI was opened

  Scenario: -ctl with an unknown verb is a usage error
    When I run deck with the arguments "-ctl frobnicate" and a pipe on stdin
    Then deck exits with code 2
    And deck stdout is empty
    And deck stderr contains "unknown verb \"frobnicate\""
    And deck stderr contains "usage: deck [<profile>] -ctl <verb>"
    And no TUI was opened

  Scenario: -ctl help prints usage on stdout and exits 0
    When I run deck with the arguments "-ctl help" and a terminal on stdin
    Then deck exits with code 0
    And deck stdout contains "usage: deck [<profile>] -ctl <verb>"
    And deck stdout contains "verbs:"
    And no TUI was opened

  Scenario: deck with a profile argument still opens the TUI
    Given the profile "work" exists
    When deck client "W" is launched for the existing profile "work"
    Then deck client "W" screen contains "profile: work"
    And deck client "W" exits cleanly

  Scenario: deck with no argument still opens the TUI
    When deck client "A" is started
    Then deck client "A" screen contains "deck - sessions"
    And deck client "A" exits cleanly
