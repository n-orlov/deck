@requirement-436-ctl-wait
Feature: `deck -ctl wait` blocks until a session's turn ends, with no TUI (SPEC §3.4)
  `wait <session>` reads the session's status from the state database and, while
  it waits, runs the liveness reconcile and pane probe the TUI runs, for that one
  session only. It exits 0 when the session is `idle`, 6 when it is `waiting`,
  7 when it stopped or errored, and 5 when `--timeout` elapsed first. No TUI is
  running in any scenario here. wait is a read-only verb: the verdicts its
  scoped pass reaches go to the session row, and it writes no events row.

  Background:
    Given the state database holds these sessions:
      | id    | name  | agent  | status   | source | cwd    | permission | conversation | name_source | created |
      | id-i1 | calm  | claude | idle     | hook   | /work  | safe       | -            | user        | 1000    |
      | id-r2 | busy  | claude | running  | hook   | /work  | safe       | -            | user        | 2000    |
      | id-w3 | ask   | claude | waiting  | hook   | /work  | safe       | -            | user        | 3000    |
      | id-e4 | oops  | claude | error    | hook   | /work  | safe       | -            | user        | 4000    |
      | id-s5 | shell | shell  | starting | tmux   | /work  | safe       | -            | user        | 5000    |

  Scenario: an idle session ends the wait with exit 0 and no event is written
    Given the state database event count is recorded
    When I run deck with the arguments "-ctl wait calm" and a pipe on stdin
    Then deck exits with code 0
    And deck stdout contains "calm: idle"
    And the state database event count is unchanged
    And the state database holds no event whose kind starts with "ctl."

  Scenario: a running session that goes idle ends the wait with exit 0
    Given the session "busy" has a live tmux pane
    When I run deck with the arguments "-ctl wait busy --timeout 30s" and a pipe on stdin while the session "busy" is set to "idle" by its hook after 1500 ms
    Then deck exits with code 0
    And deck stdout contains "busy: idle"

  Scenario: a running session that starts waiting for an answer ends the wait with exit 6
    Given the session "busy" has a live tmux pane
    When I run deck with the arguments "-ctl wait busy --timeout 30s" and a pipe on stdin while the session "busy" is set to "waiting" by its hook after 1500 ms
    Then deck exits with code 6
    And deck stderr contains "deck -ctl wait: "
    And deck stderr contains "waiting"

  Scenario: a running session whose pane dies ends the wait with exit 7, recorded with no events row
    Given the session "busy" has a live tmux pane
    And the state database event count is recorded
    When I run deck with the arguments "-ctl wait busy --timeout 30s" and a pipe on stdin while the tmux pane of session "busy" is killed after 1500 ms
    Then deck exits with code 7
    And deck stderr contains "stopped"
    And the state database session "busy" has status "stopped"
    And the state database event count is unchanged

  Scenario: a running session that errors ends the wait with exit 7
    Given the session "busy" has a live tmux pane
    When I run deck with the arguments "-ctl wait busy --timeout 30s" and a pipe on stdin while the session "busy" is set to "error" by its hook after 1500 ms
    Then deck exits with code 7
    And deck stderr contains "error"

  Scenario: an errored session ends the wait with exit 7 at once
    When I run deck with the arguments "-ctl wait oops" and a pipe on stdin
    Then deck exits with code 7
    And deck stderr contains "deck -ctl wait: "

  Scenario: --timeout elapsing ends the wait with exit 5
    Given the session "busy" has a live tmux pane
    When I run deck with the arguments "-ctl wait busy --timeout 1500ms" and a pipe on stdin
    Then deck exits with code 5
    And deck stderr contains "timed out"
    And deck stdout contains "busy: running"
    And the state database session "busy" has status "running"

  # A shell has no turns and no agent signal: its probe always declines, so it
  # never holds the `idle` status (SPEC §7). It reaches idle when its pane is
  # alive and the row is promoted from `starting` to `running` (SPEC §3.4). The
  # row is seeded `starting` and no TUI runs, so only wait's own scoped pass can
  # promote it: without that pass the wait would time out with exit 5.
  Scenario: a shell session reaches idle while no TUI runs, through wait's own scoped pass
    Given the session "shell" has a live tmux pane
    And the state database session "shell" has status "starting"
    And the state database event count is recorded
    When I run deck with the arguments "-ctl wait shell --timeout 30s" and a pipe on stdin
    Then deck exits with code 0
    And deck stdout contains "shell: idle (status running)"
    And the state database session "shell" has status "running"
    And the state database event count is unchanged

  Scenario: wait --json on a shell reports the outcome idle and writes no events row
    Given the session "shell" has a live tmux pane
    And the state database event count is recorded
    When I run deck with the arguments "-ctl wait shell --timeout 30s --json" and a pipe on stdin
    Then deck exits with code 0
    And deck stdout is one JSON object
    And the deck stdout JSON object has "outcome" equal to "idle"
    And the deck stdout JSON object has "session" equal to "shell"
    And the state database session "shell" has status "running"
    And the state database event count is unchanged

  Scenario: wait --json prints one JSON document and writes no ctl event
    Given the state database event count is recorded
    When I run deck with the arguments "-ctl wait calm --json" and a pipe on stdin
    Then deck exits with code 0
    And deck stdout is one JSON object
    And every JSON object in deck stdout has exactly the keys "session,id,status,outcome"
    And the deck stdout JSON object has "outcome" equal to "idle"
    And the state database event count is unchanged

  Scenario: wait --json is one JSON document when the wait ends with exit 6
    When I run deck with the arguments "-ctl wait ask --json" and a pipe on stdin
    Then deck exits with code 6
    And deck stdout is one JSON object
    And the deck stdout JSON object has "outcome" equal to "waiting"

  Scenario: a session that matches nothing is exit 3
    When I run deck with the arguments "-ctl wait nosuch" and a pipe on stdin
    Then deck exits with code 3
    And deck stderr contains "deck -ctl wait: "
