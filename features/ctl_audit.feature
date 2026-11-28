@requirement-440-ctl-audit
Feature: each changing `deck -ctl` verb leaves one `ctl.<verb>` event and one audit line, and a message is never in either (SPEC §3.4)
  `new`, `send`, `resume`, `stop`, `rename` and `delete` each write exactly one
  `events` row of kind `ctl.<verb>` for their session and one line of the audit log
  with the same event name. A message (`new`'s first prompt, `send`'s text) is
  recorded as its length in bytes and the first 12 hex digits of its SHA-256 and
  never as text. `list`, `show`, `wait` and `read` change nothing and write neither.

  Background:
    Given the long-running fake "claude" agent is on PATH for deck runs

  Scenario: all ten verbs run in one profile and only the six changing ones are recorded
    When I run deck -ctl new for a "claude" session named "audited" with the message "first-secret-prompt"
    Then deck exits with code 0
    And the state database session "audited" reaches the status "running"
    And the fake "claude" agent has replied to "first-secret-prompt" in session "audited"
    And the state database holds 1 event of kind "ctl.new" for session "audited"
    And the audit log holds 1 line of event "ctl.new" for session "audited"
    And the "ctl.new" event of session "audited" records the message "first-secret-prompt" as its byte length and the first 12 hex digits of its SHA-256
    And the "ctl.new" audit line of session "audited" records the message "first-secret-prompt" as its byte length and the first 12 hex digits of its SHA-256
    Given the state database session "audited" is set to the status "idle" the way its hook does
    And the state database event count is recorded
    And the audit log line count is recorded
    When I run deck with the arguments "-ctl list --json" and a pipe on stdin
    Then deck exits with code 0
    When I run deck with the arguments "-ctl show audited --json" and a pipe on stdin
    Then deck exits with code 0
    When I run deck with the arguments "-ctl wait audited" and a pipe on stdin
    Then deck exits with code 0
    When I run deck with the arguments "-ctl read audited" and a pipe on stdin
    Then deck exits with code 0
    And deck stdout contains "first-secret-prompt"
    And the state database event count is unchanged
    And the audit log line count is unchanged
    When I run deck with the arguments "-ctl send audited second-secret-text" and a pipe on stdin
    Then deck exits with code 0
    And the fake "claude" agent has replied to "second-secret-text" in session "audited"
    And the state database holds 1 event of kind "ctl.send" for session "audited"
    And the audit log holds 1 line of event "ctl.send" for session "audited"
    And the "ctl.send" event of session "audited" records the message "second-secret-text" as its byte length and the first 12 hex digits of its SHA-256
    And the "ctl.send" audit line of session "audited" records the message "second-secret-text" as its byte length and the first 12 hex digits of its SHA-256
    When I run deck with the arguments "-ctl stop audited" and a pipe on stdin
    Then deck exits with code 0
    And the state database holds 1 event of kind "ctl.stop" for session "audited"
    And the audit log holds 1 line of event "ctl.stop" for session "audited"
    When I run deck with the arguments "-ctl resume audited" and a pipe on stdin
    Then deck exits with code 0
    And the state database holds 1 event of kind "ctl.resume" for session "audited"
    And the audit log holds 1 line of event "ctl.resume" for session "audited"
    When I run deck with the arguments "-ctl rename audited renamed" and a pipe on stdin
    Then deck exits with code 0
    And the state database holds 1 event of kind "ctl.rename" for session "renamed"
    And the audit log holds 1 line of event "ctl.rename" for session "renamed"
    When I run deck with the arguments "-ctl delete renamed --yes" and a pipe on stdin
    Then deck exits with code 0
    And the state database holds 1 event of kind "ctl.delete" for session "renamed"
    And the audit log holds 1 line of event "ctl.delete" for session "renamed"
    And the "ctl.stop" event and audit line of session "renamed" carry no message
    And the "ctl.resume" event and audit line of session "renamed" carry no message
    And the "ctl.rename" event and audit line of session "renamed" carry no message
    And the "ctl.delete" event and audit line of session "renamed" carry no message
    And the state database holds 6 events whose kind starts with "ctl."
    And the audit log holds 6 lines whose event starts with "ctl."
    And the state database and the audit log never contain "first-secret-prompt"
    And the state database and the audit log never contain "second-secret-text"

  Scenario: a refused verb writes no record
    Given a claude session "busy" is created and set to the status "running"
    When I run deck with the arguments "-ctl send busy hello" and a pipe on stdin
    Then deck exits with code 4
    When I run deck with the arguments "-ctl resume busy" and a pipe on stdin
    Then deck exits with code 4
    And the state database holds 0 events of kind "ctl.send" for session "busy"
    And the state database holds 0 events of kind "ctl.resume" for session "busy"
    And the audit log holds 0 lines of event "ctl.send" for session "busy"
    And the audit log holds 0 lines of event "ctl.resume" for session "busy"
