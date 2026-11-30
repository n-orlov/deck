@move-new-group
Feature: The move dialog's "+ new group…" option (R453)
  The i -> g move dialog's New group picker ends with a "+ new group…" option,
  after the existing groups and default. Choosing it opens an inline name input
  in the same dialog: Enter accepts, Esc returns to the group selected before
  and leaves the dialog open. The group row is written only when the dialog is
  confirmed, and confirm copes with -ctl creating or deleting groups meanwhile.

  Background:
    Given deck client "A" is started

  @requirement-453-move-into-new-group
  Scenario: a session moved through "+ new group…" lands in the new group
    When deck client "A" creates shell session "mv-new" with a fresh working directory labelled "mv-new"
    And deck client "A" opens the group move dialog for session "mv-new"
    And deck client "A" cycles the move dialog's New group right to "+ new group…"
    And deck client "A" types "research" into the group name input
    And deck client "A" presses enter in the move dialog
    Then deck client "A" shows the move dialog's New group row "research (new)"
    And the state database has no group named "research"
    When deck client "A" presses enter in the move dialog
    Then the state database session "mv-new" is moved into the existing group "research"
    And the state database has exactly one group named "research"
    When deck client "A" presses esc in the move dialog
    And deck client "A" exits cleanly

  @requirement-453-literal-comma
  Scenario: a comma typed in the name input is inserted literally and does not open settings
    When deck client "A" creates shell session "mv-comma" with a fresh working directory labelled "mv-comma"
    And deck client "A" opens the group move dialog for session "mv-comma"
    And deck client "A" cycles the move dialog's New group right to "+ new group…"
    And deck client "A" types "a,b" into the group name input
    Then deck client "A" shows the move dialog's New group row "+ new group…: a,b"
    And deck client "A" screen does not contain "Settings"
    When deck client "A" presses esc in the move dialog
    And deck client "A" presses esc in the move dialog
    And deck client "A" presses esc in the move dialog
    And deck client "A" exits cleanly

  @requirement-453-esc-at-the-name-input
  Scenario: Esc at the name input keeps the dialog open on the session's own group, moving nothing
    When deck client "A" creates shell session "mv-esc" into group "shells" with a fresh working directory labelled "mv-esc"
    And deck client "A" opens the group move dialog for session "mv-esc"
    Then deck client "A" shows the move dialog's New group row "shells (left/right cycles"
    When deck client "A" cycles the move dialog's New group left to "+ new group…"
    And deck client "A" types "ghost" into the group name input
    And deck client "A" presses esc in the move dialog
    Then deck client "A" shows the move dialog's New group row "shells (left/right cycles"
    And deck client "A" screen contains "to a different group"
    And the state database has no group named "ghost"
    And the state database session "mv-esc" is in the existing group "shells"
    When deck client "A" presses esc in the move dialog
    And deck client "A" presses esc in the move dialog
    And deck client "A" exits cleanly

  @requirement-453-group-created-by-ctl
  Scenario: a group of the typed name created by -ctl before confirm is joined
    When deck client "A" creates shell session "mv-join" with a fresh working directory labelled "mv-join"
    And deck client "A" opens the group move dialog for session "mv-join"
    And deck client "A" cycles the move dialog's New group right to "+ new group…"
    And deck client "A" types "research" into the group name input
    And deck client "A" presses enter in the move dialog
    Then deck client "A" shows the move dialog's New group row "research (new)"
    When I run deck with the arguments "-ctl group new research" and a pipe on stdin
    Then deck exits with code 0
    When deck client "A" presses enter in the move dialog
    Then the state database session "mv-join" is moved into the existing group "research"
    And the state database has exactly one group named "research"
    When deck client "A" presses esc in the move dialog
    And deck client "A" exits cleanly

  @requirement-453-group-deleted-by-ctl
  Scenario: a group the picker showed, deleted by -ctl before confirm, is recreated with the session in it
    Given the state database has a group named "shells"
    When deck client "A" creates shell session "mv-gone" with a fresh working directory labelled "mv-gone"
    And deck client "A" opens the group move dialog for session "mv-gone"
    And deck client "A" cycles the move dialog's New group left to "shells"
    And I run deck with the arguments "-ctl group delete shells --move-to-default" and a pipe on stdin
    Then deck exits with code 0
    And the state database has no group named "shells"
    When deck client "A" presses enter in the move dialog
    Then the state database session "mv-gone" is moved into the existing group "shells"
    And the state database has exactly one group named "shells"
    When deck client "A" presses esc in the move dialog
    And deck client "A" exits cleanly
