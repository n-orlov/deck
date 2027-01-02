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

  # R451: `-ctl group` writes the profile's state.db and never signals the TUI;
  # the open client's next reload shows each change. A group header reads
  # "<name>  (<members>)", so a count moving shows a session changing group.
  @requirement-451-ctl-group-tui-sync
  Scenario: a group created, renamed and deleted and a session moved by -ctl appear in the open TUI without a restart
    Given a claude session "mover" is created and set to the status "idle"
    And a claude session "keeper" is created and set to the status "idle"
    Then within one configured reconcile interval deck client "A" screen contains "default  (2)"
    And deck client "A" screen does not contain "alphagrp"
    When I run deck with the arguments "-ctl group new alphagrp" and a pipe on stdin
    Then deck exits with code 0
    And within one configured reconcile interval deck client "A" screen contains "alphagrp  (0)"
    When I run deck with the arguments "-ctl group rename alphagrp betagrp" and a pipe on stdin
    Then deck exits with code 0
    And within one configured reconcile interval deck client "A" screen contains "betagrp  (0)"
    And within one configured reconcile interval deck client "A" screen does not contain "alphagrp"
    When I run deck with the arguments "-ctl group move mover betagrp" and a pipe on stdin
    Then deck exits with code 0
    And within one configured reconcile interval deck client "A" screen contains "betagrp  (1)"
    And within one configured reconcile interval deck client "A" screen contains "default  (1)"
    When I run deck with the arguments "-ctl group delete betagrp --move-to-default" and a pipe on stdin
    Then deck exits with code 0
    And within one configured reconcile interval deck client "A" screen does not contain "betagrp"
    And within one configured reconcile interval deck client "A" screen contains "default  (2)"
    When deck client "A" exits cleanly

  # R451: the create modal opens on the group the last create went into; a
  # group `-ctl group delete` removed since is not offered, the modal opens on
  # default.
  @requirement-451-ctl-group-delete-remembered
  Scenario: the create dialog's remembered group, deleted by -ctl, falls back to default
    When deck client "A" creates shell session "remembers" into group "tooling" with a fresh working directory labelled "remembers"
    Then the state database session "remembers" was created into group "tooling"
    When deck client "A" opens the create modal and its Group field shows "tooling"
    And deck client "A" closes the create modal
    And I run deck with the arguments "-ctl group delete tooling --move-to-default" and a pipe on stdin
    Then deck exits with code 0
    And within one configured reconcile interval deck client "A" screen does not contain "tooling"
    When deck client "A" opens the create modal and its Group field shows "default"
    And deck client "A" closes the create modal
    And deck client "A" exits cleanly

  # R575: `-ctl move` takes the row out of one profile's state.db and puts it
  # into another's. The TUI of each profile shows that on its own next reload;
  # neither one reads the other's database. Both screens are asserted the other
  # way round before the move, so a move that reaches only one of them fails.
  @requirement-575-ctl-move-tui-sync
  Scenario: a session moved by -ctl leaves the open TUI of one profile and arrives in the open TUI of the other
    Given deck client "B" is started for the existing profile "work" on its own private socket
    And a claude session "keeper" is created and set to the status "idle"
    When I run deck -ctl new for a "claude" session named "traveller" with the message "first-move-prompt"
    Then deck exits with code 0
    When I run deck with the arguments "-ctl stop traveller" and a pipe on stdin
    Then deck exits with code 0
    And within one configured reconcile interval deck client "A" row "traveller" contains "stopped"
    And deck client "B" screen does not contain "traveller"
    When I run deck with the arguments "-ctl move traveller --to-profile work" and a pipe on stdin
    Then deck exits with code 0
    And within one configured reconcile interval deck client "B" row "traveller" contains "stopped"
    And within one configured reconcile interval deck client "A" screen does not contain "traveller"
    And deck client "A" screen contains "keeper"
    And deck client "B" screen does not contain "keeper"
    When deck client "B" exits cleanly
    And deck client "A" exits cleanly
