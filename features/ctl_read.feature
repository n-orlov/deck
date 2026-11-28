@requirement-438-ctl-read
Feature: `deck -ctl read` prints a session's last assistant message from its transcript (SPEC §3.4)
  `read <session>` prints the last assistant message of the session's
  conversation, taken from the agent's own transcript through its adapter, with
  no TUI. `--json` prints one {"session","source","text"} document. A session
  whose transcript cannot be located, or holds no assistant message yet, is exit
  1 with the reason and an empty stdout, never an empty success. The fake claude
  agent writes the reply to the prompt it was launched with into its transcript
  as an assistant entry, in Claude's own format.

  Background:
    Given the fake "claude" agent is on PATH for deck runs

  Scenario: read prints the fake's last reply
    When I run deck -ctl new for a "claude" session named "answered" with the message "summarise the repo"
    Then deck exits with code 0
    And the fake "claude" agent has replied to "summarise the repo" in session "answered"
    When I run deck with the arguments "-ctl read answered" and a pipe on stdin
    Then deck exits with code 0
    And deck stdout is exactly "fake-claude reply to: summarise the repo\n"

  Scenario: read --json prints one valid document
    When I run deck -ctl new for a "claude" session named "answered-json" with the message "list the failing tests"
    Then deck exits with code 0
    And the fake "claude" agent has replied to "list the failing tests" in session "answered-json"
    When I run deck with the arguments "-ctl read answered-json --json" and a pipe on stdin
    Then deck exits with code 0
    And deck stdout is one JSON object
    And every JSON object in deck stdout has exactly the keys "session,source,text"
    And the deck stdout JSON object has "session" equal to "answered-json"
    And the deck stdout JSON object has "source" equal to "transcript"
    And the deck stdout JSON object has "text" equal to "fake-claude reply to: list the failing tests"

  Scenario: a session with no transcript is exit 1 with the reason
    When I run deck -ctl new for a "claude" session named "silent" with the arguments ""
    Then deck exits with code 0
    When I run deck with the arguments "-ctl read silent" and a pipe on stdin
    Then deck exits with code 1
    And deck stdout is empty
    And deck stderr contains "deck -ctl read: session \"silent\": no transcript could be found"

  Scenario: a transcript with no assistant message yet is exit 1 with the reason
    When I run deck -ctl new for a "claude" session named "unanswered" with the arguments ""
    Then deck exits with code 0
    Given the fake claude transcript of session "unanswered" holds only the prompt "summarise the repo"
    When I run deck with the arguments "-ctl read unanswered --json" and a pipe on stdin
    Then deck exits with code 1
    And deck stdout is empty
    And deck stderr contains "deck -ctl read: session \"unanswered\": its transcript holds no assistant message yet"

  Scenario: read refuses an unknown session and a missing one
    When I run deck with the arguments "-ctl read nobody" and a pipe on stdin
    Then deck exits with code 3
    And deck stdout is empty
    When I run deck with the arguments "-ctl read" and a pipe on stdin
    Then deck exits with code 2
    And deck stdout is empty
