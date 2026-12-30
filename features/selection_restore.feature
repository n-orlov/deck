@selection-restore
Feature: deck opens on the session it was left on (R541)
  SPEC §11: deck writes the selection to the profile's ui_state on a normal
  exit and selects it again on the next start.

  @r541-restart
  Scenario: quitting and starting again selects the session that was selected
    Given deck client "A" is started
    When deck client "A" creates shell session "r541-first"
    And the state database session "r541-first" has status "waiting" 5 seconds ago
    Then within one configured reconcile interval deck client "A" screen contains "waiting"
    When deck client "A" creates shell session "r541-left"
    Then deck client "A" has session "r541-left" selected
    When deck client "A" exits cleanly
    And deck client "A" is restarted with terminal size 100x30
    Then deck client "A" has session "r541-left" selected
    And after one configured reconcile interval deck client "A" has session "r541-left" selected
    When deck client "A" exits cleanly
