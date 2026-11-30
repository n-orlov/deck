@create-new-group
Feature: The create dialog's "+ new group…" option (R452)
  The create dialog's Group picker ends with a "+ new group…" option, after
  default and the existing groups. Choosing it opens an inline name input in
  the same dialog: Enter accepts, Esc returns to the option selected before.
  The group row is written only when the dialog itself is confirmed.

  @requirement-452-create-into-new-group
  Scenario: a session created through "+ new group…" lands in the new group, which the next dialog remembers
    Given deck client "A" is started
    And the state database has a group named "shells"
    When deck client "A" opens the create modal and its Group field shows "default"
    Then deck client "A" shows the create modal's Group options "shells, default, + new group…"
    When deck client "A" fills the create modal with name "ng-research" and the working directory labelled "ng-research" and moves to its Group field
    And deck client "A" cycles the create modal's Group field right to "+ new group…"
    And deck client "A" types "research" into the group name input
    And deck client "A" presses enter in the create modal
    Then deck client "A" screen contains "Group: research (new)"
    When deck client "A" presses enter in the create modal
    And deck client "A" waits for its created session "ng-research"
    Then the state database session "ng-research" was created into group "research"
    When deck client "A" opens the create modal and its Group field shows "research"
    And deck client "A" closes the create modal
    And deck client "A" exits cleanly

  @requirement-452-esc-at-the-name-input
  Scenario: Esc at the name input keeps the dialog open on the option selected before and creates no group
    Given deck client "A" is started
    And the state database has a group named "shells"
    When deck client "A" opens the create modal and its Group field shows "default"
    And deck client "A" fills the create modal with name "ng-esc" and the working directory labelled "ng-esc" and moves to its Group field
    And deck client "A" cycles the create modal's Group field left to "shells"
    And deck client "A" cycles the create modal's Group field left to "+ new group…"
    And deck client "A" types "ghost" into the group name input
    And deck client "A" presses esc in the create modal
    Then deck client "A" screen contains "Group: shells (left/right cycles"
    And deck client "A" screen contains "Create shell session"
    And the state database has no group named "ghost"
    When deck client "A" closes the create modal
    And deck client "A" exits cleanly

  @requirement-452-esc-at-the-dialog
  Scenario: cancelling the whole dialog after typing a name leaves no group behind
    Given deck client "A" is started
    When deck client "A" opens the create modal and its Group field shows "default"
    And deck client "A" fills the create modal with name "ng-cancel" and the working directory labelled "ng-cancel" and moves to its Group field
    And deck client "A" cycles the create modal's Group field right to "+ new group…"
    And deck client "A" types "abandoned" into the group name input
    And deck client "A" presses enter in the create modal
    Then deck client "A" screen contains "Group: abandoned (new)"
    When deck client "A" presses esc in the create modal
    Then deck client "A" screen does not contain "Create shell session"
    And the state database has no group named "abandoned"
    And deck client "A" exits cleanly

  @requirement-452-literal-comma
  Scenario: a comma typed in the name input is inserted literally and does not open settings
    Given deck client "A" is started
    When deck client "A" opens the create modal and its Group field shows "default"
    And deck client "A" fills the create modal with name "ng-comma" and the working directory labelled "ng-comma" and moves to its Group field
    And deck client "A" cycles the create modal's Group field right to "+ new group…"
    And deck client "A" types "a,b" into the group name input
    Then deck client "A" screen contains "Group: + new group…: a,b"
    And deck client "A" screen contains "Create shell session"
    And deck client "A" screen does not contain "Settings"
    When deck client "A" presses esc in the create modal
    And deck client "A" closes the create modal
    And deck client "A" exits cleanly

  @requirement-452-existing-group-case-insensitive
  Scenario: a typed name matching an existing group case-insensitively selects it
    Given deck client "A" is started
    And the state database has a group named "shells"
    When deck client "A" opens the create modal and its Group field shows "default"
    And deck client "A" fills the create modal with name "ng-existing" and the working directory labelled "ng-existing" and moves to its Group field
    And deck client "A" cycles the create modal's Group field right to "+ new group…"
    And deck client "A" types "Shells" into the group name input
    Then deck client "A" screen contains "existing group"
    When deck client "A" presses enter in the create modal
    Then deck client "A" screen contains "Group: shells (left/right cycles"
    When deck client "A" presses enter in the create modal
    And deck client "A" waits for its created session "ng-existing"
    Then the state database session "ng-existing" was created into group "shells"
    When deck client "A" exits cleanly

  @requirement-452-invalid-name
  Scenario: a name the validator refuses shows its error inline and cannot be confirmed
    Given deck client "A" is started
    When deck client "A" opens the create modal and its Group field shows "default"
    And deck client "A" fills the create modal with name "ng-invalid" and the working directory labelled "ng-invalid" and moves to its Group field
    And deck client "A" cycles the create modal's Group field right to "+ new group…"
    And deck client "A" types "#x" into the group name input
    Then deck client "A" screen contains "must not start with - or #"
    When deck client "A" presses enter in the create modal
    Then deck client "A" screen contains "Group: + new group…: #x"
    And deck client "A" screen contains "must not start with - or #"
    And the state database has no group named "#x"
    When deck client "A" presses esc in the create modal
    And deck client "A" closes the create modal
    And deck client "A" exits cleanly

  @requirement-452-empty-name
  Scenario: an empty group name shows the validator's error inline and cannot be confirmed
    Given deck client "A" is started
    And the state database has a group named "shells"
    When deck client "A" opens the create modal and its Group field shows "default"
    And deck client "A" fills the create modal with name "ng-empty" and the working directory labelled "ng-empty" and moves to its Group field
    And deck client "A" cycles the create modal's Group field left to "shells"
    And deck client "A" cycles the create modal's Group field left to "+ new group…"
    Then deck client "A" screen contains "group name is required"
    When deck client "A" presses enter in the create modal
    Then deck client "A" screen contains "Group: + new group…:"
    And deck client "A" screen contains "group name is required"
    And deck client "A" screen contains "Create shell session"
    When deck client "A" presses esc in the create modal
    Then deck client "A" screen contains "Group: shells (left/right cycles"
    And deck client "A" closes the create modal
    And deck client "A" exits cleanly
