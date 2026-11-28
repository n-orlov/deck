@requirement-438-ctl-read
Feature: `deck -ctl read` prints a session's last assistant message from its transcript (SPEC §3.4)
  `read <session>` prints the last assistant message of the session's
  conversation, taken from the agent's own transcript through its adapter, with
  no TUI. `--json` prints one {"session","source","text"} document. A session
  whose transcript cannot be located, or holds no assistant message yet, is exit
  1 with the reason and an empty stdout, never an empty success. The fake claude,
  codex, copilot and pi agents write the reply to the prompt they were launched with into
  their transcript, in the real agent's own format.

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

  Scenario: codex read prints the fake's last reply from its rollout
    Given the fake "codex" agent is on PATH for deck runs
    When I run deck -ctl new for a "codex" session named "answered-codex" with the message "summarise the repo"
    Then deck exits with code 0
    And the fake "codex" agent has replied to "summarise the repo" in session "answered-codex"
    When I run deck with the arguments "-ctl read answered-codex" and a pipe on stdin
    Then deck exits with code 0
    And deck stdout is exactly "fake-codex reply to: summarise the repo\n"

  Scenario: codex read --json prints one valid document
    Given the fake "codex" agent is on PATH for deck runs
    When I run deck -ctl new for a "codex" session named "answered-codex-json" with the message "list the failing tests"
    Then deck exits with code 0
    And the fake "codex" agent has replied to "list the failing tests" in session "answered-codex-json"
    When I run deck with the arguments "-ctl read answered-codex-json --json" and a pipe on stdin
    Then deck exits with code 0
    And deck stdout is one JSON object
    And every JSON object in deck stdout has exactly the keys "session,source,text"
    And the deck stdout JSON object has "session" equal to "answered-codex-json"
    And the deck stdout JSON object has "source" equal to "transcript"
    And the deck stdout JSON object has "text" equal to "fake-codex reply to: list the failing tests"

  Scenario: a codex rollout with no assistant message yet is exit 1 with the reason
    Given the fake "codex" agent is on PATH for deck runs
    When I run deck -ctl new for a "codex" session named "unanswered-codex" with the message "summarise the repo"
    Then deck exits with code 0
    And the fake "codex" agent has replied to "summarise the repo" in session "unanswered-codex"
    Given the fake codex rollout of session "unanswered-codex" is cut back to its prompt
    When I run deck with the arguments "-ctl read unanswered-codex --json" and a pipe on stdin
    Then deck exits with code 1
    And deck stdout is empty
    And deck stderr contains "deck -ctl read: session \"unanswered-codex\": its transcript holds no assistant message yet"

  Scenario: copilot read prints the fake's last reply from its events transcript
    Given the fake "copilot" agent is on PATH for deck runs
    When I run deck -ctl new for a "copilot" session named "answered-copilot" with the message "summarise the repo"
    Then deck exits with code 0
    And the fake "copilot" agent has replied to "summarise the repo" in session "answered-copilot"
    When I run deck with the arguments "-ctl read answered-copilot" and a pipe on stdin
    Then deck exits with code 0
    And deck stdout is exactly "fake-copilot reply to: summarise the repo\n"

  Scenario: copilot read --json prints one valid document
    Given the fake "copilot" agent is on PATH for deck runs
    When I run deck -ctl new for a "copilot" session named "answered-copilot-json" with the message "list the failing tests"
    Then deck exits with code 0
    And the fake "copilot" agent has replied to "list the failing tests" in session "answered-copilot-json"
    When I run deck with the arguments "-ctl read answered-copilot-json --json" and a pipe on stdin
    Then deck exits with code 0
    And deck stdout is one JSON object
    And every JSON object in deck stdout has exactly the keys "session,source,text"
    And the deck stdout JSON object has "session" equal to "answered-copilot-json"
    And the deck stdout JSON object has "source" equal to "transcript"
    And the deck stdout JSON object has "text" equal to "fake-copilot reply to: list the failing tests"

  Scenario: a copilot session with no events transcript yet is exit 1 with the reason
    Given the fake "copilot" agent is on PATH for deck runs
    When I run deck -ctl new for a "copilot" session named "silent-copilot" with the arguments ""
    Then deck exits with code 0
    When I run deck with the arguments "-ctl read silent-copilot" and a pipe on stdin
    Then deck exits with code 1
    And deck stdout is empty
    And deck stderr contains "deck -ctl read: session \"silent-copilot\": no transcript could be found"

  Scenario: pi read prints the fake's last reply from its session jsonl
    Given the fake "pi" agent is on PATH for deck runs
    When I run deck -ctl new for a "pi" session named "answered-pi" with the message "summarise the repo"
    Then deck exits with code 0
    And the fake "pi" agent has replied to "summarise the repo" in session "answered-pi"
    When I run deck with the arguments "-ctl read answered-pi" and a pipe on stdin
    Then deck exits with code 0
    And deck stdout is exactly "fake-pi reply to: summarise the repo\n"

  Scenario: pi read --json prints one valid document
    Given the fake "pi" agent is on PATH for deck runs
    When I run deck -ctl new for a "pi" session named "answered-pi-json" with the message "list the failing tests"
    Then deck exits with code 0
    And the fake "pi" agent has replied to "list the failing tests" in session "answered-pi-json"
    When I run deck with the arguments "-ctl read answered-pi-json --json" and a pipe on stdin
    Then deck exits with code 0
    And deck stdout is one JSON object
    And every JSON object in deck stdout has exactly the keys "session,source,text"
    And the deck stdout JSON object has "session" equal to "answered-pi-json"
    And the deck stdout JSON object has "source" equal to "transcript"
    And the deck stdout JSON object has "text" equal to "fake-pi reply to: list the failing tests"

  Scenario: a pi transcript with no assistant message yet is exit 1 with the reason
    Given the fake "pi" agent is on PATH for deck runs
    When I run deck -ctl new for a "pi" session named "unanswered-pi" with the message "summarise the repo"
    Then deck exits with code 0
    And the fake "pi" agent has replied to "summarise the repo" in session "unanswered-pi"
    Given the fake pi transcript of session "unanswered-pi" is cut back to its prompt
    When I run deck with the arguments "-ctl read unanswered-pi --json" and a pipe on stdin
    Then deck exits with code 1
    And deck stdout is empty
    And deck stderr contains "deck -ctl read: session \"unanswered-pi\": its transcript holds no assistant message yet"

  Scenario: read --pane prints the visible pane of an agent session instead of its transcript
    When I run deck -ctl new for a "claude" session named "paned" with the message "summarise the repo"
    Then deck exits with code 0
    And the fake "claude" agent has replied to "summarise the repo" in session "paned"
    When I run deck with the arguments "-ctl read paned --pane" and a pipe on stdin
    Then deck exits with code 0
    And deck stdout contains "fake-claude"
    And deck stdout does not contain the line "fake-claude reply to: summarise the repo"
    And deck stdout has at most 60 lines

  Scenario: read --pane --json is one document with source pane
    When I run deck -ctl new for a "claude" session named "paned-json" with the message "summarise the repo"
    Then deck exits with code 0
    And the fake "claude" agent has replied to "summarise the repo" in session "paned-json"
    When I run deck with the arguments "-ctl read paned-json --pane --json" and a pipe on stdin
    Then deck exits with code 0
    And deck stdout is one JSON object
    And every JSON object in deck stdout has exactly the keys "session,source,text"
    And the deck stdout JSON object has "session" equal to "paned-json"
    And the deck stdout JSON object has "source" equal to "pane"

  Scenario: read --pane --lines N prints the last N rows of the pane's scrollback
    When I run deck -ctl new for a "shell" session named "scrolled" with the message "seq 1 300; printf tail-marker; sleep 600"
    Then deck exits with code 0
    And the pane of session "scrolled" shows the line "299"
    When I run deck with the arguments "-ctl read scrolled --pane" and a pipe on stdin
    Then deck exits with code 0
    And deck stdout has at most 60 lines
    And deck stdout does not contain the line "1"
    When I run deck with the arguments "-ctl read scrolled --pane --lines 100" and a pipe on stdin
    Then deck exits with code 0
    And deck stdout has 100 lines
    And deck stdout line 1 is "202"
    And deck stdout line 100 is "tail-marker"
    When I run deck with the arguments "-ctl read scrolled --pane --lines 5 --json" and a pipe on stdin
    Then deck exits with code 0
    And deck stdout is one JSON object
    And the deck stdout JSON object has "source" equal to "pane"
    When I run deck with the arguments "-ctl read scrolled --pane --lines=5" and a pipe on stdin
    Then deck exits with code 0
    And deck stdout is exactly "297\n298\n299\n300\ntail-marker\n"

  Scenario: a shell session's plain read is its pane, with or without --pane
    When I run deck -ctl new for a "shell" session named "plain-shell" with the message "echo shell-marker; sleep 600"
    Then deck exits with code 0
    And the pane of session "plain-shell" shows the line "shell-marker"
    When I run deck with the arguments "-ctl read plain-shell" and a pipe on stdin
    Then deck exits with code 0
    And deck stdout contains "shell-marker"
    When I run deck with the arguments "-ctl read plain-shell --json" and a pipe on stdin
    Then deck exits with code 0
    And deck stdout is one JSON object
    And the deck stdout JSON object has "source" equal to "pane"
    When I run deck with the arguments "-ctl read plain-shell --pane" and a pipe on stdin
    Then deck exits with code 0
    And deck stdout contains "shell-marker"

  Scenario: --lines needs a positive number and, on an agent session, --pane
    When I run deck -ctl new for a "claude" session named "lined" with the arguments ""
    Then deck exits with code 0
    When I run deck with the arguments "-ctl read lined --lines 5" and a pipe on stdin
    Then deck exits with code 2
    And deck stdout is empty
    And deck stderr contains "--lines needs --pane"
    When I run deck with the arguments "-ctl read lined --pane --lines 0" and a pipe on stdin
    Then deck exits with code 2
    And deck stdout is empty
    And deck stderr contains "--lines takes a positive number"
