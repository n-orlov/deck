Feature: Fake Antigravity CLI drift alarm
  The fake agy's panes and hook payloads must keep matching the real captures
  of the Antigravity CLI in docs/spikes/captures/agy/. These scenarios need no
  real agy, so they run in normal CI.

  Scenario: fake agy panes carry the key strings of the captures
    Given the fake agy fixture is built
    Then the fake agy pane matches the "idle" capture
    And the fake agy pane matches the "running" capture
    And the fake agy pane matches the "waiting-permission" capture
    And the fake agy pane matches the "waiting-question" capture
    And the fake agy pane matches the "waiting-trust" capture
    And the fake agy pane matches the "cancelled" capture

  Scenario: fake agy hook payloads carry the keys of the captured payloads
    Given the fake agy fixture is built
    When the fake agy plays every hook event it sends
    Then every fake agy payload carries exactly the captured keys of its event
