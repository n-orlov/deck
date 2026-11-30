@requirement-448-ctl-group-delete @requirement-449-ctl-group-move
Feature: `deck -ctl group delete` and `group move` change which group sessions are in without touching a running pane (SPEC §3.4)
  `--move-to-default` ungroups every member and deletes the group row, leaving a
  running member running (same pane, same process). `--delete-sessions` deletes each
  member as `-ctl delete` does (pane killed, row tombstoned), then the group row; it
  needs `--yes` unless a terminal on stdin is asked
  `delete group "<name>" and its N sessions? [y/N]`, where only `y` agrees.

  Background:
    Given the long-running fake "claude" agent is on PATH for deck runs

  Scenario: --move-to-default leaves a running member running, ungrouped, and deletes the group
    Given a claude session "busy" is created and set to the status "running"
    And the state database session "busy" is in group "crew"
    And the live pane of session "busy" is captured as "before"
    When I run deck with the arguments "-ctl group delete crew --move-to-default" and a pipe on stdin
    Then deck exits with code 0
    And deck stdout contains "deleted group \"crew\""
    And the state database has no group named "crew"
    And the state database session "busy" is in no group
    And the state database session "busy" has status "running"
    And the state database session "busy" is not tombstoned
    And the live pane of session "busy" still has the pane id and pid captured as "before"

  Scenario: --delete-sessions --yes stops and tombstones a running member, then deletes the group
    Given a claude session "busy" is created and set to the status "running"
    And the state database session "busy" is in group "crew"
    When I run deck with the arguments "-ctl group delete crew --delete-sessions --yes" and a pipe on stdin
    Then deck exits with code 0
    And deck stdout contains "deleted group \"crew\" and its 1 sessions"
    And the private tmux session of "busy" has ended
    And the state database session "busy" is tombstoned
    And the state database session "busy" has an event of kind "killed" with reason containing "killed by user"
    And the state database has no group named "crew"

  Scenario: on a terminal, y deletes the group's two sessions and the group
    Given a claude session "one" is created and set to the status "idle"
    And a claude session "two" is created and set to the status "idle"
    And the state database session "one" is in group "crew"
    And the state database session "two" is in group "crew"
    When I run deck with the arguments "-ctl group delete crew --delete-sessions" and a terminal on stdin where the answer "y" is typed
    Then deck exits with code 0
    And deck stderr contains "delete group \"crew\" and its 2 sessions? [y/N]"
    And the state database session "one" is tombstoned
    And the state database session "two" is tombstoned
    And the state database has no group named "crew"

  Scenario: on a terminal, any answer but y changes nothing and exits 1
    Given a claude session "one" is created and set to the status "idle"
    And a claude session "two" is created and set to the status "idle"
    And the state database session "one" is in group "crew"
    And the state database session "two" is in group "crew"
    When I run deck with the arguments "-ctl group delete crew --delete-sessions" and a terminal on stdin where the answer "yes" is typed
    Then deck exits with code 1
    And deck stdout is empty
    And deck stderr contains "delete group \"crew\" and its 2 sessions? [y/N]"
    And the state database session "one" is not tombstoned
    And the state database session "two" is not tombstoned
    And the state database session "one" has status "idle"
    And the state database still has the group "crew"

  Scenario: group move puts a running and a stopped session into a new group without touching the pane
    Given a claude session "busy" is created and set to the status "running"
    And a claude session "parked" is created and set to the status "idle"
    And the live pane of session "busy" is captured as "before"
    When I run deck with the arguments "-ctl group move busy parked crew" and a pipe on stdin
    Then deck exits with code 0
    And deck stdout contains "busy: moved from \"default\" to \"crew\""
    And deck stdout contains "parked: moved from \"default\" to \"crew\""
    And deck stderr contains "created group \"crew\""
    And the state database session "busy" is in the existing group "crew"
    And the state database session "parked" is in the existing group "crew"
    And the state database session "busy" has status "running"
    And the live pane of session "busy" still has the pane id and pid captured as "before"
    When I run deck with the arguments "-ctl show busy --json" and a pipe on stdin
    Then deck exits with code 0
    And the JSON object for session "busy" has "group" equal to "crew"

  Scenario: group move with a missing session moves nothing and exits 3
    Given a claude session "busy" is created and set to the status "idle"
    When I run deck with the arguments "-ctl group move busy ghost crew" and a pipe on stdin
    Then deck exits with code 3
    And deck stdout is empty
    And the state database session "busy" is in no group
    And the state database has no group named "crew"
