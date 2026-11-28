@requirement-441-ctl-tui-sync
Feature: a running TUI shows what `deck -ctl` changes, through its normal reconcile and with no restart (SPEC §3.4)
  `-ctl` is a separate short-lived process that writes the same state database and
  drives the same tmux server as the TUI. A TUI that is already open on the profile
  picks `new`, `send`, `stop` and `rename` up on its next reconcile pass: the
  session appears, its status follows, and its name changes in the sidebar, in the
  frame of the one client that was started before any ctl command ran.

  Background:
    Given the long-running fake "claude" agent is on PATH for deck runs
    And deck client "A" is started

  Scenario: new, send, stop and rename each appear in the open TUI without a restart
    Then deck client "A" screen does not contain "synced"
    When I run deck -ctl new for a "claude" session named "synced" with the message "first-sync-prompt"
    Then deck exits with code 0
    And within one configured reconcile interval deck client "A" row "synced" contains "running"
    Given the state database session "synced" is set to the status "idle" the way its hook does
    Then within one configured reconcile interval deck client "A" row "synced" contains "idle"
    When I run deck with the arguments "-ctl send synced second-sync-text" and a pipe on stdin
    Then deck exits with code 0
    And the fake "claude" agent has replied to "second-sync-text" in session "synced"
    And within one configured reconcile interval deck client "A" row "synced" contains "running"
    When I run deck with the arguments "-ctl stop synced" and a pipe on stdin
    Then deck exits with code 0
    And within one configured reconcile interval deck client "A" row "synced" contains "stopped"
    When I run deck with the arguments "-ctl rename synced renamed" and a pipe on stdin
    Then deck exits with code 0
    And within one configured reconcile interval deck client "A" row "renamed" contains "stopped"
    And within one configured reconcile interval deck client "A" screen does not contain "synced"
    When deck client "A" exits cleanly
